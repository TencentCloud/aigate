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

package proxy_test

// 本文件钉住生图入口 POST /v1/images/generations：转发与字节透传、上游 model 替换、
// 协议守卫、记账口径（completion 恒 0、total 等于 prompt）、fallback 与熔断、限流准入。

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/ratelimit"
)

// imageUpstreamReply 是带 usage 的 OpenAI Images 成功响应（gpt-image 系形态）。
const imageUpstreamReply = `{"created":1700000000,"data":[{"b64_json":"aW1hZ2UtYnl0ZXM="}],"usage":{"input_tokens":7,"output_tokens":4,"total_tokens":11}}`

// newImageIngressEnv 构造一个绑定生图模型的后端：上游 openai-images + 下游名 up-image + 密钥。
func newImageIngressEnv(t *testing.T, respond func(http.ResponseWriter, *http.Request)) (*env, string) {
	t.Helper()
	e := newEnv(t, respond)
	m := newProviderModel("up-image", e.upstream.URL+"/v1")
	m.Protocols = []string{model.ModelTypeImages}
	m.BillingMode = model.BillingModeInputOnly
	mustCreateProviderModel(t, e.store, m)
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
	return e, token
}

// postImages 向被测网关发出一次 /v1/images/generations 请求。
func (e *env) postImages(t *testing.T, token, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.server.URL+"/v1/images/generations", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build images request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("do images request: %v", err)
	}
	return resp
}

// mustKeyByToken 按 token 明文取回对应密钥实体（配额用例需要写该密钥的配额规则）。
func mustKeyByToken(t *testing.T, e *env, token string) *model.APIKey {
	t.Helper()
	key, err := e.store.GetAPIKeyByTokenHash(ctx(), model.HashToken(token))
	if err != nil {
		t.Fatalf("lookup api key by token: %v", err)
	}
	return key
}

// TestImagesIngress_ForwardsAndEchoesBytes 断言生图请求被转发到上游 /v1/images/generations，
// 上游收到的 model 是绑定的原始 ID，且 2xx 响应体与 mock 逐字节一致（含 b64_json）。
func TestImagesIngress_ForwardsAndEchoesBytes(t *testing.T) {
	e, token := newImageIngressEnv(t, respondConstantJSON(http.StatusOK, imageUpstreamReply))

	resp := e.postImages(t, token, `{"model":"up-image","prompt":"a cat","n":2,"size":"1024x1024"}`)
	assertStatus(t, resp, http.StatusOK)
	out := readBody(t, resp)
	if out != imageUpstreamReply {
		t.Fatalf("response body changed:\n got %s\nwant %s", out, imageUpstreamReply)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	if got := e.rec.Path(); got != "/v1/images/generations" {
		t.Fatalf("upstream path = %q, want /v1/images/generations", got)
	}
	if got := e.rec.Body()["model"]; got != "up-image" {
		t.Fatalf("upstream model = %v, want up-image", got)
	}
	// 生图参数原样透传，不做 size / n / response_format 的枚举校验或改写。
	if got := e.rec.Body()["size"]; got != "1024x1024" {
		t.Fatalf("upstream size = %v, want 1024x1024", got)
	}
}

// TestImagesIngress_ResponseBodyUnchanged 断言响应体不被改写：2xx 无 model 字段的图片响应
// 与 400 错误体都原样透传（不调用 rewriteJSONModelField、不重编码、不 sanitizeUsage）。
func TestImagesIngress_ResponseBodyUnchanged(t *testing.T) {
	t.Run("success body without model field", func(t *testing.T) {
		reply := `{"created":1,"data":[{"b64_json":"iVBORw0KGgoAAAANSUhEUg=="}]}`
		e, token := newImageIngressEnv(t, respondConstantJSON(http.StatusOK, reply))

		resp := e.postImages(t, token, `{"model":"up-image","prompt":"a cat"}`)
		assertStatus(t, resp, http.StatusOK)
		if out := readBody(t, resp); out != reply {
			t.Fatalf("2xx body must pass through byte-for-byte:\n got %s\nwant %s", out, reply)
		}
	})

	t.Run("error body passthrough", func(t *testing.T) {
		upstreamErr := `{"error":{"message":"bad size","type":"invalid_request_error","code":"bad","model":"upstream-raw"}}`
		e, token := newImageIngressEnv(t, respondConstantJSON(http.StatusBadRequest, upstreamErr))

		resp := e.postImages(t, token, `{"model":"up-image","prompt":"a cat"}`)
		assertStatus(t, resp, http.StatusBadRequest)
		if out := readBody(t, resp); out != upstreamErr {
			t.Fatalf("non-2xx body must pass through untouched:\n got %s\nwant %s", out, upstreamErr)
		}
	})
}

// TestImagesIngress_RejectsNonImageModel 断言生图入口收到 chat 模型时 400 且上游零请求。
func TestImagesIngress_RejectsNonImageModel(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	m := mustCreateProviderModel(t, e.store, newProviderModel("chat-up", e.upstream.URL+"/v1"))
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := e.postImages(t, token, `{"model":"chat-up","prompt":"a cat"}`)
	assertStatus(t, resp, http.StatusBadRequest)
	// chat 候选在候选过滤阶段就被排除（生图入口只认 image 族候选），HTTP 层得到
	// no available upstream model；上游一次都不被打。
	if out := readBody(t, resp); !strings.Contains(out, "no available upstream model") {
		t.Fatalf("body = %s, want no usable target message", out)
	}
	if e.rec.Calls() != 0 {
		t.Fatalf("upstream calls = %d, want 0", e.rec.Calls())
	}
}

// TestImagesIngress_RecordsUsage 断言记账口径（Review Focus 第 1 条：total 永不为 0，
// 日聚合不会跳过生图消耗）：2xx 时 completion 恒 0、total 等于 prompt；
// 上游没回 usage 时同样落库且 total > 0。
func TestImagesIngress_RecordsUsage(t *testing.T) {
	t.Run("upstream usage is recorded with completion zeroed", func(t *testing.T) {
		e, token := newImageIngressEnv(t, respondConstantJSON(http.StatusOK, imageUpstreamReply))

		resp := e.postImages(t, token, `{"model":"up-image","prompt":"a cat"}`)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)

		e.stopUsage()
		db := openReadDB(t, e.dsn)
		var row model.LLMUsageLog
		if err := db.Order("id DESC").First(&row).Error; err != nil {
			t.Fatalf("read usage log: %v", err)
		}
		// usage.input_tokens=7 映射到 prompt；output_tokens/total_tokens 丢弃。
		if row.PromptTokens != 7 || row.CompletionTokens != 0 || row.TotalTokens != 7 {
			t.Fatalf("usage = %+v, want prompt=7 completion=0 total=7", row)
		}
	})

	t.Run("missing upstream usage falls back to prompt estimate", func(t *testing.T) {
		e, token := newImageIngressEnv(t, respondConstantJSON(http.StatusOK,
			`{"created":1,"data":[{"url":"https://up.example/img.png"}]}`))

		resp := e.postImages(t, token, `{"model":"up-image","prompt":"a fairly long image prompt"}`)
		assertStatus(t, resp, http.StatusOK)
		_ = readBody(t, resp)

		e.stopUsage()
		db := openReadDB(t, e.dsn)
		var row model.LLMUsageLog
		if err := db.Order("id DESC").First(&row).Error; err != nil {
			t.Fatalf("read usage log: %v", err)
		}
		if row.PromptTokens <= 0 || row.CompletionTokens != 0 || row.TotalTokens != row.PromptTokens {
			t.Fatalf("usage = %+v, want prompt>0 completion=0 total=prompt", row)
		}
	})
}

// TestImagesIngress_FallbackAndBreaker 断言 primary 不可用时切到同族 fallback，
// 记账落到实际承接请求的目标；熔断打开后 primary 不再被打。
func TestImagesIngress_FallbackAndBreaker(t *testing.T) {
	failCalls := 0
	primary := newCountingUpstream(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		failCalls++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"primary down"}}`))
	})
	backup := newCountingUpstream(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(imageUpstreamReply))
	})
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))

	pm := newProviderModel("img-primary", primary.URL()+"/v1")
	pm.Protocols = []string{model.ModelTypeImages}
	pm.BillingMode = model.BillingModeInputOnly
	pm = mustCreateProviderModel(t, e.store, withCompat(pm, compatJSON(t, model.CompatOptions{
		Fallback:         model.FallbackOn,
		BreakerThreshold: 1,
	})))
	bm := newProviderModel("img-backup", backup.URL()+"/v1")
	bm.Protocols = []string{model.ModelTypeImages}
	bm.BillingMode = model.BillingModeInputOnly
	bm = mustCreateProviderModel(t, e.store, bm)
	key, token := mustCreateKey(t, e.store, e.user.ID, 0)
	seedCandidateChain(t, e.store, key, "img-pool", pm, bm)

	// 第一次：primary 500 → 切同族 fallback 成功，且熔断按阈值 1 打开。
	resp := e.postImages(t, token, `{"model":"img-pool","prompt":"a cat"}`)
	assertStatus(t, resp, http.StatusOK)
	if out := readBody(t, resp); out != imageUpstreamReply {
		t.Fatalf("fallback body = %s, want fallback response bytes", out)
	}
	if got := resp.Header.Get("X-AIGate-Fallback-Model"); got != "img-backup" {
		t.Fatalf("X-AIGate-Fallback-Model = %q, want img-backup", got)
	}
	if primary.Calls() != 1 || backup.Calls() != 1 {
		t.Fatalf("calls primary=%d backup=%d, want 1/1", primary.Calls(), backup.Calls())
	}

	// 记账落到实际承接请求的 backup 上。
	e.stopUsage()
	db := openReadDB(t, e.dsn)
	var row model.LLMUsageLog
	if err := db.Order("id DESC").First(&row).Error; err != nil {
		t.Fatalf("read usage log: %v", err)
	}
	if row.ProviderModelID != bm.ID {
		t.Fatalf("usage provider_model_id = %d, want fallback target %d", row.ProviderModelID, bm.ID)
	}
	if row.StatusCode != http.StatusOK || row.TotalTokens != 7 || row.CompletionTokens != 0 {
		t.Fatalf("usage = %+v, want status=200 total=7 completion=0", row)
	}

	// 第二次：熔断已开 → primary 一次都不被打，直接由 backup 承接。
	before := primary.Calls()
	resp = e.postImages(t, token, `{"model":"img-pool","prompt":"a cat"}`)
	assertStatus(t, resp, http.StatusOK)
	_ = readBody(t, resp)
	if primary.Calls() != before {
		t.Fatalf("primary calls grew from %d to %d, want no call while breaker is open", before, primary.Calls())
	}
	if backup.Calls() != 2 {
		t.Fatalf("backup calls = %d, want 2", backup.Calls())
	}
}

// TestImagesIngress_QuotaAndRateLimit 断言三种前置拒绝路径都不触达上游：
// 密钥未绑定该模型（400）、配额超限（429）、限流准入拒绝（429）。
func TestImagesIngress_QuotaAndRateLimit(t *testing.T) {
	t.Run("key not bound to the model", func(t *testing.T) {
		e, _ := newImageIngressEnv(t, respondConstantJSON(http.StatusOK, imageUpstreamReply))
		// 另起一把未绑定任何下游名的密钥：解析链在密钥绑定校验处拒绝。
		_, token := mustCreateKey(t, e.store, e.user.ID, 0)

		resp := e.postImages(t, token, `{"model":"up-image","prompt":"a cat"}`)
		assertStatus(t, resp, http.StatusBadRequest)
		if out := readBody(t, resp); !strings.Contains(out, "model not allowed") {
			t.Fatalf("body = %s, want model not allowed", out)
		}
		if e.rec.Calls() != 0 {
			t.Fatalf("upstream calls = %d, want 0", e.rec.Calls())
		}
	})

	t.Run("quota exceeded", func(t *testing.T) {
		e, token := newImageIngressEnv(t, respondConstantJSON(http.StatusOK, imageUpstreamReply))
		key := mustKeyByToken(t, e, token)

		// 预置密钥级 day=1 限额与一条窗口内用量 → 下一次请求超限。
		if _, err := e.store.UpdateAPIKey(ctx(), key.ID, map[string]any{
			"token_quota_rules": `[{"mode":"day","limit":1}]`,
		}); err != nil {
			t.Fatalf("update key rules: %v", err)
		}
		if err := e.store.InsertUsageLog(ctx(), &model.LLMUsageLog{
			APIKeyID:    key.ID,
			UserID:      e.user.ID,
			TotalTokens: 5,
			CreatedAt:   time.Now().UTC(),
		}); err != nil {
			t.Fatalf("insert usage: %v", err)
		}

		resp := e.postImages(t, token, `{"model":"up-image","prompt":"a cat"}`)
		assertStatus(t, resp, http.StatusTooManyRequests)
		if out := readBody(t, resp); !strings.Contains(out, "Key token quota exceeded") {
			t.Fatalf("body = %s, want key quota exceeded", out)
		}
		if e.rec.Calls() != 0 {
			t.Fatalf("upstream calls = %d, want 0", e.rec.Calls())
		}
	})

	t.Run("rate limit admission rejected", func(t *testing.T) {
		lim := ratelimit.NewMemory()
		e := newEnvWithLimiter(t, respondConstantJSON(http.StatusOK, imageUpstreamReply), lim)
		m := newProviderModel("up-image", e.upstream.URL+"/v1")
		m.Protocols = []string{model.ModelTypeImages}
		m.BillingMode = model.BillingModeInputOnly
		mustCreateProviderModel(t, e.store, m)
		key, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))
		mustSetKeyRateLimits(t, e.store, key.ID, 1, 0)

		first := e.postImages(t, token, `{"model":"up-image","prompt":"a cat"}`)
		assertStatus(t, first, http.StatusOK)
		_ = readBody(t, first)

		// 第二次被密钥 rpm=1 挡在准入阶段：429 且不触达上游。
		resp := e.postImages(t, token, `{"model":"up-image","prompt":"a cat"}`)
		assertRetryAfterSeconds(t, resp)
		assertStatus(t, resp, http.StatusTooManyRequests)
		if out := readBody(t, resp); !strings.Contains(out, "Key rate limit exceeded") {
			t.Fatalf("body = %s, want key rate limit exceeded", out)
		}
		if e.rec.Calls() != 1 {
			t.Fatalf("upstream calls = %d, want 1 (rate-limited request must not reach upstream)", e.rec.Calls())
		}
	})
}
