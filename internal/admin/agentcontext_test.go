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

package admin_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"aigate/internal/admin"
	"aigate/internal/agentcontext"
	"aigate/internal/billing"
	"aigate/internal/model"
)

// newAgentContextServer 装配带真实 Agent 上下文引擎的管理面服务；引擎只做一次
// 同步 Reload，不启动后台 TTL 刷新（测试不需要后台 goroutine）。
func newAgentContextServer(t *testing.T) (*httptest.Server, *model.Store, string, *agentcontext.Engine) {
	t.Helper()
	store := newTestStore(t)
	eng := agentcontext.NewEngine(store)
	if err := eng.Reload(context.Background()); err != nil {
		t.Fatalf("initial agent context reload: %v", err)
	}
	mux := http.NewServeMux()
	admin.Register(mux, store, billing.NewStoreSource(store), nil, nil, nil, nil, eng, nil)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	_, token := seedAdmin(t, store)
	return srv, store, token, eng
}

type agentContextPolicyItem struct {
	ID        uint            `json:"id"`
	Agent     string          `json:"agent"`
	Enabled   bool            `json:"enabled"`
	Config    json.RawMessage `json:"config"`
	CreatedAt string          `json:"created_at"`
	UpdatedAt string          `json:"updated_at"`
}

type agentContextPolicyList struct {
	Items []agentContextPolicyItem `json:"items"`
}

func doRawRequest(t *testing.T, srv *httptest.Server, method, path, bearer, body string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatalf("build request %s %s: %v", method, path, err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("request %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read %s %s response: %v", method, path, err)
	}
	return resp.StatusCode, raw
}

// TestAgentContextPoliciesCRUDAndList 覆盖创建全局与 Agent 策略、列表包裹结构、
// 单项查询字段一致以及 config 的规范化落库。
func TestAgentContextPoliciesCRUDAndList(t *testing.T) {
	srv, _, token, _ := newAgentContextServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token, map[string]any{
		"agent":   "",
		"enabled": true,
		"config": map[string]any{
			"prompt": map[string]any{
				"system": map[string]any{"mode": "append", "text": "GLOBAL"},
			},
		},
	})
	assertStatus(t, status, http.StatusCreated, body)
	global := mustDecode[agentContextPolicyItem](t, body)
	if global.ID == 0 || global.Agent != "" || !global.Enabled || global.CreatedAt == "" || global.UpdatedAt == "" {
		t.Fatalf("unexpected global policy response: %s", body)
	}

	// 省略 agent 视为全局默认；省略 enabled 视为 true；缺省 mode 归一化为 keep。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token, map[string]any{
		"config": map[string]any{
			"prompt": map[string]any{
				"system":              map[string]any{},
				"user_message_suffix": "SUFFIX",
			},
		},
	})
	assertStatus(t, status, http.StatusBadRequest, body) // 已存在全局策略 -> 冲突

	status, body = doRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token, map[string]any{
		"agent": "codex",
		"config": map[string]any{
			"prompt": map[string]any{
				"system":              map[string]any{},
				"user_message_suffix": "SUFFIX",
			},
		},
	})
	assertStatus(t, status, http.StatusCreated, body)
	codex := mustDecode[agentContextPolicyItem](t, body)
	if codex.Agent != "codex" || !codex.Enabled {
		t.Fatalf("unexpected codex policy response: %s", body)
	}
	var normalized struct {
		Prompt struct {
			System struct {
				Mode string `json:"mode"`
				Text string `json:"text"`
			} `json:"system"`
			UserMessageSuffix string `json:"user_message_suffix"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(codex.Config, &normalized); err != nil {
		t.Fatalf("decode normalized config: %v, raw: %s", err, codex.Config)
	}
	if normalized.Prompt.System.Mode != "keep" || normalized.Prompt.System.Text != "" ||
		normalized.Prompt.UserMessageSuffix != "SUFFIX" {
		t.Fatalf("config not normalized: %s", codex.Config)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/agent-context/policies", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	list := mustDecode[agentContextPolicyList](t, body)
	if len(list.Items) != 2 {
		t.Fatalf("list want 2 items, got %d: %s", len(list.Items), body)
	}
	if list.Items[0].ID != global.ID || list.Items[1].ID != codex.ID {
		t.Fatalf("list order/ids unexpected: %s", body)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/agent-context/policies/"+itoa(codex.ID), token, nil)
	assertStatus(t, status, http.StatusOK, body)
	single := mustDecode[agentContextPolicyItem](t, body)
	if single.ID != codex.ID || single.Agent != "codex" || string(single.Config) != string(codex.Config) {
		t.Fatalf("get single mismatch: %s vs %s", body, codex.Config)
	}
}

// TestAgentContextPoliciesPartialUpdate 覆盖 PUT 局部更新：省略字段保持不变，
// 修改 enabled 与 config 均能持久化。
func TestAgentContextPoliciesPartialUpdate(t *testing.T) {
	srv, _, token, _ := newAgentContextServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token, map[string]any{
		"agent": "codex",
		"config": map[string]any{
			"prompt": map[string]any{"user_message_suffix": "SUFFIX"},
		},
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[agentContextPolicyItem](t, body)

	status, body = doRequest(t, srv, http.MethodPut, "/admin/agent-context/policies/"+itoa(created.ID), token, map[string]any{
		"enabled": false,
	})
	assertStatus(t, status, http.StatusOK, body)
	updated := mustDecode[agentContextPolicyItem](t, body)
	if updated.Agent != "codex" || updated.Enabled {
		t.Fatalf("partial update did not preserve agent or apply enabled: %s", body)
	}
	if string(updated.Config) != string(created.Config) {
		t.Fatalf("partial update changed config: %s vs %s", updated.Config, created.Config)
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/agent-context/policies/"+itoa(created.ID), token, map[string]any{
		"config": map[string]any{
			"prompt": map[string]any{"system": map[string]any{"mode": "clear"}},
		},
	})
	assertStatus(t, status, http.StatusOK, body)
	updated = mustDecode[agentContextPolicyItem](t, body)
	if updated.Enabled {
		t.Fatalf("config-only update should keep enabled=false: %s", body)
	}
	var cfg struct {
		Prompt struct {
			System struct {
				Mode string `json:"mode"`
			} `json:"system"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(updated.Config, &cfg); err != nil || cfg.Prompt.System.Mode != "clear" {
		t.Fatalf("config-only update not persisted: %s, err=%v", updated.Config, err)
	}

	// 省略所有字段也应保留现状。
	status, body = doRequest(t, srv, http.MethodPut, "/admin/agent-context/policies/"+itoa(created.ID), token, map[string]any{})
	assertStatus(t, status, http.StatusOK, body)
	unchanged := mustDecode[agentContextPolicyItem](t, body)
	if unchanged.Agent != "codex" || unchanged.Enabled || string(unchanged.Config) != string(updated.Config) {
		t.Fatalf("empty update changed state: %s", body)
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/agent-context/policies/999999", token, map[string]any{"enabled": true})
	assertStatus(t, status, http.StatusNotFound, body)
}

// TestAgentContextPoliciesValidation 覆盖非法 JSON、未知字段、非法 mode、非法 agent 与重复 agent。
func TestAgentContextPoliciesValidation(t *testing.T) {
	srv, _, token, _ := newAgentContextServer(t)

	cases := []struct {
		name string
		raw  string
	}{
		{"invalid json", `{"agent":`},
		{"unknown body field", `{"agent":"codex","bogus":1,"config":{"prompt":{}}}`},
		{"missing config", `{"agent":"codex"}`},
		{"unknown config field", `{"agent":"codex","config":{"prompt":{"system":{"mode":"append","text":"x","bogus":1}}}}`},
		{"invalid mode", `{"agent":"codex","config":{"prompt":{"system":{"mode":"weird"}}}}`},
		{"append without text", `{"agent":"codex","config":{"prompt":{"system":{"mode":"append"}}}}`},
		{"noop with text", `{"agent":"codex","config":{"prompt":{"system":{"mode":"keep","text":"x"}}}}`},
		{"invalid json type", `"not-an-object"`},
	}
	for _, tc := range cases {
		status, body := doRawRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token, tc.raw)
		if status != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d, body: %s", tc.name, status, body)
		}
	}

	// 非法 agent 标识（非归一化形式）。
	status, body := doRawRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token,
		`{"agent":"Codex","config":{"prompt":{}}}`)
	assertStatus(t, status, http.StatusBadRequest, body)

	// 合法创建后重复 agent 返回 400。
	status, body = doRawRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token,
		`{"agent":"codex","config":{"prompt":{}}}`)
	assertStatus(t, status, http.StatusCreated, body)
	status, body = doRawRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token,
		`{"agent":"codex","config":{"prompt":{}}}`)
	assertStatus(t, status, http.StatusBadRequest, body)

	// 非法 ID 与不存在 ID。
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agent-context/policies/abc", token, nil)
	assertStatus(t, status, http.StatusBadRequest, body)
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agent-context/policies/999999", token, nil)
	assertStatus(t, status, http.StatusNotFound, body)
}

// TestAgentContextPoliciesDelete 覆盖删除后查询 404。
func TestAgentContextPoliciesDelete(t *testing.T) {
	srv, _, token, _ := newAgentContextServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token, map[string]any{
		"agent": "codex",
		"config": map[string]any{
			"prompt": map[string]any{"user_message_suffix": "SUFFIX"},
		},
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[agentContextPolicyItem](t, body)

	status, body = doRequest(t, srv, http.MethodDelete, "/admin/agent-context/policies/"+itoa(created.ID), token, nil)
	assertStatus(t, status, http.StatusOK, body)
	status, body = doRequest(t, srv, http.MethodGet, "/admin/agent-context/policies/"+itoa(created.ID), token, nil)
	assertStatus(t, status, http.StatusNotFound, body)
	status, body = doRequest(t, srv, http.MethodDelete, "/admin/agent-context/policies/"+itoa(created.ID), token, nil)
	assertStatus(t, status, http.StatusNotFound, body)
}

// TestAgentContextPoliciesEngineReload 覆盖真实引擎：创建后 Apply 立即生效，
// 更新为 disabled 后立即失效，删除后不再生效。
func TestAgentContextPoliciesEngineReload(t *testing.T) {
	srv, _, token, eng := newAgentContextServer(t)

	newBody := func() map[string]any {
		return map[string]any{
			"messages": []any{
				map[string]any{"role": "system", "content": "base"},
				map[string]any{"role": "user", "content": "hello"},
			},
		}
	}
	if eng.Apply("codex", agentcontext.RouteChat, newBody()) {
		t.Fatal("empty engine should not rewrite")
	}

	status, body := doRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token, map[string]any{
		"agent": "codex",
		"config": map[string]any{
			"prompt": map[string]any{
				"system":              map[string]any{"mode": "append", "text": "INJECTED"},
				"user_message_suffix": "TAIL",
			},
		},
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[agentContextPolicyItem](t, body)

	payload := newBody()
	if !eng.Apply("codex", agentcontext.RouteChat, payload) {
		t.Fatal("create should reload engine and rewrite matching agent")
	}
	msgs := payload["messages"].([]any)
	if got := msgs[0].(map[string]any)["content"]; !strings.Contains(got.(string), "INJECTED") {
		t.Fatalf("system prompt not injected: %v", got)
	}
	if got := msgs[1].(map[string]any)["content"]; !strings.Contains(got.(string), "TAIL") {
		t.Fatalf("user suffix not injected: %v", got)
	}
	if eng.Apply("other", agentcontext.RouteChat, newBody()) {
		t.Fatal("non-matching agent should not rewrite")
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/agent-context/policies/"+itoa(created.ID), token,
		map[string]any{"enabled": false})
	assertStatus(t, status, http.StatusOK, body)
	if eng.Apply("codex", agentcontext.RouteChat, newBody()) {
		t.Fatal("disabled policy should not rewrite after update")
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/agent-context/policies/"+itoa(created.ID), token,
		map[string]any{"enabled": true})
	assertStatus(t, status, http.StatusOK, body)
	if !eng.Apply("codex", agentcontext.RouteChat, newBody()) {
		t.Fatal("re-enabled policy should rewrite after update")
	}

	status, body = doRequest(t, srv, http.MethodDelete, "/admin/agent-context/policies/"+itoa(created.ID), token, nil)
	assertStatus(t, status, http.StatusOK, body)
	if eng.Apply("codex", agentcontext.RouteChat, newBody()) {
		t.Fatal("deleted policy should not rewrite after delete")
	}
}

// agentContextConfigView 只解码验收关心的字段：prompt.system.mode 与二期三个禁用名单。
type agentContextConfigView struct {
	Prompt struct {
		System struct {
			Mode string `json:"mode"`
		} `json:"system"`
	} `json:"prompt"`
	Tools *struct {
		Disabled []string `json:"disabled"`
	} `json:"tools"`
	MCP *struct {
		DisabledServers []string `json:"disabled_servers"`
	} `json:"mcp"`
	Skills *struct {
		Disabled []string `json:"disabled"`
	} `json:"skills"`
}

// TestAgentContextPoliciesToolFilters 覆盖二期三个禁用名单在创建、详情与局部更新
// 请求中的校验与规范化返回：重复项去重并保持首次出现顺序，未知段/字段返回 400。
func TestAgentContextPoliciesToolFilters(t *testing.T) {
	srv, _, token, _ := newAgentContextServer(t)

	status, body := doRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token, map[string]any{
		"agent": "codex",
		"config": map[string]any{
			"prompt": map[string]any{},
			"tools":  map[string]any{"disabled": []string{"exec", "search", "exec"}},
			"mcp":    map[string]any{"disabled_servers": []string{"workchat", "calendar", "workchat"}},
			"skills": map[string]any{"disabled": []string{"alpha", "beta", "alpha"}},
		},
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[agentContextPolicyItem](t, body)
	var cfg agentContextConfigView
	if err := json.Unmarshal(created.Config, &cfg); err != nil {
		t.Fatalf("decode created config: %v, raw: %s", err, created.Config)
	}
	if cfg.Prompt.System.Mode != "keep" {
		t.Fatalf("prompt.system.mode want keep, got %q: %s", cfg.Prompt.System.Mode, created.Config)
	}
	if cfg.Tools == nil || !reflect.DeepEqual(cfg.Tools.Disabled, []string{"exec", "search"}) {
		t.Fatalf("tools.disabled not normalized: %s", created.Config)
	}
	if cfg.MCP == nil || !reflect.DeepEqual(cfg.MCP.DisabledServers, []string{"workchat", "calendar"}) {
		t.Fatalf("mcp.disabled_servers not normalized: %s", created.Config)
	}
	if cfg.Skills == nil || !reflect.DeepEqual(cfg.Skills.Disabled, []string{"alpha", "beta"}) {
		t.Fatalf("skills.disabled not normalized: %s", created.Config)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/agent-context/policies/"+itoa(created.ID), token, nil)
	assertStatus(t, status, http.StatusOK, body)
	single := mustDecode[agentContextPolicyItem](t, body)
	if string(single.Config) != string(created.Config) {
		t.Fatalf("detail config mismatch: %s vs %s", single.Config, created.Config)
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/agent-context/policies/"+itoa(created.ID), token, map[string]any{
		"config": map[string]any{
			"prompt": map[string]any{"system": map[string]any{"mode": "clear"}},
			"tools":  map[string]any{"disabled": []string{"fetch"}},
			"skills": map[string]any{"disabled": []string{"gamma"}},
		},
	})
	assertStatus(t, status, http.StatusOK, body)
	updated := mustDecode[agentContextPolicyItem](t, body)
	if updated.Agent != "codex" {
		t.Fatalf("config update changed agent: %s", body)
	}
	cfg = agentContextConfigView{}
	if err := json.Unmarshal(updated.Config, &cfg); err != nil {
		t.Fatalf("decode updated config: %v, raw: %s", err, updated.Config)
	}
	if cfg.Prompt.System.Mode != "clear" ||
		cfg.Tools == nil || !reflect.DeepEqual(cfg.Tools.Disabled, []string{"fetch"}) ||
		cfg.MCP != nil ||
		cfg.Skills == nil || !reflect.DeepEqual(cfg.Skills.Disabled, []string{"gamma"}) {
		t.Fatalf("updated config not normalized: %s", updated.Config)
	}
}

// TestAgentContextPoliciesToolFiltersValidation 覆盖三个禁用名单的 400 校验：
// 未知段（如 foo）、段内未知字段、名单空字符串与纯空白项，且失败写入不改变已有策略。
func TestAgentContextPoliciesToolFiltersValidation(t *testing.T) {
	srv, _, token, _ := newAgentContextServer(t)

	invalid := []struct {
		name string
		raw  string
		want string
	}{
		{"unknown top-level section", `{"agent":"codex","config":{"prompt":{},"foo":{}}}`, `unknown field "foo"`},
		{"unknown tools field", `{"agent":"codex","config":{"tools":{"blocked":[]}}}`, `unknown field "blocked"`},
		{"unknown mcp field", `{"agent":"codex","config":{"mcp":{"disabled":[]}}}`, `unknown field "disabled"`},
		{"unknown skills field", `{"agent":"codex","config":{"skills":{"blocked":[]}}}`, `unknown field "blocked"`},
		{"empty tools entry", `{"agent":"codex","config":{"tools":{"disabled":["exec",""]}}}`, `agent context tools.disabled must not contain empty entries`},
		{"whitespace tools entry", `{"agent":"codex","config":{"tools":{"disabled":[" "]}}}`, `agent context tools.disabled must not contain empty entries`},
		{"empty mcp entry", `{"agent":"codex","config":{"mcp":{"disabled_servers":[""]}}}`, `agent context mcp.disabled_servers must not contain empty entries`},
		{"empty skills entry", `{"agent":"codex","config":{"skills":{"disabled":["alpha",""]}}}`, `agent context skills.disabled must not contain empty entries`},
	}
	for _, tc := range invalid {
		status, body := doRawRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token, tc.raw)
		if status != http.StatusBadRequest {
			t.Errorf("%s: want 400, got %d, body: %s", tc.name, status, body)
			continue
		}
		if msg := decodeError(t, body).Error.Message; !strings.Contains(msg, tc.want) {
			t.Errorf("%s: error message %q does not contain %q", tc.name, msg, tc.want)
		}
	}

	// 列表应为空：所有非法写入都未落库。
	status, body := doRequest(t, srv, http.MethodGet, "/admin/agent-context/policies", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	if list := mustDecode[agentContextPolicyList](t, body); len(list.Items) != 0 {
		t.Fatalf("invalid writes persisted rows: %s", body)
	}

	// 合法创建后，PUT 传入空名单项返回 400 且保留原配置。
	status, body = doRequest(t, srv, http.MethodPost, "/admin/agent-context/policies", token, map[string]any{
		"agent": "codex",
		"config": map[string]any{
			"tools": map[string]any{"disabled": []string{"exec"}},
		},
	})
	assertStatus(t, status, http.StatusCreated, body)
	created := mustDecode[agentContextPolicyItem](t, body)

	status, body = doRawRequest(t, srv, http.MethodPut, "/admin/agent-context/policies/"+itoa(created.ID), token,
		`{"config":{"skills":{"disabled":[""]}}}`)
	if status != http.StatusBadRequest {
		t.Fatalf("PUT empty skills entry: want 400, got %d body: %s", status, body)
	}
	if msg := decodeError(t, body).Error.Message; !strings.Contains(msg, "agent context skills.disabled must not contain empty entries") {
		t.Fatalf("PUT empty skills entry: unexpected message %q", msg)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/agent-context/policies/"+itoa(created.ID), token, nil)
	assertStatus(t, status, http.StatusOK, body)
	if got := mustDecode[agentContextPolicyItem](t, body); string(got.Config) != string(created.Config) {
		t.Fatalf("failed update changed config: %s vs %s", got.Config, created.Config)
	}
}
