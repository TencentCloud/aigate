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

//go:build e2e

package e2e

// 本文件覆盖重排入口的真实二进制端到端链路：cohere-rerank 上游（URL 含 /v1）+
// 下游服务模型 + 候选边 + 数据面密钥，网关转发到 mock 上游 /v1/rerank，
// 断言响应回显、原始请求字段保留与用量落库。

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// postRerank 向数据面发起一次 POST /v1/rerank，返回状态码与原始响应体。
func postRerank(t *testing.T, baseURL, key string, payload map[string]any) (int, []byte) {
	t.Helper()
	return doRequest(t, http.MethodPost, baseURL+"/v1/rerank", key, mustJSON(t, payload))
}

func TestE2E_DataPlane_Rerank(t *testing.T) {
	bin := requireEnv(t, envBinKey)
	dsn := requireEnv(t, envDSNKey)

	rerankMock := newUpstreamMock(kindOpenAI)
	t.Cleanup(rerankMock.Close)

	gw := startGateway(t, bin, dsn)

	var (
		rerankToken      string
		rerankModelRowID int64
		rerankDownstream string
		rerankServiceID  int64
	)

	t.Run("1. prepare: a cohere-rerank upstream, a downstream name, its edge and a key", func(t *testing.T) {
		owner := createUser(t, gw.baseURL, "e2e-rerank-owner", 0)
		credID := m3bCreateCredential(t, gw.baseURL, adminToken, "e2e-rerank-cred", upstreamAPIKey)
		rerankModelRowID, rerankServiceID, rerankDownstream = newDownstream(
			t, gw.baseURL, "e2e-rerank-model", rerankMock.URL()+"/v1", "cohere-rerank",
			map[string]any{"credential_id": credID})
		rerankToken = createKey(t, gw.baseURL, map[string]any{
			"name":     "e2e-rerank-key",
			"user_id":  owner.ID,
			"bindings": []map[string]any{{"service_model_id": rerankServiceID}},
		}).Token
	})

	t.Run("2. POST /v1/rerank forwards raw fields and echoes the downstream model", func(t *testing.T) {
		status, body := postRerank(t, gw.baseURL, rerankToken, map[string]any{
			"model":     rerankDownstream,
			"query":     "what is a gateway?",
			"documents": []string{"a proxy", "an LLM gateway"},
			"top_n":     1,
		})
		if status != http.StatusOK {
			t.Fatalf("POST /v1/rerank expected 200, got %d, response: %s", status, body)
		}
		want := strings.Replace(rerankBody, `"model":"e2e-rerank-model"`, `"model":"`+rerankDownstream+`"`, 1)
		if got := string(body); got != want {
			t.Errorf("response should echo only the downstream model:\n got %s\nwant %s", got, want)
		}

		got := rerankMock.lastRequest()
		if got.Path != "/v1/rerank" {
			t.Errorf("the rerank upstream path should be /v1/rerank, got %q", got.Path)
		}
		var sent struct {
			Model     string   `json:"model"`
			Query     string   `json:"query"`
			Documents []string `json:"documents"`
			TopN      int      `json:"top_n"`
		}
		if err := json.Unmarshal(got.Body, &sent); err != nil {
			t.Fatalf("decode upstream request body: %v, body: %s", err, got.Body)
		}
		if sent.Model != "e2e-rerank-model" || sent.Query != "what is a gateway?" ||
			len(sent.Documents) != 2 || sent.Documents[0] != "a proxy" ||
			sent.Documents[1] != "an LLM gateway" || sent.TopN != 1 {
			t.Errorf("upstream request body = %+v, want query/documents/top_n intact", sent)
		}
		if auth := got.Headers.Get("Authorization"); auth != "Bearer "+upstreamAPIKey {
			t.Errorf("the rerank upstream Authorization should carry the credential secret, got %q", auth)
		}
	})

	t.Run("3. the rerank usage is booked synchronously", func(t *testing.T) {
		db := openE2EDB(t, dsn)
		waitFor(t, "database reachable", usagePollTimeout, db.Ping)

		// mock 回固定 usage.total_tokens=18；重排入口强制 completion=0、total=prompt（input_only 口径）。
		waitFor(
			t,
			fmt.Sprintf("rerank usage is persisted (provider_model_id=%d)", rerankModelRowID),
			usagePollTimeout,
			func() error {
				var prompt, completion, total, statusCode int
				err := db.QueryRow(
					`SELECT prompt_tokens, completion_tokens, total_tokens, status_code
					 FROM llm_usage_logs WHERE provider_model_id = ? ORDER BY id DESC LIMIT 1`,
					rerankModelRowID,
				).Scan(&prompt, &completion, &total, &statusCode)
				if errors.Is(err, sql.ErrNoRows) {
					return fmt.Errorf("currently no usage row for provider_model_id=%d", rerankModelRowID)
				}
				if err != nil {
					return err
				}
				if prompt != 18 || completion != 0 || total != 18 {
					return fmt.Errorf("usage row = prompt %d completion %d total %d, want 18/0/18",
						prompt, completion, total)
				}
				if statusCode != http.StatusOK {
					return fmt.Errorf("usage row status_code = %d, want 200", statusCode)
				}
				return nil
			},
		)
		t.Logf("rerank usage landed for provider_model_id=%d", rerankModelRowID)
	})
}
