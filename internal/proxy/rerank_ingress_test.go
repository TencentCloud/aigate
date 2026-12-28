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

// 本文件钉住重排入口 POST /v1/rerank：转发、响应回显、协议守卫、错误透传、fallback 与记账口径。

import (
	"net/http"
	"strings"
	"testing"

	"aigate/internal/model"
)

const rerankUpstreamReply = `{"id":"gen-rerank","model":"up-rerank","results":[{"index":0,"relevance_score":0.9,"document":{"text":"hello"}}],"provider":"mock","usage":{"search_units":1,"total_tokens":18,"cost":0.25},"x_custom":{"big":12345678901234567890}}`

// newRerankIngressEnv 构造一个绑定重排模型的后端：上游 cohere-rerank + 下游名 down-rerank + 密钥。
func newRerankIngressEnv(t *testing.T, respond func(http.ResponseWriter, *http.Request)) (*env, string) {
	t.Helper()
	e := newEnv(t, respond)
	m := newProviderModel("up-rerank", e.upstream.URL+"/v1")
	m.Protocols = []string{model.ModelTypeRerank}
	m.BillingMode = model.BillingModeInputOnly
	mustCreateProviderModel(t, e.store, m)
	svc := mustCreateServiceModel(t, e.store, "down-rerank")
	mustAddTarget(t, e.store, svc.ID, m.ID, 0)
	key, token := mustCreateKey(t, e.store, e.user.ID, 0)
	mustBindServiceModels(t, e.store, key.ID, svc.ID)
	return e, token
}

func postRerank(t *testing.T, e *env, token, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, e.server.URL+"/v1/rerank", strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := e.client.Do(req)
	if err != nil {
		t.Fatalf("do request: %v", err)
	}
	return resp
}

func TestRerankIngressForwardsAndEchoesDownstreamName(t *testing.T) {
	e, token := newRerankIngressEnv(t, respondConstantJSON(http.StatusOK, rerankUpstreamReply))

	reqBody := `{"model":"down-rerank","query":"q","documents":["a",{"text":"b"}],"top_n":1,"x_custom":12345678901234567890}`
	resp := postRerank(t, e, token, reqBody)
	assertStatus(t, resp, http.StatusOK)
	out := readBody(t, resp)

	want := strings.Replace(rerankUpstreamReply, `"model":"up-rerank"`, `"model":"down-rerank"`, 1)
	if out != want {
		t.Fatalf("response changed beyond model echo:\n got %s\nwant %s", out, want)
	}
	if got := e.rec.Path(); got != "/v1/rerank" {
		t.Fatalf("upstream path = %q, want /v1/rerank", got)
	}
	sent := e.rec.Body()
	if sent["model"] != "up-rerank" || sent["query"] != "q" || sent["top_n"] != float64(1) {
		t.Fatalf("upstream body = %v, want model=up-rerank query=q top_n=1", sent)
	}
	if docs, ok := sent["documents"].([]any); !ok || len(docs) != 2 {
		t.Fatalf("upstream documents = %v, want 2 entries", sent["documents"])
	}
	if raw := string(e.rec.RawBody()); !strings.Contains(raw, `12345678901234567890`) {
		t.Fatalf("request body lost big integer precision: %s", raw)
	}

	e.stopUsage()
	db := openReadDB(t, e.dsn)
	var row model.LLMUsageLog
	if err := db.Order("id DESC").First(&row).Error; err != nil {
		t.Fatalf("read usage log: %v", err)
	}
	if row.PromptTokens != 18 || row.CompletionTokens != 0 || row.TotalTokens != 18 || row.StatusCode != http.StatusOK {
		t.Fatalf("usage row = %+v, want prompt=18 completion=0 total=18 status=200", row)
	}
}

func TestRerankIngressResponseWithoutModelIsByteExact(t *testing.T) {
	const reply = `{"results":[{"index":0,"relevance_score":0.9}],"usage":{"total_tokens":3}}`
	e, token := newRerankIngressEnv(t, respondConstantJSON(http.StatusOK, reply))

	resp := postRerank(t, e, token, `{"model":"down-rerank","query":"q","documents":["d"]}`)
	assertStatus(t, resp, http.StatusOK)
	if out := readBody(t, resp); out != reply {
		t.Fatalf("response without model must be byte-exact:\n got %s\nwant %s", out, reply)
	}
}

func TestRerankIngressOnlyRewritesTopLevelModel(t *testing.T) {
	const reply = `{"results":[],"message":{"model":"upstream-nested"}}`
	e, token := newRerankIngressEnv(t, respondConstantJSON(http.StatusOK, reply))

	resp := postRerank(t, e, token, `{"model":"down-rerank","query":"q","documents":["d"]}`)
	assertStatus(t, resp, http.StatusOK)
	if out := readBody(t, resp); out != reply {
		t.Fatalf("only the top-level model may be rewritten:\n got %s\nwant %s", out, reply)
	}
}

func TestRerankIngressRejectsDuplicateModel(t *testing.T) {
	e, token := newRerankIngressEnv(t, respondConstantJSON(http.StatusOK, rerankUpstreamReply))

	resp := postRerank(t, e, token,
		`{"model":"other","model":"down-rerank","query":"q","documents":["d"]}`)
	assertStatus(t, resp, http.StatusBadRequest)
	out := readBody(t, resp)
	if !strings.Contains(out, "invalid json body") {
		t.Fatalf("body = %s, want invalid json body message", out)
	}
	if e.rec.Calls() != 0 {
		t.Fatalf("upstream calls = %d, want 0", e.rec.Calls())
	}
}

func TestRerankIngressDoesNotExposeAliases(t *testing.T) {
	e, token := newRerankIngressEnv(t, respondConstantJSON(http.StatusOK, rerankUpstreamReply))

	for _, path := range []string{"/v2/rerank", "/rerank"} {
		req, err := http.NewRequest(http.MethodPost, e.server.URL+path,
			strings.NewReader(`{"model":"down-rerank","query":"q","documents":["d"]}`))
		if err != nil {
			t.Fatalf("build %s request: %v", path, err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := e.client.Do(req)
		if err != nil {
			t.Fatalf("do %s request: %v", path, err)
		}
		assertStatus(t, resp, http.StatusNotFound)
		_ = resp.Body.Close()
	}
	if e.rec.Calls() != 0 {
		t.Fatalf("upstream calls = %d, want 0", e.rec.Calls())
	}
}

func TestRerankIngressPassesThrough2xxWithoutValidResults(t *testing.T) {
	const reply = `{"results":[]}`
	e, token := newRerankIngressEnv(t, respondConstantJSON(http.StatusOK, reply))

	resp := postRerank(t, e, token, `{"model":"down-rerank","query":"q","documents":["d"]}`)
	assertStatus(t, resp, http.StatusOK)
	if out := readBody(t, resp); out != reply {
		t.Fatalf("data plane must pass through even an empty results array:\n got %s\nwant %s", out, reply)
	}
}

func TestRerankIngressRejectsChatModel(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, `{"results":[]}`))
	m := newProviderModel("chat-up", e.upstream.URL+"/v1")
	mustCreateProviderModel(t, e.store, m)
	_, token := mustCreateKey(t, e.store, e.user.ID, 0, primary(m.ID, 0))

	resp := postRerank(t, e, token, `{"model":"chat-up","query":"q","documents":["d"]}`)
	assertStatus(t, resp, http.StatusBadRequest)
	out := readBody(t, resp)
	if !strings.Contains(out, "no available upstream model") {
		t.Fatalf("body = %s, want no available upstream model message", out)
	}
	if e.rec.Calls() != 0 {
		t.Fatalf("upstream calls = %d, want 0", e.rec.Calls())
	}
}

func TestRerankIngressRejectsOversizedBody(t *testing.T) {
	e, token := newRerankIngressEnv(t, respondConstantJSON(http.StatusOK, rerankUpstreamReply))
	e.handler.SetMaxRequestBodyBytes(8)

	resp := postRerank(t, e, token, `{"model":"down-rerank","query":"q","documents":["d"]}`)
	assertStatus(t, resp, http.StatusRequestEntityTooLarge)
	if e.rec.Calls() != 0 {
		t.Fatalf("upstream calls = %d, want 0", e.rec.Calls())
	}
}

func TestRerankIngressRejectsInvalidJSON(t *testing.T) {
	e, token := newRerankIngressEnv(t, respondConstantJSON(http.StatusOK, rerankUpstreamReply))

	resp := postRerank(t, e, token, `[1,2,3]`)
	assertStatus(t, resp, http.StatusBadRequest)
	out := readBody(t, resp)
	if !strings.Contains(out, "invalid json body") {
		t.Fatalf("body = %s, want invalid json body message", out)
	}
	if e.rec.Calls() != 0 {
		t.Fatalf("upstream calls = %d, want 0", e.rec.Calls())
	}
}

func TestRerankIngressUpstreamErrorPassthrough(t *testing.T) {
	const upstreamErr = `{"error":{"message":"bad input","type":"invalid_request_error"},"model":"upstream-raw"}`
	e, token := newRerankIngressEnv(t, respondConstantJSON(http.StatusBadRequest, upstreamErr))

	resp := postRerank(t, e, token, `{"model":"down-rerank","query":"q","documents":["d"]}`)
	assertStatus(t, resp, http.StatusBadRequest)
	if out := readBody(t, resp); out != upstreamErr {
		t.Fatalf("upstream error body must pass through untouched:\n got %s\nwant %s", out, upstreamErr)
	}
}

func TestRerankIngressFallbackOnlyToRerankCandidate(t *testing.T) {
	var paths []string
	var e *env
	e = newEnv(t, func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		switch {
		case strings.Contains(r.URL.Path, "/primary/"):
			w.WriteHeader(http.StatusInternalServerError)
		case strings.Contains(r.URL.Path, "/chat/"):
			w.WriteHeader(http.StatusTeapot)
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(rerankUpstreamReply))
		}
	})
	primary := newProviderModel("rerank-primary", e.upstream.URL+"/primary/v1")
	primary.Protocols = []string{model.ModelTypeRerank}
	primary.CompatOptions = `{"fallback":"on"}`
	mustCreateProviderModel(t, e.store, primary)
	backup := newProviderModel("rerank-backup", e.upstream.URL+"/backup/v1")
	backup.Protocols = []string{model.ModelTypeRerank}
	mustCreateProviderModel(t, e.store, backup)
	chat := newProviderModel("chat-up", e.upstream.URL+"/chat/v1")
	mustCreateProviderModel(t, e.store, chat)
	svc := mustAddCandidateService(t, e.store, "down-rerank", primary, backup, chat)
	key, token := mustCreateKey(t, e.store, e.user.ID, 0)
	mustBindServiceModels(t, e.store, key.ID, svc.ID)

	resp := postRerank(t, e, token, `{"model":"down-rerank","query":"q","documents":["d"]}`)
	assertStatus(t, resp, http.StatusOK)
	out := readBody(t, resp)
	if !strings.Contains(out, `"model":"down-rerank"`) {
		t.Fatalf("response must echo downstream model name: %s", out)
	}
	if len(paths) != 2 ||
		!strings.Contains(paths[0], "/primary/v1/rerank") ||
		!strings.Contains(paths[1], "/backup/v1/rerank") {
		t.Fatalf("upstream paths = %v, want primary then backup", paths)
	}
	for _, p := range paths {
		if strings.Contains(p, "/chat/") {
			t.Fatalf("chat candidate must not receive rerank request: %v", paths)
		}
	}
	if got := e.rec.Body()["model"]; got != "rerank-backup" {
		t.Fatalf("backup request model = %v, want rerank-backup", got)
	}
}

func TestChatIngressRejectsRerankModel(t *testing.T) {
	e, token := newRerankIngressEnv(t, respondConstantJSON(http.StatusOK, rerankUpstreamReply))
	resp := e.postChat(t, token, reqWithModel("down-rerank"), nil)
	assertStatus(t, resp, http.StatusBadRequest)
	out := readBody(t, resp)
	if !strings.Contains(out, "no available upstream model") {
		t.Fatalf("body = %s, want no available upstream model message", out)
	}
	if e.rec.Calls() != 0 {
		t.Fatalf("upstream calls = %d, want 0", e.rec.Calls())
	}
}
