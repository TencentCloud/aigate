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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"aigate/internal/admin"
	"aigate/internal/agentua"
	"aigate/internal/billing"
	"aigate/internal/model"
)

// settingsQuotaUnitResp 在既有 settingsResp 上补充 quota_unit 字段。
type settingsQuotaUnitResp struct {
	settingsResp
	QuotaUnit string `json:"quota_unit"`
}

// readSettingsQuotaUnit 读取 GET /admin/settings 并解码含 quota_unit 的响应。
func readSettingsQuotaUnit(t *testing.T, srv *httptest.Server, adminToken string) settingsQuotaUnitResp {
	t.Helper()
	status, body := doRequest(t, srv, http.MethodGet, "/admin/settings", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	return mustDecode[settingsQuotaUnitResp](t, body)
}

// settingsCostAlertResp 在既有的 settingsResp 上补充成本告警字段。
type settingsCostAlertResp struct {
	settingsResp
	CostAlertEnabled         bool    `json:"cost_alert_enabled"`
	CostBurnThresholdPercent int     `json:"cost_burn_threshold_percent"`
	CostSpikeMultiplier      float64 `json:"cost_spike_multiplier"`
	CostSpikeMinAmount       int64   `json:"cost_spike_min_amount"`
}

// readSettingsCostAlert 读取 GET /admin/settings 并解码含成本告警字段的响应。
func readSettingsCostAlert(t *testing.T, srv *httptest.Server, adminToken string) settingsCostAlertResp {
	t.Helper()
	status, body := doRequest(t, srv, http.MethodGet, "/admin/settings", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	return mustDecode[settingsCostAlertResp](t, body)
}

// TestSettingsCostAlertFields 覆盖成本告警四字段的默认值、范围校验、局部更新与审计记录。
func TestSettingsCostAlertFields(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)

	assertDefaults := func(t *testing.T) {
		t.Helper()
		got := readSettingsCostAlert(t, srv, adminToken)
		if !got.CostAlertEnabled || got.CostBurnThresholdPercent != 90 ||
			got.CostSpikeMultiplier != 2 || got.CostSpikeMinAmount != 1 {
			t.Errorf("cost alert defaults want true/90/2/1, got %v/%d/%v/%d",
				got.CostAlertEnabled, got.CostBurnThresholdPercent, got.CostSpikeMultiplier, got.CostSpikeMinAmount)
		}
	}
	assertDefaults(t)

	invalid := []struct {
		name    string
		payload map[string]any
		want    string
	}{
		{"burn threshold zero", map[string]any{"cost_burn_threshold_percent": 0},
			"cost_burn_threshold_percent must be between 1 and 100"},
		{"burn threshold above 100", map[string]any{"cost_burn_threshold_percent": 101},
			"cost_burn_threshold_percent must be between 1 and 100"},
		{"spike multiplier below 1", map[string]any{"cost_spike_multiplier": 0.5},
			"cost_spike_multiplier must be between 1 and 1000"},
		{"spike multiplier above 1000", map[string]any{"cost_spike_multiplier": 1001},
			"cost_spike_multiplier must be between 1 and 1000"},
		{"spike min amount negative", map[string]any{"cost_spike_min_amount": -1},
			"cost_spike_min_amount must not be negative"},
	}
	for _, tc := range invalid {
		t.Run("invalid "+tc.name, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, tc.payload)
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; msg != tc.want {
				t.Errorf("error message = %q, want %q", msg, tc.want)
			}
			assertDefaults(t)
		})
	}

	status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
		"cost_alert_enabled":          true,
		"cost_burn_threshold_percent": 80,
		"cost_spike_multiplier":       3.5,
		"cost_spike_min_amount":       500,
	})
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[settingsCostAlertResp](t, body)
	if !got.CostAlertEnabled || got.CostBurnThresholdPercent != 80 ||
		got.CostSpikeMultiplier != 3.5 || got.CostSpikeMinAmount != 500 {
		t.Errorf("update response want true/80/3.5/500, got %v/%d/%v/%d",
			got.CostAlertEnabled, got.CostBurnThresholdPercent, got.CostSpikeMultiplier, got.CostSpikeMinAmount)
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
		"cost_alert_enabled": false,
	})
	assertStatus(t, status, http.StatusOK, body)
	got = mustDecode[settingsCostAlertResp](t, body)
	if got.CostAlertEnabled || got.CostBurnThresholdPercent != 80 ||
		got.CostSpikeMultiplier != 3.5 || got.CostSpikeMinAmount != 500 {
		t.Errorf("partial update want false/80/3.5/500, got %v/%d/%v/%d",
			got.CostAlertEnabled, got.CostBurnThresholdPercent, got.CostSpikeMultiplier, got.CostSpikeMinAmount)
	}
	readBack := readSettingsCostAlert(t, srv, adminToken)
	if readBack.CostAlertEnabled || readBack.CostBurnThresholdPercent != 80 ||
		readBack.CostSpikeMultiplier != 3.5 || readBack.CostSpikeMinAmount != 500 {
		t.Errorf("read-back want false/80/3.5/500, got %v/%d/%v/%d",
			readBack.CostAlertEnabled, readBack.CostBurnThresholdPercent, readBack.CostSpikeMultiplier, readBack.CostSpikeMinAmount)
	}

	rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
		Action:       "update",
		ResourceType: "settings",
	})
	fields := make(map[string]map[string]any)
	for _, row := range rows {
		for _, change := range decodeAuditChanges(t, row) {
			field, _ := change["field"].(string)
			fields[field] = change
		}
	}
	for _, field := range []string{
		"cost_alert_enabled",
		"cost_burn_threshold_percent",
		"cost_spike_multiplier",
		"cost_spike_min_amount",
	} {
		if _, ok := fields[field]; !ok {
			t.Errorf("audit changes missing field %q: %+v", field, fields)
		}
	}
	if change := fields["cost_alert_enabled"]; change["before"] != true || change["after"] != false {
		t.Errorf("cost_alert_enabled audit change = %+v, want before=true after=false", change)
	}
	if change := fields["cost_burn_threshold_percent"]; change["before"] != float64(90) || change["after"] != float64(80) {
		t.Errorf("cost_burn_threshold_percent audit change = %+v, want before=90 after=80", change)
	}
	if change := fields["cost_spike_multiplier"]; change["before"] != float64(2) || change["after"] != float64(3.5) {
		t.Errorf("cost_spike_multiplier audit change = %+v, want before=2 after=3.5", change)
	}
	if change := fields["cost_spike_min_amount"]; change["before"] != float64(1) || change["after"] != float64(500) {
		t.Errorf("cost_spike_min_amount audit change = %+v, want before=1 after=500", change)
	}
}

// newAgentUAServer 装配带真实 User-Agent 规范化规则引擎的管理面服务：
// 引擎在构造时同步 Start（写入初始规则并启动后台 TTL 刷新），并预置管理员。
func newAgentUAServer(t *testing.T) (*httptest.Server, *model.Store, string, *agentua.Engine) {
	t.Helper()
	store := newTestStore(t)
	eng := agentua.NewEngine(store)
	if err := eng.Start(context.Background()); err != nil {
		t.Fatalf("start agent ua engine: %v", err)
	}
	t.Cleanup(eng.Stop)
	mux := http.NewServeMux()
	admin.Register(mux, store, billing.NewStoreSource(store), nil, nil, nil, nil, nil, eng)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	_, token := seedAdmin(t, store)
	return srv, store, token, eng
}

// TestGetSettings_Defaults 覆盖首次读取返回默认值并落库单例。
func TestGetSettings_Defaults(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/settings", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[settingsQuotaUnitResp](t, body)
	if got.QuotaUnit != "token" {
		t.Errorf("quota_unit default want token, got %q", got.QuotaUnit)
	}
	if got.DefaultTokenQuotaRules != "[]" {
		t.Errorf("default_token_quota_rules default want [], got %q", got.DefaultTokenQuotaRules)
	}
	if got.GlobalTokenQuotaRules != "[]" {
		t.Errorf("global_token_quota_rules default want [], got %q", got.GlobalTokenQuotaRules)
	}
	if got.GlobalQuotaScope != "site" {
		t.Errorf("global_quota_scope default want site, got %q", got.GlobalQuotaScope)
	}
	if got.GlobalRPMLimit != 0 || got.GlobalTPMLimit != 0 || got.GlobalMaxParallelRequests != 0 {
		t.Errorf("global limits default want 0/0/0, got %d/%d/%d",
			got.GlobalRPMLimit, got.GlobalTPMLimit, got.GlobalMaxParallelRequests)
	}
	if got.AgentUARules == nil || len(got.AgentUARules) != 0 {
		t.Errorf("agent_ua_rules default want empty array, got %+v", got.AgentUARules)
	}
	if !strings.Contains(string(body), `"agent_ua_rules":[]`) {
		t.Errorf("agent_ua_rules must encode as empty array, body: %s", body)
	}
}

// TestSettingsAgentUARulesValidation 覆盖规则字段的严格校验：
// 非数组、非法正则、捕获组与固定名约束、非规范名、未知字段全部 400，且失败不部分落库。
func TestSettingsAgentUARulesValidation(t *testing.T) {
	srv, _, token, _ := newAgentUAServer(t)

	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"object is not an array", `{"agent_ua_rules":{}}`, "agent_ua_rules must be a JSON array"},
		{"null is not an array", `{"agent_ua_rules":null}`, "agent_ua_rules must be a JSON array"},
		{"invalid regexp", `{"agent_ua_rules":[{"pattern":"("}]}`, "agent_ua_rules[0].pattern is not a valid regular expression"},
		{"capture rule without capture", `{"agent_ua_rules":[{"pattern":"^a"}]}`, "a rule without name must contain exactly one capture group"},
		{"fixed name with capture", `{"agent_ua_rules":[{"pattern":"^(a)","name":"x"}]}`, "a rule with a fixed name must not contain capture groups"},
		{"non-canonical name", `{"agent_ua_rules":[{"pattern":"^a","name":"X"}]}`, "agent_ua_rules[0].name must be a canonical agent name"},
		{"unknown field", `{"agent_ua_rules":[{"pattern":"^(a)","bogus":1}]}`, "unknown field"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, body := doRawRequest(t, srv, http.MethodPut, "/admin/settings", token, tc.raw)
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; !strings.Contains(msg, tc.want) {
				t.Errorf("error = %q, want containing %q", msg, tc.want)
			}
		})
	}

	t.Run("invalid update does not partially persist", func(t *testing.T) {
		status, body := doRawRequest(t, srv, http.MethodPut, "/admin/settings", token,
			`{"agent_ua_rules":[{"pattern":"^Keep/","name":"keep-me"}]}`)
		assertStatus(t, status, http.StatusOK, body)
		status, body = doRawRequest(t, srv, http.MethodPut, "/admin/settings", token, `{"agent_ua_rules":{}}`)
		assertStatus(t, status, http.StatusBadRequest, body)

		status, body = doRequest(t, srv, http.MethodGet, "/admin/settings", token, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[settingsResp](t, body)
		if len(got.AgentUARules) != 1 ||
			got.AgentUARules[0] != (agentua.Rule{Pattern: "^Keep/", Name: "keep-me"}) {
			t.Errorf("agent_ua_rules after rejected update want previous set, got %+v", got.AgentUARules)
		}
	})
}

// TestSettingsAgentUARulesRoundTripAndReload 覆盖规则初始化、写入回显、写后同步重载，
// 其他字段局部更新不影响规则，以及显式清空后规则不再命中。
func TestSettingsAgentUARulesRoundTripAndReload(t *testing.T) {
	srv, _, token, eng := newAgentUAServer(t)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/settings", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	initial := mustDecode[settingsResp](t, body)
	if len(initial.AgentUARules) == 0 {
		t.Fatalf("initial agent_ua_rules must be seeded, got %+v", initial.AgentUARules)
	}
	foundCodex := false
	for _, rule := range initial.AgentUARules {
		if rule.Name == "" && strings.Contains(strings.ToLower(rule.Pattern), "codex") {
			foundCodex = true
			break
		}
	}
	if !foundCodex {
		t.Fatalf("initial agent_ua_rules must contain a codex capture rule, got %+v", initial.AgentUARules)
	}

	status, body = doRawRequest(t, srv, http.MethodPut, "/admin/settings", token,
		`{"agent_ua_rules":[{"pattern":"^MyTool/","name":"my-tool"},{"pattern":"^(codex)"}]}`)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[settingsResp](t, body)
	if len(got.AgentUARules) != 2 ||
		got.AgentUARules[0] != (agentua.Rule{Pattern: "^MyTool/", Name: "my-tool"}) ||
		got.AgentUARules[1] != (agentua.Rule{Pattern: "^(codex)"}) {
		t.Fatalf("agent_ua_rules response = %+v", got.AgentUARules)
	}
	if name := eng.Parse("MyTool/1.0"); name != "my-tool" {
		t.Errorf("Parse(MyTool/1.0) = %q, want my-tool", name)
	}
	if name := eng.Parse("codex_cli/1"); name != "codex" {
		t.Errorf("Parse(codex_cli/1) = %q, want codex", name)
	}

	status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", token, map[string]any{
		"user_key_limit": 7,
	})
	assertStatus(t, status, http.StatusOK, body)
	got = mustDecode[settingsResp](t, body)
	if len(got.AgentUARules) != 2 || got.AgentUARules[0].Name != "my-tool" {
		t.Errorf("unrelated update must keep agent_ua_rules, got %+v", got.AgentUARules)
	}

	status, body = doRawRequest(t, srv, http.MethodPut, "/admin/settings", token, `{"agent_ua_rules":[]}`)
	assertStatus(t, status, http.StatusOK, body)
	got = mustDecode[settingsResp](t, body)
	if got.AgentUARules == nil || len(got.AgentUARules) != 0 {
		t.Errorf("explicit empty rules want [], got %+v", got.AgentUARules)
	}
	if !strings.Contains(string(body), `"agent_ua_rules":[]`) {
		t.Errorf("empty agent_ua_rules must encode as [], body: %s", body)
	}
	if name := eng.Parse("codex_cli/1"); name != "" {
		t.Errorf("Parse(codex_cli/1) after clearing rules = %q, want empty", name)
	}
}

// TestSettingsAgentUARulesAudit 覆盖更新规则时审计记录包含 agent_ua_rules 字段差异。
func TestSettingsAgentUARulesAudit(t *testing.T) {
	srv, _, token, _ := newAgentUAServer(t)

	status, body := doRawRequest(t, srv, http.MethodPut, "/admin/settings", token,
		`{"agent_ua_rules":[{"pattern":"^AuditTool/","name":"audit-tool"}]}`)
	assertStatus(t, status, http.StatusOK, body)

	status, body = doRequest(t, srv, http.MethodGet,
		"/admin/audit-logs?resource_type=settings&action=update&page_size=10", token, nil)
	assertStatus(t, status, http.StatusOK, body)
	resp := mustDecode[auditLogListResp](t, body)
	if len(resp.Logs) == 0 {
		t.Fatalf("no settings audit log found, body: %s", body)
	}
	for _, change := range resp.Logs[0].Changes {
		if change["field"] == "agent_ua_rules" {
			return
		}
	}
	t.Fatalf("agent_ua_rules change not found in logs[0].changes: %+v", resp.Logs[0].Changes)
}

// TestSettingsQuotaUnit 覆盖 quota_unit 的读取、切换守卫、同请求校验与审计记录。
func TestSettingsQuotaUnit(t *testing.T) {
	const (
		tokenRule = `[{"mode":"day","limit":10}]`
		costRule  = `[{"mode":"day","limit":100,"unit":"cost"}]`
	)

	t.Run("invalid unit rejected", func(t *testing.T) {
		srv, _, adminToken := newAdminServer(t)

		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit": "money",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		if msg := decodeError(t, body).Error.Message; msg != "quota_unit must be token or cost" {
			t.Errorf("error message = %q, want %q", msg, "quota_unit must be token or cost")
		}
		if got := readSettingsQuotaUnit(t, srv, adminToken).QuotaUnit; got != "token" {
			t.Errorf("quota_unit after rejected update want token, got %q", got)
		}
	})

	t.Run("switch without rules and back", func(t *testing.T) {
		srv, _, adminToken := newAdminServer(t)

		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit": "cost",
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[settingsQuotaUnitResp](t, body); got.QuotaUnit != "cost" {
			t.Errorf("update response quota_unit want cost, got %q", got.QuotaUnit)
		}
		if got := readSettingsQuotaUnit(t, srv, adminToken).QuotaUnit; got != "cost" {
			t.Errorf("read-back quota_unit want cost, got %q", got)
		}

		status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit": "token",
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[settingsQuotaUnitResp](t, body); got.QuotaUnit != "token" {
			t.Errorf("update response quota_unit want token, got %q", got.QuotaUnit)
		}
	})

	t.Run("blocked by user rules", func(t *testing.T) {
		srv, _, adminToken := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username":          "quota-user",
			"token_quota_rules": tokenRule,
			"email":             "quota-user@example.com",
			"password":          "secret123",
		})
		assertStatus(t, status, http.StatusCreated, body)

		status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit": "cost",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		const want = "quota_unit cannot be changed while quota rules exist in users.token_quota_rules"
		if msg := decodeError(t, body).Error.Message; msg != want {
			t.Errorf("error message = %q, want %q", msg, want)
		}
		got := readSettingsQuotaUnit(t, srv, adminToken)
		if got.QuotaUnit != "token" {
			t.Errorf("quota_unit after blocked switch want token, got %q", got.QuotaUnit)
		}
	})

	t.Run("blocked by limit -1 rule", func(t *testing.T) {
		srv, _, adminToken := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username":          "unlimited-user",
			"token_quota_rules": `[{"mode":"day","limit":-1}]`,
			"email":             "unlimited-user@example.com",
			"password":          "secret123",
		})
		assertStatus(t, status, http.StatusCreated, body)

		status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit": "cost",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		const want = "quota_unit cannot be changed while quota rules exist in users.token_quota_rules"
		if msg := decodeError(t, body).Error.Message; msg != want {
			t.Errorf("error message = %q, want %q", msg, want)
		}
		if got := readSettingsQuotaUnit(t, srv, adminToken).QuotaUnit; got != "token" {
			t.Errorf("quota_unit after blocked switch want token, got %q", got)
		}
	})

	t.Run("blocked scopes sorted and joined", func(t *testing.T) {
		srv, _, adminToken := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodPost, "/admin/user-groups", adminToken, map[string]any{
			"name":              "quota-group",
			"token_quota_rules": tokenRule,
		})
		assertStatus(t, status, http.StatusCreated, body)
		status, body = doRequest(t, srv, http.MethodPost, "/admin/users", adminToken, map[string]any{
			"username":          "quota-user-two",
			"token_quota_rules": tokenRule,
			"email":             "quota-user-two@example.com",
			"password":          "secret123",
		})
		assertStatus(t, status, http.StatusCreated, body)

		status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit": "cost",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		const want = "quota_unit cannot be changed while quota rules exist in user_groups.token_quota_rules, users.token_quota_rules"
		if msg := decodeError(t, body).Error.Message; msg != want {
			t.Errorf("error message = %q, want %q", msg, want)
		}
	})

	t.Run("no quota_unit does not trigger guard", func(t *testing.T) {
		srv, _, adminToken := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"default_token_quota_rules": tokenRule,
		})
		assertStatus(t, status, http.StatusOK, body)

		status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"user_key_limit": 3,
		})
		assertStatus(t, status, http.StatusOK, body)
		got := readSettingsQuotaUnit(t, srv, adminToken)
		if got.QuotaUnit != "token" {
			t.Errorf("quota_unit want token, got %q", got.QuotaUnit)
		}
		if got.DefaultTokenQuotaRules != tokenRule {
			t.Errorf("default_token_quota_rules want %q, got %q", tokenRule, got.DefaultTokenQuotaRules)
		}
	})

	t.Run("legacy empty unit without quota_unit does not trigger guard", func(t *testing.T) {
		srv, store, adminToken := newAdminServer(t)
		if _, err := store.GetSettings(context.Background()); err != nil {
			t.Fatalf("ensure settings row: %v", err)
		}
		if _, err := store.UpdateSettings(context.Background(), map[string]any{"quota_unit": ""}); err != nil {
			t.Fatalf("reset quota_unit to empty: %v", err)
		}
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"default_token_quota_rules": tokenRule,
		})
		assertStatus(t, status, http.StatusOK, body)

		status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"user_key_limit": 3,
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := readSettingsQuotaUnit(t, srv, adminToken).QuotaUnit; got != "token" {
			t.Errorf("quota_unit fallback want token, got %q", got)
		}
	})

	t.Run("same request clears settings rules and switches", func(t *testing.T) {
		srv, _, adminToken := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"default_token_quota_rules": tokenRule,
		})
		assertStatus(t, status, http.StatusOK, body)

		status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit":                "cost",
			"default_token_quota_rules": "[]",
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[settingsQuotaUnitResp](t, body)
		if got.QuotaUnit != "cost" || got.DefaultTokenQuotaRules != "[]" {
			t.Errorf("want quota_unit cost and default rules [], got %q / %q", got.QuotaUnit, got.DefaultTokenQuotaRules)
		}
		if back := readSettingsQuotaUnit(t, srv, adminToken); back.QuotaUnit != "cost" || back.DefaultTokenQuotaRules != "[]" {
			t.Errorf("read-back want quota_unit cost and default rules [], got %q / %q", back.QuotaUnit, back.DefaultTokenQuotaRules)
		}
	})

	t.Run("same request switch and new cost rules", func(t *testing.T) {
		srv, _, adminToken := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit":               "cost",
			"global_token_quota_rules": costRule,
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[settingsQuotaUnitResp](t, body)
		if got.QuotaUnit != "cost" || got.GlobalTokenQuotaRules != costRule {
			t.Errorf("want quota_unit cost and global cost rules %q, got %q / %q", costRule, got.QuotaUnit, got.GlobalTokenQuotaRules)
		}
		back := readSettingsQuotaUnit(t, srv, adminToken)
		if back.QuotaUnit != "cost" || back.GlobalTokenQuotaRules != costRule {
			t.Errorf("read-back want quota_unit cost and global cost rules %q, got %q / %q", costRule, back.QuotaUnit, back.GlobalTokenQuotaRules)
		}
	})

	t.Run("same request switch with old unit rules rejected", func(t *testing.T) {
		srv, _, adminToken := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit":                "cost",
			"default_token_quota_rules": tokenRule,
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		if msg := decodeError(t, body).Error.Message; !strings.Contains(msg, "does not match quota_unit") {
			t.Errorf("error message = %q, want containing %q", msg, "does not match quota_unit")
		}
		back := readSettingsQuotaUnit(t, srv, adminToken)
		if back.QuotaUnit != "token" || back.DefaultTokenQuotaRules != "[]" {
			t.Errorf("rejected switch should not update anything, got quota_unit %q / rules %q", back.QuotaUnit, back.DefaultTokenQuotaRules)
		}
	})

	t.Run("cost set rejects token rules without quota_unit", func(t *testing.T) {
		srv, _, adminToken := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit": "cost",
		})
		assertStatus(t, status, http.StatusOK, body)

		status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"default_token_quota_rules": tokenRule,
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		back := readSettingsQuotaUnit(t, srv, adminToken)
		if back.QuotaUnit != "cost" || back.DefaultTokenQuotaRules != "[]" {
			t.Errorf("rejected token rules should not update anything, got quota_unit %q / rules %q", back.QuotaUnit, back.DefaultTokenQuotaRules)
		}
	})

	t.Run("provided settings rules are ignored but unprovided existing rules block", func(t *testing.T) {
		srv, _, adminToken := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"default_token_quota_rules": tokenRule,
		})
		assertStatus(t, status, http.StatusOK, body)
		status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"global_token_quota_rules": tokenRule,
		})
		assertStatus(t, status, http.StatusOK, body)

		status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit":                "cost",
			"default_token_quota_rules": "[]",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
		const want = "quota_unit cannot be changed while quota rules exist in settings.global_token_quota_rules"
		if msg := decodeError(t, body).Error.Message; msg != want {
			t.Errorf("error message = %q, want %q", msg, want)
		}
		back := readSettingsQuotaUnit(t, srv, adminToken)
		if back.QuotaUnit != "token" || back.DefaultTokenQuotaRules != tokenRule || back.GlobalTokenQuotaRules != tokenRule {
			t.Errorf("blocked switch should not update anything, got %+v", back)
		}

		status, body = doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit":                "cost",
			"default_token_quota_rules": "[]",
			"global_token_quota_rules":  "[]",
		})
		assertStatus(t, status, http.StatusOK, body)
		back = readSettingsQuotaUnit(t, srv, adminToken)
		if back.QuotaUnit != "cost" || back.DefaultTokenQuotaRules != "[]" || back.GlobalTokenQuotaRules != "[]" {
			t.Errorf("want quota_unit cost and both rules cleared, got %+v", back)
		}
	})

	t.Run("audit records quota_unit change", func(t *testing.T) {
		srv, store, adminToken := newAdminServer(t)
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"quota_unit": "cost",
		})
		assertStatus(t, status, http.StatusOK, body)

		rows := loadAuditRows(t, store, model.AdminAuditLogFilter{
			Action:       "update",
			ResourceType: "settings",
		})
		if len(rows) == 0 {
			t.Fatalf("missing settings audit row")
		}
		change := auditChangeByField(t, decodeAuditChanges(t, rows[0]), "quota_unit")
		if change["before"] != "token" || change["after"] != "cost" {
			t.Errorf("quota_unit audit change = %+v, want before=token after=cost", change)
		}
	})
}

// TestUpdateSettings_HierarchyLimits 覆盖全站 RPM/TPM/并发上限的更新回显、回读、清零与负值拒绝。
func TestUpdateSettings_HierarchyLimits(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
		"global_rpm_limit":             60,
		"global_tpm_limit":             60000,
		"global_max_parallel_requests": 8,
	})
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[settingsResp](t, body)
	if got.GlobalRPMLimit != 60 || got.GlobalTPMLimit != 60000 || got.GlobalMaxParallelRequests != 8 {
		t.Fatalf("update response want (60, 60000, 8), got (%d, %d, %d)",
			got.GlobalRPMLimit, got.GlobalTPMLimit, got.GlobalMaxParallelRequests)
	}

	status, body = doRequest(t, srv, http.MethodGet, "/admin/settings", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got = mustDecode[settingsResp](t, body)
	if got.GlobalRPMLimit != 60 || got.GlobalTPMLimit != 60000 || got.GlobalMaxParallelRequests != 8 {
		t.Fatalf("read-back want (60, 60000, 8), got (%d, %d, %d)",
			got.GlobalRPMLimit, got.GlobalTPMLimit, got.GlobalMaxParallelRequests)
	}
	if got.GlobalQuotaScope != "site" {
		t.Errorf("read-back global_quota_scope want site, got %q", got.GlobalQuotaScope)
	}

	t.Run("zero means unlimited", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"global_rpm_limit":             0,
			"global_tpm_limit":             0,
			"global_max_parallel_requests": 0,
		})
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[settingsResp](t, body)
		if got.GlobalRPMLimit != 0 || got.GlobalTPMLimit != 0 || got.GlobalMaxParallelRequests != 0 {
			t.Fatalf("zero update want 0/0/0, got %d/%d/%d",
				got.GlobalRPMLimit, got.GlobalTPMLimit, got.GlobalMaxParallelRequests)
		}
	})

	for _, field := range []string{
		"global_rpm_limit",
		"global_tpm_limit",
		"global_max_parallel_requests",
	} {
		t.Run("negative "+field, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
				field: -1,
			})
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; !strings.Contains(msg, field) {
				t.Errorf("error = %q, want containing %q", msg, field)
			}
		})
	}
}

// TestUpdateSettings_Partial 覆盖局部更新：只改传入字段，其余保持。
func TestUpdateSettings_Partial(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)
	const rules = `[{"mode":"day","limit":2000000}]`

	status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
		"default_token_quota_rules": rules,
	})
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[settingsResp](t, body)
	if got.DefaultTokenQuotaRules != rules {
		t.Errorf("default_token_quota_rules want %q, got %q", rules, got.DefaultTokenQuotaRules)
	}
	if got.GlobalTokenQuotaRules != "[]" || got.GlobalQuotaScope != "site" {
		t.Errorf("unset fields should not change, got %+v", got)
	}

	t.Run("switch scope", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"global_quota_scope": "group",
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[settingsResp](t, body); got.GlobalQuotaScope != "group" {
			t.Errorf("global_quota_scope want group, got %q", got.GlobalQuotaScope)
		}
	})

	t.Run("read back persisted value", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/settings", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[settingsResp](t, body)
		if got.DefaultTokenQuotaRules != rules {
			t.Errorf("read-back default_token_quota_rules want %q, got %q", rules, got.DefaultTokenQuotaRules)
		}
		if got.GlobalQuotaScope != "group" {
			t.Errorf("read-back global_quota_scope want group, got %q", got.GlobalQuotaScope)
		}
	})
}

// TestUpdateSettings_Validation 覆盖配额规则格式轻校验与作用域枚举校验。
func TestUpdateSettings_Validation(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	invalidRules := []string{"not-json", "{}", "null", `""`, ""}
	for _, raw := range invalidRules {
		t.Run("invalid rule "+raw, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
				"default_token_quota_rules": raw,
			})
			assertStatus(t, status, http.StatusBadRequest, body)
		})
	}

	t.Run("invalid scope", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"global_quota_scope": "global",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
	})

	t.Run("empty object does not error", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{})
		assertStatus(t, status, http.StatusOK, body)
	})
}

// TestUpdateSettings_RuleValidation 覆盖配额规则深度校验与规范化：
// 重复 mode / limit<-1 / 非法 mode / 非法 refresh → 400；custom 缺 start 自动填充锚点后落库。
func TestUpdateSettings_RuleValidation(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)

	invalid := []string{
		`[{"mode":"day","limit":1},{"mode":"day","limit":2}]`,
		`[{"mode":"day","limit":-2}]`,
		`[{"mode":"week","limit":1}]`,
		`[{"mode":"custom","limit":1,"refresh":"hourly"}]`,
		`[{"mode":"custom","limit":1,"start":200,"end":100}]`,
	}
	for _, raw := range invalid {
		t.Run("invalid rule "+raw, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
				"default_token_quota_rules": raw,
			})
			assertStatus(t, status, http.StatusBadRequest, body)
		})
	}

	t.Run("custom anchor auto-filled and normalized", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"default_token_quota_rules": `[{"mode":"custom","limit":100}]`,
		})
		assertStatus(t, status, http.StatusOK, body)

		var rules []struct {
			Mode    string `json:"mode"`
			Limit   int    `json:"limit"`
			Start   *int64 `json:"start"`
			Refresh string `json:"refresh"`
		}
		got := mustDecode[settingsResp](t, body)
		if err := json.Unmarshal([]byte(got.DefaultTokenQuotaRules), &rules); err != nil {
			t.Fatalf("decode persisted rules: %v, rules: %s", err, got.DefaultTokenQuotaRules)
		}
		if len(rules) != 1 || rules[0].Mode != "custom" || rules[0].Limit != 100 ||
			rules[0].Start == nil || rules[0].Refresh != "none" {
			t.Errorf("custom rule should fill in start and refresh=none, got %s", got.DefaultTokenQuotaRules)
		}
	})

	t.Run("global rules empty array means explicitly unlimited", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"global_token_quota_rules": "[]",
		})
		assertStatus(t, status, http.StatusOK, body)
		if got := mustDecode[settingsResp](t, body); got.GlobalTokenQuotaRules != "[]" {
			t.Errorf("global_token_quota_rules want [], got %q", got.GlobalTokenQuotaRules)
		}
	})

	t.Run("empty string explicitly rejected", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodPut, "/admin/settings", adminToken, map[string]any{
			"global_token_quota_rules": "",
		})
		assertStatus(t, status, http.StatusBadRequest, body)
	})
}
