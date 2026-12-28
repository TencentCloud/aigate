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

// 本文件实现 Cohere/OpenRouter 风格重排协议（cohere-rerank）的上游调用与连通性探测：
// 请求 POST {base}/rerank（出站走 SSRF 校验），只替换顶层 model，其余请求/响应字节透传；
// usage 用重排专用解析（input_tokens/prompt_tokens/total_tokens），无 token 字段时按请求文本估算。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"aigate/internal/jsonx"
)

// ErrRerankNotSupported 表示该 provider 协议不支持重排请求。
var ErrRerankNotSupported = errors.New("rerank not supported by this provider")

// ErrInvalidRerankBody 表示重排请求体不是 JSON 对象或 model 不是字符串（调用方映射 400）。
var ErrInvalidRerankBody = errors.New("invalid rerank request body")

// rerankTimeout 是重排请求的上游超时（与 chat/嵌入/生图非流式同口径）。
const rerankTimeout = 5 * time.Minute

// Rerank 向 Cohere 兼容上游发送 POST {base}/rerank。
func (p *OpenAIProvider) Rerank(
	ctx context.Context,
	apiKey, apiBase, model string,
	reqBody []byte,
	customHeaders map[string]string,
) (*CompletionResult, int, error) {
	body, err := buildRerankRequest(model, reqBody)
	if err != nil {
		return nil, 0, err
	}
	httpReq, err := newUpstreamRequest(ctx, p.baseURL(apiBase)+"/rerank", body, func(h http.Header) {
		h.Set("Authorization", "Bearer "+apiKey)
	}, customHeaders)
	if err != nil {
		return nil, 0, err
	}
	resp, err := doUpstream(httpReq, rerankTimeout)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()

	respBody, err := ReadUpstreamBody(resp.Body)
	if err != nil {
		return nil, 0, richErrorf(err, "failed to read upstream response")
	}
	// 重排响应不 sanitize、不改 model（model 回显由数据面入口负责）。
	// 仅 2xx 解析 usage：错误响应体即使带 usage 也不能记账。
	var usage *Usage
	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		usage = parseRerankUsage(respBody, estimateRerankPromptTokens(body))
	}
	return &CompletionResult{Body: respBody, Usage: usage}, resp.StatusCode, nil
}

// buildRerankRequest 在入站请求体里把顶层 model 字段替换为上游原始 ID（只改这一个字符串区间，
// 其余字节逐字保留，避免 map 重编码丢失大整数精度）。
func buildRerankRequest(model string, reqBody []byte) ([]byte, error) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(reqBody, &fields) != nil || fields == nil {
		return nil, richErrorf(ErrInvalidRerankBody, "rerank request body must be a JSON object")
	}
	if raw, ok := fields["model"]; ok {
		v := bytes.TrimSpace(raw)
		if len(v) == 0 || v[0] != '"' {
			return nil, richErrorf(ErrInvalidRerankBody, "rerank request body model must be a string")
		}
	}
	// 重排链路只做区间替换；若顶层出现重复 model，map 解析取最后一个而区间替换只改第一个，
	// 上游可能执行与路由/记账不一致的模型。拒绝歧义 JSON，避免绕过模型绑定。
	if hasDuplicateTopLevelModel(reqBody) {
		return nil, richErrorf(ErrInvalidRerankBody, "rerank request body model must not be duplicated")
	}
	out, ok := jsonx.ReplaceTopLevelModel(reqBody, model)
	if ok {
		return out, nil
	}
	// 顶层没有 model 字段：补写一个，不重排其余字节（与生图入口同一套边界处理）。
	trimmed := bytes.TrimRight(reqBody, " \t\r\n")
	if len(trimmed) < 2 || trimmed[len(trimmed)-1] != '}' {
		return nil, richErrorf(ErrInvalidRerankBody, "rerank request body must be a JSON object")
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

// hasDuplicateTopLevelModel 报告 JSON 对象顶层是否出现多个 model 键。
func hasDuplicateTopLevelModel(body []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return false
	}
	seen := false
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return false
		}
		key, ok := keyTok.(string)
		if !ok {
			return false
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return false
		}
		if key != "model" {
			continue
		}
		if seen {
			return true
		}
		seen = true
	}
	return false
}

// parseRerankUsage 解析重排响应的 usage：按 input_tokens → prompt_tokens → total_tokens
// 取第一个正数作为输入 token（重排没有输出 token），completion 恒为 0、total 等于输入；
// cost > 0 保留为 ReportedCost。没有可解析 token 字段时沿用调用方给出的估算兜底。
func parseRerankUsage(body []byte, fallbackTokens int) *Usage {
	if fallbackTokens < 1 {
		fallbackTokens = 1
	}
	usage := &Usage{PromptTokens: fallbackTokens, TotalTokens: fallbackTokens}
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return usage
	}
	rawUsage, ok := top["usage"]
	if !ok {
		return usage
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(rawUsage, &fields) != nil || fields == nil {
		return usage
	}
	intField := func(key string) int {
		raw, ok := fields[key]
		if !ok {
			return 0
		}
		var n int
		if json.Unmarshal(raw, &n) != nil {
			return 0
		}
		return n
	}
	if n := firstPositiveInt(
		intField("input_tokens"),
		intField("prompt_tokens"),
		intField("total_tokens"),
	); n > 0 {
		usage.PromptTokens = n
		usage.TotalTokens = n
	}
	if rawCost, ok := fields["cost"]; ok {
		var cost float64
		if json.Unmarshal(rawCost, &cost) == nil && cost > 0 {
			usage.ReportedCost = &cost
		}
	}
	return usage
}

// estimateRerankPromptTokens 按 query 与 documents 中的文本估算输入 token：
// 字符串文档取自身，对象文档只取 text 字段（忽略 image 等非文本）；UTF-8 字符数 / 4
// 向上取整，至少 1。与 proxy 侧限流预留同口径；解析失败返回 1。
func estimateRerankPromptTokens(body []byte) int {
	chars := 0
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) == nil {
		if raw, ok := top["query"]; ok {
			var query string
			if json.Unmarshal(raw, &query) == nil {
				chars += len([]rune(query))
			}
		}
		if raw, ok := top["documents"]; ok {
			var docs []json.RawMessage
			if json.Unmarshal(raw, &docs) == nil {
				for _, raw := range docs {
					var text string
					if json.Unmarshal(raw, &text) == nil {
						chars += len([]rune(text))
						continue
					}
					var obj struct {
						Text string `json:"text"`
					}
					if json.Unmarshal(raw, &obj) == nil {
						chars += len([]rune(obj.Text))
					}
				}
			}
		}
	}
	n := (chars + 3) / 4
	if n < 1 {
		n = 1
	}
	return n
}

// CheckConnectivityWithRerank 用一条最小 /rerank 请求探测重排模型可用性。
// 作为包级函数暴露（admin 经 ProtocolFamily 分派后调用），内部走 OpenAIProvider。
func CheckConnectivityWithRerank(
	ctx context.Context,
	apiKey, apiBase, model string,
) (time.Duration, ProbeOutcome, error) {
	return (&OpenAIProvider{}).checkConnectivityWithRerank(ctx, apiKey, apiBase, model)
}

func (p *OpenAIProvider) checkConnectivityWithRerank(
	ctx context.Context,
	apiKey, apiBase, model string,
) (time.Duration, ProbeOutcome, error) {
	body, err := json.Marshal(map[string]interface{}{
		"model":     model,
		"query":     "hello",
		"documents": []string{"world"},
		"top_n":     1,
	})
	if err != nil {
		return 0, ProbeOutcome{}, &ConnectivityError{Kind: ErrNetworkUnreachable, Cause: err}
	}
	httpReq, err := newProbeRequest(ctx, p.baseURL(apiBase)+"/rerank", body, func(h http.Header) {
		if apiKey != "" {
			h.Set("Authorization", "Bearer "+apiKey)
		}
	})
	if err != nil {
		return 0, ProbeOutcome{}, err
	}
	return runConnectivityProbe(httpReq, rerankProbeReply)
}

// rerankProbeReply 从重排响应里取出回执：results 为空视为没有真正产出。
func rerankProbeReply(body []byte) (ProbeOutcome, error) {
	var parsed struct {
		Model   string            `json:"model"`
		Results []json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return ProbeOutcome{}, errors.New("response is not a rerank payload")
	}
	if len(parsed.Results) == 0 {
		return ProbeOutcome{}, errors.New("response has no rerank result")
	}
	return ProbeOutcome{Reply: "rerank ok", UpstreamModel: parsed.Model}, nil
}
