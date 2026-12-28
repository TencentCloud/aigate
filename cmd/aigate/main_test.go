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

// Package main 白盒测试单二进制入口的路由装配：入口包不可被外部导入，故只能同包驱动装配函数。
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/accounting"
	"aigate/internal/agentgw"
	"aigate/internal/billing"
	"aigate/internal/config"
	"aigate/internal/guardrail"
	"aigate/internal/metrics"
	"aigate/internal/model"
	"aigate/internal/proxy"
	"aigate/internal/requestlog"
)

// newDeploymentMux 复刻 run() 的装配顺序：先注册数据面，再装配 MCP 与管理面，
// 最后挂上根路径兜底；返回真实 mux 供 httptest 逐路径断言。
func newDeploymentMux(t *testing.T) *http.ServeMux {
	t.Helper()

	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "deploy.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		_ = store.Close()
		t.Fatalf("migrate test db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	src := billing.NewStoreSource(store)
	mux := http.NewServeMux()
	biller := billing.NewEngine(src, time.UTC)
	usage := accounting.NewRecorder(store, biller)
	worker := accounting.NewWorker(store)
	worker.Start()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		worker.Stop(ctx)
	})
	proxyHandler := proxy.NewHandler(store, usage, 429)
	proxyHandler.SetQuotaCostEstimator(biller)
	proxyHandler.SetQuotaFailOpen(false)
	proxyHandler.Register(mux)
	mux.Handle("GET /metrics", metricsHandler(store, true, metrics.NewCollector()))

	agw := agentgw.NewGateway(store)
	cfg := &config.Config{MCPCallRetentionDays: 30, AgentCallRetentionDays: 30}
	gw, err := registerMCPGateway(context.Background(), mux, store, src, nil, cfg, nil, nil, agw, nil)
	if err != nil {
		t.Fatalf("registerMCPGateway: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := gw.Close(ctx); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := agw.Stop(ctx); err != nil {
			t.Errorf("Stop: %v", err)
		}
	})

	// 与 run() 一致：未匹配路径保持 404。
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	return mux
}

// TestDeploymentAccountingWorkerLifecycle 钉死 main 的用量投影装配：worker 启动后处理到期
// outbox；停机时 Stop 在预算内返回且可重复调用；Stop 后后台循环已退出（不再处理新任务）。
func TestDeploymentAccountingWorkerLifecycle(t *testing.T) {
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "worker-lifecycle.db"))
	if err != nil {
		t.Fatalf("open test db: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		_ = store.Close()
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	// 与 run() 一致：同一个 billing engine 传给同步记账器与配额估算器。
	biller := billing.NewEngine(billing.NewStoreSource(store), time.UTC)
	_ = accounting.NewRecorder(store, biller)

	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	insertDueOutbox := func(id string) {
		t.Helper()
		entry := model.LLMUsageLog{
			UsageID:      &id,
			UserID:       7,
			Endpoint:     "/v1/chat/completions",
			PromptTokens: 1,
			TotalTokens:  1,
			StatusCode:   200,
			CreatedAt:    now,
		}
		payload, err := json.Marshal(&entry)
		if err != nil {
			t.Fatalf("marshal outbox payload: %v", err)
		}
		if _, err := store.InsertUsageLogIdempotent(ctx, &entry); err != nil {
			t.Fatalf("insert usage ledger: %v", err)
		}
		row := &model.UsageOutbox{
			UsageID:       id,
			Status:        model.UsageOutboxPending,
			NextAttemptAt: now.Add(-time.Minute),
			Payload:       string(payload),
			CreatedAt:     now,
			UpdatedAt:     now,
		}
		if err := store.InsertUsageOutbox(ctx, row); err != nil {
			t.Fatalf("insert usage outbox: %v", err)
		}
	}
	outboxStatus := func(id string) string {
		t.Helper()
		var row model.UsageOutbox
		if err := store.UnscopedDB().Where("usage_id = ?", id).First(&row).Error; err != nil {
			t.Fatalf("read outbox %q: %v", id, err)
		}
		return row.Status
	}

	firstID := strings.Repeat("d", 64)
	insertDueOutbox(firstID)
	worker := accounting.NewWorker(store)
	worker.Start()
	deadline := time.Now().Add(5 * time.Second)
	for outboxStatus(firstID) != model.UsageOutboxDone {
		if time.Now().After(deadline) {
			t.Fatalf("worker did not process due outbox in time")
		}
		time.Sleep(10 * time.Millisecond)
	}

	stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	start := time.Now()
	worker.Stop(stopCtx)
	if stopCtx.Err() != nil {
		t.Fatalf("worker.Stop did not return within shutdown budget: %v", stopCtx.Err())
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("worker.Stop took %v, want prompt return", elapsed)
	}

	// Stop 之后后台循环不再处理新任务。
	secondID := strings.Repeat("e", 64)
	insertDueOutbox(secondID)
	time.Sleep(1200 * time.Millisecond)
	if got := outboxStatus(secondID); got != model.UsageOutboxPending {
		t.Fatalf("outbox processed after Stop: status = %s", got)
	}

	// 停机序列与 defer 可能重复调用 Stop：第二次必须立即返回。
	againCtx, cancelAgain := context.WithTimeout(context.Background(), time.Second)
	defer cancelAgain()
	start = time.Now()
	worker.Stop(againCtx)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("second Stop took %v, want immediate return", elapsed)
	}
}

// deploymentRequest 走真实 mux 发一次请求（不经网络，仅用 httptest 录制响应）。
func deploymentRequest(t *testing.T, mux *http.ServeMux, method, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

// TestVersionHandlerReportsRequestLogFeature 钉死 /version 的 features.request_logs：
// 未装配 reader（请求日志路由不注册）为 false，装配后为 true；既有构建信息字段保持不变。
func TestVersionHandlerReportsRequestLogFeature(t *testing.T) {
	reader, err := requestlog.Open(context.Background(), "none", nil)
	if err != nil {
		t.Fatalf("open none request log: %v", err)
	}
	cases := []struct {
		name   string
		reader requestlog.Reader
		want   bool
	}{
		{name: "disabled", reader: nil, want: false},
		{name: "enabled", reader: reader, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			versionHandler(tc.reader).ServeHTTP(rec, httptest.NewRequest("GET", "/version", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body.String())
			}
			var body struct {
				Version  string          `json:"version"`
				Commit   string          `json:"commit"`
				Features json.RawMessage `json:"features"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode response: %v; body: %s", err, rec.Body.String())
			}
			if body.Version == "" || body.Commit == "" {
				t.Fatalf("build info fields missing: %s", rec.Body.String())
			}
			var features map[string]bool
			if err := json.Unmarshal(body.Features, &features); err != nil {
				t.Fatalf("decode features: %v; body: %s", err, rec.Body.String())
			}
			if got, ok := features["request_logs"]; !ok || got != tc.want {
				t.Fatalf("features.request_logs = %v (present=%t), want %t; body: %s", got, ok, tc.want, rec.Body.String())
			}
		})
	}
}

// newMetricsStore 建临时库并写入一个启用的管理员，返回其明文 token 供 Bearer 鉴权断言。
func newMetricsStore(t *testing.T) (*model.Store, string) {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "metrics.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		_ = store.Close()
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	plain, hash, _, err := model.GenerateToken(model.TokenPrefixAccess)
	if err != nil {
		t.Fatalf("generate admin token: %v", err)
	}
	if err := store.CreateUser(context.Background(), &model.User{
		Username: "root", Role: model.RoleAdmin, Enabled: true,
		APITokenHash: hash,
	}); err != nil {
		t.Fatalf("create admin: %v", err)
	}
	return store, plain
}

// TestMetricsHandlerRequiresAdmin 钉死 /metrics 默认需 admin token，显式 public 才免鉴权。
func TestMetricsHandlerRequiresAdmin(t *testing.T) {
	store, token := newMetricsStore(t)
	c := metrics.NewCollector()

	cases := []struct {
		name          string
		public        bool
		authorization string
		wantStatus    int
	}{
		{name: "default rejects anonymous", public: false, wantStatus: http.StatusUnauthorized},
		{
			name: "default allows admin", public: false,
			authorization: "Bearer " + token, wantStatus: http.StatusOK,
		},
		{name: "public allows anonymous", public: true, wantStatus: http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
			if tc.authorization != "" {
				req.Header.Set("Authorization", tc.authorization)
			}
			rec := httptest.NewRecorder()
			metricsHandler(store, tc.public, c).ServeHTTP(rec, req)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if tc.wantStatus != http.StatusOK {
				return
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain; version=0.0.4") {
				t.Errorf("Content-Type = %q, want Prometheus text format", ct)
			}
			if !strings.Contains(rec.Body.String(), "# HELP aigate_requests_total ") {
				t.Errorf("body 缺少 aigate_requests_total 帮助行: %s", rec.Body.String())
			}
		})
	}
}

// TestDeploymentRegistersMetricsRoute 核对 run() 的装配顺序里 /metrics 与数据面、管理面共存。
func TestDeploymentRegistersMetricsRoute(t *testing.T) {
	mux := newDeploymentMux(t)

	rec := deploymentRequest(t, mux, "GET", "/metrics")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "# HELP aigate_requests_total ") {
		t.Errorf("GET /metrics body 缺少 aigate_requests_total 帮助行")
	}
}

// TestDeploymentRegistersMCPRoutes 核对 MCP 路由始终挂上，且 /mcp/enabled 只回布尔开关。
func TestDeploymentRegistersMCPRoutes(t *testing.T) {
	mux := newDeploymentMux(t)

	rec := deploymentRequest(t, mux, "GET", "/mcp/enabled")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /mcp/enabled = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode /mcp/enabled: %v", err)
	}
	if len(body) != 1 || body["enabled"] != true {
		t.Errorf("GET /mcp/enabled body = %s, want only {\"enabled\":true}", rec.Body.String())
	}

	// 路由已注册：无凭据打到 MCP handler 走 401，而不是 404。
	rec = deploymentRequest(t, mux, "POST", "/mcp")
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("POST /mcp = %d, want 401; body=%s", rec.Code, rec.Body.String())
	}
}

// TestGuardrailKindsWired 钉死生产装配：四类内置护栏必须经 main 的空导入注册，
// 否则 /admin/guardrails/kinds 缺项、快照加载时 Open 返回 unknown kind。
func TestGuardrailKindsWired(t *testing.T) {
	for _, name := range []string{"keyword", "llm_judge", "decision_model", "http"} {
		k, err := guardrail.Open(name, &guardrail.Deps{})
		if err != nil {
			t.Errorf("Open(%q) = %v, want registered kind", name, err)
			continue
		}
		if k.Name() != name {
			t.Errorf("Open(%q).Name() = %q", name, k.Name())
		}
	}
}

// mainLoggingProbe 记录 logging_only 异步扫描实际跑过的次数。
type mainLoggingProbe struct{ calls atomic.Int64 }

func (*mainLoggingProbe) Name() string                   { return "main-test-logging-probe" }
func (*mainLoggingProbe) Validate(json.RawMessage) error { return nil }
func (*mainLoggingProbe) SupportsMask() bool             { return false }
func (p *mainLoggingProbe) Evaluate(context.Context, *guardrail.EvalInput, json.RawMessage) (*guardrail.Verdict, error) {
	p.calls.Add(1)
	return &guardrail.Verdict{Action: guardrail.ActionAllow}, nil
}

// TestStopGuardrailDrainsLoggingDispatcher 证明停机序列会先排空 logging_only 队列，
// 尾部审计不会因为只调用 eng.Stop 而静默丢失。
func TestStopGuardrailDrainsLoggingDispatcher(t *testing.T) {
	ctx := context.Background()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "shutdown.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	probe := &mainLoggingProbe{}
	guardrail.Register(probe.Name(), func(*guardrail.Deps) guardrail.Kind { return probe })
	g := &model.Guardrail{
		Name: "shutdown-probe", Kind: probe.Name(), Enabled: true,
		EventHooks: `["logging_only"]`, Action: "block", FailureMode: "fail_closed",
		StreamMode: "observe", TimeoutMS: 5000, Config: `{}`,
	}
	if err := store.CreateGuardrail(ctx, g); err != nil {
		t.Fatalf("create guardrail: %v", err)
	}
	if err := store.ReplaceGuardrailBindings(ctx, g.ID, []model.GuardrailBinding{
		{Scope: model.GuardrailScopeSite, Enabled: true},
	}); err != nil {
		t.Fatalf("bind guardrail: %v", err)
	}
	eng := guardrail.NewEngine(store)
	if err := eng.Reload(ctx); err != nil {
		t.Fatalf("reload engine: %v", err)
	}

	d := eng.LoggingDispatcher()
	const jobs = 3
	for i := 0; i < jobs; i++ {
		d.SubmitRequest(guardrail.RequestSnapshot{Texts: []string{"tail-audit"}},
			guardrail.Meta{RequestID: "req-shutdown", Route: "chat.completions"})
	}
	stopGuardrail(ctx, eng)

	if got := probe.calls.Load(); got != jobs {
		t.Errorf("logging_only scans = %d, want %d (dispatcher must be drained)", got, jobs)
	}
	if got := d.Dropped(); got != 0 {
		t.Errorf("dropped = %d, want 0 (no tail audit may be lost)", got)
	}
	// Stop 关过队列：之后的投递只增丢弃计数，不 panic、不阻塞。
	d.SubmitResponse(guardrail.ResponseSnapshot{Texts: []string{"late"}}, guardrail.Meta{})
	if got := d.Dropped(); got != 1 {
		t.Errorf("dropped after Stop = %d, want 1 (queue must be closed)", got)
	}
}
