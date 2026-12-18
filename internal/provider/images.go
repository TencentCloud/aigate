//
//
// Tencent is pleased to support the open source community by making Tencent Cloud AIGate available.
//
// Copyright (C) 2026 Tencent.
// All rights reserved.
//
// If you have downloaded a copy of the Tencent Cloud AIGate source code from Tencent,
// please note that Tencent Cloud AIGate source code is licensed under the Apache 2.0 License,
// A copy of the Apache 2.0 License is included in this file.
//
//

package provider

// 本文件实现 OpenAI 兼容生图协议（openai-images）的上游调用：
// 请求 POST {base}/images/generations（出站走 SSRF 校验），响应体逐字节透传；
// usage 用生图专用解析（input_tokens），上游不回或只回非 token 字段时按 prompt 估算兜底。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"aigate/internal/jsonx"
)

// ErrImageGenerationNotSupported 表示该 provider 协议不支持生图请求。
var ErrImageGenerationNotSupported = errors.New("image generation not supported by this provider")

// ErrInvalidImageBody 表示生图请求体不是 JSON 对象（调用方映射 400）。
var ErrInvalidImageBody = errors.New("invalid image request body")

// imageTimeout 是生图请求的上游超时（与 chat 非流式同口径）。
const imageTimeout = 5 * time.Minute

// ImageGenerations 向 OpenAI 兼容上游发送 POST {base}/images/generations。
func (p *OpenAIProvider) ImageGenerations(
	ctx context.Context,
	apiKey, apiBase, model string,
	reqBody []byte,
	customHeaders map[string]string,
) (*CompletionResult, int, error) {
	body, err := buildImageRequest(model, reqBody)
	if err != nil {
		return nil, 0, err
	}
	httpReq, err := newUpstreamRequest(ctx, p.baseURL(apiBase)+"/images/generations", body, func(h http.Header) {
		h.Set("Authorization", "Bearer "+apiKey)
	}, customHeaders)
	if err != nil {
		return nil, 0, err
	}
	resp, err := doUpstream(httpReq, imageTimeout)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	respBody, err := ReadUpstreamBody(resp.Body)
	if err != nil {
		return nil, 0, richErrorf(err, "failed to read upstream response")
	}
	// 图片响应不做 sanitizeUsage / model 回显改写，避免触碰 data[].b64_json。
	// 仅 200 才解析 usage：错误响应体若恰好带 usage.input_tokens，会被入口记成
	// prompt>0、completion=0、total=0 的不一致行（UpsertDailyUsage 的 total<=0 守卫会跳过）。
	var usage *Usage
	if resp.StatusCode == http.StatusOK {
		usage = parseImageUsage(respBody)
		if usage == nil {
			// 上游不回 usage（含只回非 token 字段）：按输入估算兜底，保证记账不为空。
			n := estimateImagePromptTokens(body)
			usage = &Usage{PromptTokens: n, TotalTokens: n}
		}
	}
	return &CompletionResult{Body: respBody, Usage: usage}, resp.StatusCode, nil
}

// buildImageRequest 在入站请求体里把顶层 model 字段替换为上游原始 ID（只改这一个字符串区间，
// 其余字节逐字保留，避免 map 重编码丢失大整数精度）。
func buildImageRequest(model string, reqBody []byte) ([]byte, error) {
	// 顶层必须是 JSON 对象；顺带用 RawMessage 区分「没有 model 键」与「model 不是字符串」，
	// 避免把非字符串 model 当成缺字段补写出重复键（jsonx 对这两种情况都返回 false）。
	var fields map[string]json.RawMessage
	if json.Unmarshal(reqBody, &fields) != nil || fields == nil {
		return nil, richErrorf(ErrInvalidImageBody, "image request body must be a JSON object")
	}
	if raw, ok := fields["model"]; ok {
		v := bytes.TrimSpace(raw)
		if len(v) == 0 || v[0] != '"' {
			return nil, richErrorf(ErrInvalidImageBody, "image request body model must be a string")
		}
	}
	out, ok := jsonx.ReplaceTopLevelModel(reqBody, model)
	if ok {
		return out, nil
	}
	// 顶层没有 model 字段：按嵌入入口同风格补写一个（不重排其余字节）。
	// 先去掉尾部空白定位真正的结尾 '}'，空对象时不带前导逗号。
	trimmed := bytes.TrimRight(reqBody, " \t\r\n")
	if len(trimmed) < 2 || trimmed[len(trimmed)-1] != '}' {
		return nil, richErrorf(ErrInvalidImageBody, "image request body must be a JSON object")
	}
	inner := bytes.TrimSpace(trimmed[1 : len(trimmed)-1])
	body := append([]byte{}, trimmed[:len(trimmed)-1]...)
	if len(inner) > 0 {
		body = append(body, ',')
	}
	body = append(body, []byte(`"model":`+jsonString(model))...)
	body = append(body, '}')
	return body, nil
}

// parseImageUsage 解析生图响应的 usage：input_tokens 映射到 PromptTokens，
// output_tokens / total_tokens 丢弃（入口强制 completion=0、total=prompt），
// cost > 0 时保留为 ReportedCost。缺可解析 token 字段返回 nil，视为「未回 usage」。
// 仅由 ImageGenerations 在 200 响应上调用；非 200 一律不产出 Usage。
func parseImageUsage(body []byte) *Usage {
	var resp struct {
		Usage *struct {
			InputTokens *int     `json:"input_tokens"`
			Cost        *float64 `json:"cost"`
		} `json:"usage"`
	}
	if json.Unmarshal(body, &resp) != nil || resp.Usage == nil ||
		resp.Usage.InputTokens == nil || *resp.Usage.InputTokens <= 0 {
		return nil
	}
	usage := &Usage{PromptTokens: *resp.Usage.InputTokens}
	if cost := resp.Usage.Cost; cost != nil && *cost > 0 {
		usage.ReportedCost = cost
	}
	return usage
}

// estimateImagePromptTokens 按顶层 prompt 字符串的字符数估算 token：
// 与 proxy 侧限流预留同口径（UTF-8 字符数 / 4，向上取整，至少 1）。
// prompt 缺失/非法时同样返回 1，保证调用方总有可记的消耗。
func estimateImagePromptTokens(body []byte) int {
	var req struct {
		Prompt string `json:"prompt"`
	}
	if json.Unmarshal(body, &req) != nil {
		return 1
	}
	chars := len([]rune(req.Prompt))
	if chars <= 0 {
		return 1
	}
	n := (chars + 3) / 4
	if n < 1 {
		n = 1
	}
	return n
}
