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

package provider_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aigate/internal/provider"
)

type capturedRerankRequest struct {
	method string
	path   string
	auth   string
	custom string
	body   []byte
}

// startRerankServer 起一个只响应一次请求的 rerank mock，并把收到的请求送入 channel，
// 避免 handler goroutine 与测试 goroutine 之间裸读共享变量。
func startRerankServer(
	t *testing.T,
	status int,
	response string,
) (*httptest.Server, <-chan capturedRerankRequest) {
	t.Helper()
	got := make(chan capturedRerankRequest, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- capturedRerankRequest{
			method: r.Method,
			path:   r.URL.Path,
			auth:   r.Header.Get("Authorization"),
			custom: r.Header.Get("X-Test"),
			body:   body,
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func TestOpenAIProviderRerankPostsToRerank(t *testing.T) {
	allowPrivateForTest(t)

	srv, got := startRerankServer(t, http.StatusOK,
		`{"results":[{"index":0,"relevance_score":0.9}],"usage":{"total_tokens":9,"cost":0.25}}`)
	p := provider.GetProvider("cohere-rerank")
	res, status, err := p.Rerank(
		context.Background(),
		"sk-test",
		srv.URL+"/v1",
		"m",
		[]byte(`{"query":"hello","documents":["world"]}`),
		map[string]string{"X-Test": "1"},
	)
	if err != nil || status != http.StatusOK {
		t.Fatalf("Rerank = (%v, %d, %v)", res, status, err)
	}
	rec := <-got
	if rec.method != http.MethodPost || rec.path != "/v1/rerank" {
		t.Fatalf("method = %q path = %q, want POST /v1/rerank", rec.method, rec.path)
	}
	if rec.auth != "Bearer sk-test" {
		t.Fatalf("Authorization = %q, want Bearer sk-test", rec.auth)
	}
	if rec.custom != "1" {
		t.Fatalf("X-Test = %q, want 1", rec.custom)
	}
	var sent struct {
		Model string   `json:"model"`
		Query string   `json:"query"`
		Docs  []string `json:"documents"`
	}
	if err := json.Unmarshal(rec.body, &sent); err != nil {
		t.Fatalf("upstream body is not JSON: %v", err)
	}
	if sent.Model != "m" || sent.Query != "hello" || len(sent.Docs) != 1 || sent.Docs[0] != "world" {
		t.Fatalf("upstream body = %+v", sent)
	}
	if res.Usage == nil ||
		res.Usage.PromptTokens != 9 ||
		res.Usage.CompletionTokens != 0 ||
		res.Usage.TotalTokens != 9 ||
		res.Usage.ReportedCost == nil || *res.Usage.ReportedCost != 0.25 {
		t.Fatalf("usage = %+v", res.Usage)
	}
}

func TestOpenAIProviderRerankPreservesBody(t *testing.T) {
	allowPrivateForTest(t)

	srv, got := startRerankServer(t, http.StatusOK,
		`{"results":[{"index":0}],"usage":{"total_tokens":9}}`)
	reqBody := `{"model":"old","query":"hello world","documents":["abc",{"text":"defg","image":"ignored"}],"seed":9007199254740993,"big":12345678901234567890}`
	if _, _, err := provider.GetProvider("cohere-rerank").Rerank(
		context.Background(), "", srv.URL+"/v1", "up-m", []byte(reqBody), nil,
	); err != nil {
		t.Fatalf("Rerank err = %v", err)
	}
	rec := <-got
	want := strings.Replace(reqBody, `"model":"old"`, `"model":"up-m"`, 1)
	if string(rec.body) != want {
		t.Fatalf("request body changed beyond model replacement:\n got %s\nwant %s", rec.body, want)
	}
}

func TestOpenAIProviderRerankUsageMapping(t *testing.T) {
	allowPrivateForTest(t)

	cases := []struct {
		name string
		resp string
		want int
	}{
		{
			name: "input wins over prompt and total",
			resp: `{"results":[],"usage":{"input_tokens":7,"prompt_tokens":8,"total_tokens":9}}`,
			want: 7,
		},
		{
			name: "input only",
			resp: `{"results":[],"usage":{"input_tokens":7}}`,
			want: 7,
		},
		{
			name: "prompt only",
			resp: `{"results":[],"usage":{"prompt_tokens":8}}`,
			want: 8,
		},
		{
			name: "total only",
			resp: `{"results":[],"usage":{"total_tokens":9}}`,
			want: 9,
		},
		{
			name: "non-positive input falls through to total",
			resp: `{"results":[],"usage":{"input_tokens":0,"total_tokens":9}}`,
			want: 9,
		},
		{
			name: "invalid field type does not discard valid total",
			resp: `{"results":[],"usage":{"input_tokens":"bad","total_tokens":18,"cost":"0.25"}}`,
			want: 18,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, got := startRerankServer(t, http.StatusOK, tc.resp)
			res, _, err := provider.GetProvider("cohere-rerank").Rerank(
				context.Background(), "", srv.URL+"/v1", "m",
				[]byte(`{"query":"hello world","documents":["abc",{"text":"defg","image":"ignored"}]}`),
				nil,
			)
			if err != nil {
				t.Fatalf("Rerank err = %v", err)
			}
			<-got
			if res.Usage == nil ||
				res.Usage.PromptTokens != tc.want ||
				res.Usage.CompletionTokens != 0 ||
				res.Usage.TotalTokens != tc.want {
				t.Fatalf("usage = %+v, want prompt=completion=%d total=%d", res.Usage, tc.want, tc.want)
			}
		})
	}
}

func TestOpenAIProviderRerankUsageFallback(t *testing.T) {
	allowPrivateForTest(t)

	// query "hello world"(11) + "abc"(3) + object text "defg"(4) = 18 字符，(18+3)/4 = 5。
	const reqBody = `{"query":"hello world","documents":["abc",{"text":"defg","image":"ignored"}]}`
	cases := []struct {
		name     string
		resp     string
		wantCost *float64
	}{
		{name: "no usage", resp: `{"results":[]}`},
		{name: "search units only", resp: `{"results":[],"usage":{"search_units":1}}`},
		{name: "cost only", resp: `{"results":[],"usage":{"cost":0.02}}`, wantCost: ptrFloat(0.02)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, got := startRerankServer(t, http.StatusOK, tc.resp)
			res, _, err := provider.GetProvider("cohere-rerank").Rerank(
				context.Background(), "", srv.URL+"/v1", "m", []byte(reqBody), nil,
			)
			if err != nil {
				t.Fatalf("Rerank err = %v", err)
			}
			<-got
			if res.Usage == nil || res.Usage.PromptTokens != 5 || res.Usage.TotalTokens != 5 {
				t.Fatalf("usage = %+v, want prompt=total=5", res.Usage)
			}
			if tc.wantCost != nil {
				if res.Usage.ReportedCost == nil || *res.Usage.ReportedCost != *tc.wantCost {
					t.Fatalf("ReportedCost = %v, want %v", res.Usage.ReportedCost, *tc.wantCost)
				}
			}
		})
	}
}

func ptrFloat(v float64) *float64 { return &v }

// 上游未回 token 时的估算必须与 proxy 限流预留同一口径：字段类型异常时仍逐字段容错，
// 不能因为一个字段类型不合法就丢掉另一个字段的文本。
func TestOpenAIProviderRerankFallbackEstimateToleratesNonStandardShapes(t *testing.T) {
	allowPrivateForTest(t)

	longDoc := strings.Repeat("a", 400)
	cases := []struct {
		name string
		body string
		want int
	}{
		{
			name: "non-string query still counts documents",
			body: `{"query":["q"],"documents":["` + longDoc + `"]}`,
			want: 100,
		},
		{
			name: "non-array documents still counts query",
			body: `{"query":"hello world","documents":"not-an-array"}`,
			want: 3,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, got := startRerankServer(t, http.StatusOK, `{"results":[]}`)
			res, _, err := provider.GetProvider("cohere-rerank").Rerank(
				context.Background(), "", srv.URL+"/v1", "m", []byte(tc.body), nil,
			)
			if err != nil {
				t.Fatalf("Rerank err = %v", err)
			}
			<-got
			if res.Usage == nil || res.Usage.PromptTokens != tc.want || res.Usage.TotalTokens != tc.want {
				t.Fatalf("usage = %+v, want prompt=total=%d", res.Usage, tc.want)
			}
		})
	}
}

func TestOpenAIProviderRerankRejectsInvalidBody(t *testing.T) {
	cases := []string{
		`[1,2,3]`,
		`{"model":123}`,
		`{"query":`,
		`{"model":"a","model":"b","query":"q","documents":["d"]}`,
	}
	for _, body := range cases {
		_, _, err := provider.GetProvider("cohere-rerank").Rerank(
			context.Background(), "", "http://127.0.0.1:1/v1", "m", []byte(body), nil,
		)
		if !errors.Is(err, provider.ErrInvalidRerankBody) {
			t.Errorf("Rerank(%s) err = %v, want ErrInvalidRerankBody", body, err)
		}
	}
}

func TestOpenAIProviderRerankErrorStatusHasNoUsage(t *testing.T) {
	allowPrivateForTest(t)

	const errBody = `{"error":{"message":"boom"},"usage":{"total_tokens":99}}`
	srv, got := startRerankServer(t, http.StatusInternalServerError, errBody)
	res, status, err := provider.GetProvider("cohere-rerank").Rerank(
		context.Background(), "", srv.URL+"/v1", "m",
		[]byte(`{"query":"q","documents":["d"]}`), nil,
	)
	if err != nil {
		t.Fatalf("Rerank err = %v", err)
	}
	<-got
	if status != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", status)
	}
	if string(res.Body) != errBody {
		t.Fatalf("error body = %s, want verbatim %s", res.Body, errBody)
	}
	if res.Usage != nil {
		t.Fatalf("usage = %+v, want nil on non-2xx", res.Usage)
	}
}

func TestNonRerankProvidersRejectRerank(t *testing.T) {
	for _, mt := range []string{"anthropic-messages", "gemini-generate-content", "openai-responses"} {
		_, _, err := provider.GetProvider(mt).Rerank(
			context.Background(), "k", "http://127.0.0.1:1", "m", []byte(`{}`), nil,
		)
		if !errors.Is(err, provider.ErrRerankNotSupported) {
			t.Errorf("GetProvider(%q).Rerank err = %v, want ErrRerankNotSupported", mt, err)
		}
	}
}

func TestCheckConnectivityWithRerank(t *testing.T) {
	allowPrivateForTest(t)

	t.Run("success requires a result", func(t *testing.T) {
		srv, got := startRerankServer(t, http.StatusOK,
			`{"model":"m","results":[{"index":0,"relevance_score":0.9}]}`)
		latency, outcome, err := provider.CheckConnectivityWithRerank(
			context.Background(), "sk-test", srv.URL+"/v1", "m",
		)
		if err != nil {
			t.Fatalf("CheckConnectivityWithRerank err = %v", err)
		}
		rec := <-got
		if rec.path != "/v1/rerank" || rec.auth != "Bearer sk-test" {
			t.Fatalf("probe request path=%q auth=%q", rec.path, rec.auth)
		}
		var sent struct {
			Model     string   `json:"model"`
			Query     string   `json:"query"`
			Documents []string `json:"documents"`
			TopN      int      `json:"top_n"`
		}
		if err := json.Unmarshal(rec.body, &sent); err != nil {
			t.Fatalf("probe body is not JSON: %v", err)
		}
		if sent.Model != "m" || sent.Query == "" || len(sent.Documents) != 1 || sent.TopN != 1 {
			t.Fatalf("probe body = %+v", sent)
		}
		if latency <= 0 {
			t.Fatalf("latency = %v, want > 0", latency)
		}
		if outcome.Reply != "rerank ok" || outcome.UpstreamModel != "m" {
			t.Fatalf("outcome = %+v, want reply=rerank ok upstream_model=m", outcome)
		}
	})

	for _, tc := range []struct {
		name string
		resp string
	}{
		{name: "empty results", resp: `{"results":[]}`},
		{name: "not JSON", resp: `not json`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, got := startRerankServer(t, http.StatusOK, tc.resp)
			_, _, err := provider.CheckConnectivityWithRerank(
				context.Background(), "", srv.URL+"/v1", "m",
			)
			<-got
			var ce *provider.ConnectivityError
			if !errors.As(err, &ce) {
				t.Fatalf("err = %v, want *ConnectivityError", err)
			}
			if !errors.Is(ce.Kind, provider.ErrUpstreamClient) {
				t.Fatalf("ConnectivityError.Kind = %v, want ErrUpstreamClient", ce.Kind)
			}
		})
	}
}
