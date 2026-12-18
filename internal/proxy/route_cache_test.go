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

// 本文件用黑盒 HTTP 测试钉住「按分类频率复用路由决策（路由决策缓存）」：
// 同一会话内的后续请求命中缓存，不再调用决策模型；命中路径不拉运行态快照；
// 缓存值失效或出现新轮次时重新判定并覆盖缓存。

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"aigate/internal/billing"
	"aigate/internal/model"
	"aigate/internal/proxy"
	"aigate/internal/routecache"
	"aigate/internal/routemetrics"
)

// snapshotMetrics 记录 Snapshot 调用次数（命中路径不拉快照的判据）。
type snapshotMetrics struct {
	calls int
}

func (m *snapshotMetrics) Snapshot(context.Context, []uint) map[uint]routemetrics.State {
	m.calls++
	return nil
}
func (m *snapshotMetrics) Begin(context.Context, uint) routemetrics.Attempt {
	return noopAttempt{}
}
func (m *snapshotMetrics) ObserveLatency(context.Context, uint, routemetrics.LatencyKind, time.Duration) {
}
func (m *snapshotMetrics) Close() error { return nil }

type noopAttempt struct{}

func (noopAttempt) Finish(routemetrics.Outcome) {}

// routingCacheEnv 是路由决策缓存用例的夹具：autoEnv 的两个候选 + 决策模型，
// 网关 handler 装配内存缓存（可选同时装配记录快照调用次数的运行态指标）。
type routingCacheEnv struct {
	*autoEnv
	svc     *model.AIModel
	chosen  *model.AIModel
	cheap   *model.AIModel
	token   string
	metrics *snapshotMetrics
}

// newRoutingCacheEnv 装配一套路由决策缓存用例：svc 两个候选（cheap priority 0 / chosen priority 1），
// 决策模型固定选 chosen-model。frequency 为空表示沿用库默认（every_request）。
func newRoutingCacheEnv(t *testing.T, frequency string, withSnapshots bool) *routingCacheEnv {
	t.Helper()
	a := newAutoEnv(t, nil)
	decider := a.mustCreateDecisionModel(t, "decider")
	cheap := a.mustCreateChatModel(t, "cheap-model")
	chosen := a.mustCreateChatModel(t, "chosen-model")
	a.addPrice(t, cheap.ID, 100)
	a.addPrice(t, chosen.ID, 10_000)
	svc := a.mustCreateService(t, "svc", decider.ID)
	a.addTarget(t, svc, cheap.ID, 0)
	a.addTarget(t, svc, chosen.ID, 1)
	if frequency != "" {
		updated, err := a.store.UpdateServiceModel(ctx(), svc.ID, map[string]any{
			"classification_frequency": frequency,
		})
		if err != nil {
			t.Fatalf("update classification frequency: %v", err)
		}
		svc = updated
	}
	_, token := a.bindKey(t, svc.ID)

	rc := &routingCacheEnv{autoEnv: a, svc: svc, chosen: chosen, cheap: cheap, token: token}
	h := proxy.NewHandler(a.store, a.usage, 429)
	h.SetAutoPriceSource(billing.NewStoreSource(a.store))
	h.SetRouteCache(routecache.NewMemory())
	if withSnapshots {
		rc.metrics = &snapshotMetrics{}
		h.SetRouterMetrics(rc.metrics)
	}
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	a.server = srv
	a.client = srv.Client()
	return rc
}

// multiTurnFor 把 multiTurnBody 的模型名替换为 name。
func multiTurnFor(name string) string {
	return strings.Replace(multiTurnBody, "%s", name, 1)
}

// convHeaders 是一次带会话头的请求头。
func convHeaders(session string) map[string]string {
	return map[string]string{"X-Conversation-ID": session}
}

// chat 发一次请求并断言 200，返回 X-AIGate-Routed-Model。
func (rc *routingCacheEnv) chat(t *testing.T, body string, headers map[string]string) string {
	t.Helper()
	resp := rc.postChat(t, rc.token, body, headers)
	assertStatus(t, resp, http.StatusOK)
	routed := resp.Header.Get("X-AIGate-Routed-Model")
	_ = readBody(t, resp)
	return routed
}

// every_request（默认）：连续两次同会话请求都重新判定。
func TestRouteCacheEveryRequestJudgesEveryTime(t *testing.T) {
	rc := newRoutingCacheEnv(t, "", false)
	body := multiTurnFor("svc")

	rc.chat(t, body, convHeaders("sess-1"))
	rc.chat(t, body, convHeaders("sess-1"))

	if got := rc.decRec.Calls(); got != 2 {
		t.Fatalf("decision model calls = %d, want 2 (every_request must not cache)", got)
	}
}

// per_session：同会话第二次请求命中缓存（决策调用不增、路由结果与第一次相同）。
func TestRouteCachePerSessionReusesDecision(t *testing.T) {
	rc := newRoutingCacheEnv(t, model.ClassificationFrequencyPerSession, false)
	body := multiTurnFor("svc")

	first := rc.chat(t, body, convHeaders("sess-1"))
	if first != "chosen-model" {
		t.Fatalf("first routed model = %q, want chosen-model", first)
	}
	second := rc.chat(t, body, convHeaders("sess-1"))
	if second != first {
		t.Fatalf("second routed model = %q, want %q (cache replay)", second, first)
	}
	if got := rc.decRec.Calls(); got != 1 {
		t.Fatalf("decision model calls = %d, want 1 (per_session cache hit)", got)
	}
}

// per_session：x-deepseek-harness-session-id 头同样是会话键，命中缓存。
func TestRouteCacheHarnessSessionHeaderHits(t *testing.T) {
	rc := newRoutingCacheEnv(t, model.ClassificationFrequencyPerSession, false)
	body := multiTurnFor("svc")
	headers := map[string]string{"x-deepseek-harness-session-id": "harness-sess-1"}

	rc.chat(t, body, headers)
	rc.chat(t, body, headers)

	if got := rc.decRec.Calls(); got != 1 {
		t.Fatalf("decision model calls = %d, want 1 (harness session header must cache)", got)
	}
}

// per_session：命中缓存路径不拉运行态快照。
func TestRouteCacheHitSkipsRuntimeSnapshot(t *testing.T) {
	rc := newRoutingCacheEnv(t, model.ClassificationFrequencyPerSession, true)
	body := multiTurnFor("svc")

	rc.chat(t, body, convHeaders("sess-1"))
	before := rc.metrics.calls
	rc.chat(t, body, convHeaders("sess-1"))
	if rc.metrics.calls != before {
		t.Fatalf("Snapshot calls on cache hit = %d, want unchanged %d", rc.metrics.calls, before)
	}
}

// per_session：缓存候选不在候选集（策略改判）→ 重判并覆盖缓存。
func TestRouteCacheStaleCandidateReJudges(t *testing.T) {
	rc := newRoutingCacheEnv(t, model.ClassificationFrequencyPerSession, false)
	body := multiTurnFor("svc")

	first := rc.chat(t, body, convHeaders("sess-1"))
	if first != "chosen-model" {
		t.Fatalf("first routed model = %q, want chosen-model", first)
	}
	if got := rc.decRec.Calls(); got != 1 {
		t.Fatalf("decision model calls = %d, want 1", got)
	}
	// 删掉 chosen 候选边：缓存里的 chosen-model 不在候选集 → 重判并覆盖缓存。
	targets, err := rc.store.ListAIModelTargets(ctx(), rc.svc.ID)
	if err != nil {
		t.Fatalf("list targets: %v", err)
	}
	for _, tgt := range targets {
		if tgt.UpstreamID != rc.chosen.ID {
			continue
		}
		if _, err := rc.store.DeleteAIModelTarget(ctx(), tgt.ID); err != nil {
			t.Fatalf("delete target: %v", err)
		}
	}
	routed := rc.chat(t, body, convHeaders("sess-1"))
	if routed != "cheap-model" {
		t.Fatalf("routed model = %q, want cheap-model after stale cache", routed)
	}
	// 覆盖后的缓存应被后续请求命中（只剩 cheap 单候选，不再调用决策模型）。
	before := rc.decRec.Calls()
	routed = rc.chat(t, body, convHeaders("sess-1"))
	if routed != "cheap-model" {
		t.Fatalf("routed model = %q, want cheap-model from overwritten cache", routed)
	}
	if got := rc.decRec.Calls(); got != before {
		t.Fatalf("decision model calls = %d, want unchanged %d after cache overwrite", got, before)
	}
}

// per_message + X-Conversation-Request-ID 同值 → 命中缓存。
func TestRouteCachePerMessageSameTurnRequestIDHits(t *testing.T) {
	rc := newRoutingCacheEnv(t, model.ClassificationFrequencyPerMessage, false)
	body := multiTurnFor("svc")
	headers := map[string]string{
		"X-Conversation-ID":         "sess-1",
		"X-Conversation-Request-ID": "req-1",
	}

	rc.chat(t, body, headers)
	if got := rc.decRec.Calls(); got != 1 {
		t.Fatalf("decision model calls = %d, want 1 after first request", got)
	}
	rc.chat(t, body, headers)
	if got := rc.decRec.Calls(); got != 1 {
		t.Fatalf("decision model calls = %d, want 1 (same turn request id must hit cache)", got)
	}
}

// per_message + X-Conversation-Request-ID 换值 → 新一轮重判。
func TestRouteCachePerMessageNewTurnRequestIDReJudges(t *testing.T) {
	rc := newRoutingCacheEnv(t, model.ClassificationFrequencyPerMessage, false)
	body := multiTurnFor("svc")
	headers := map[string]string{
		"X-Conversation-ID":         "sess-1",
		"X-Conversation-Request-ID": "req-1",
	}

	rc.chat(t, body, headers)
	headers["X-Conversation-Request-ID"] = "req-2"
	rc.chat(t, body, headers)

	if got := rc.decRec.Calls(); got != 2 {
		t.Fatalf("decision model calls = %d, want 2 (new turn request id must re-judge)", got)
	}
}

// per_message 无头：第二次请求最新活动消息是工具结果 → 命中缓存。
func TestRouteCachePerMessageToolResultHits(t *testing.T) {
	rc := newRoutingCacheEnv(t, model.ClassificationFrequencyPerMessage, false)
	first := multiTurnFor("svc")
	toolTurn := `{"model":"svc","messages":[` +
		`{"role":"user","content":"analyze this system"},` +
		`{"role":"assistant","content":"sure"},` +
		`{"role":"tool","content":"tool result"}]}`

	rc.chat(t, first, convHeaders("sess-1"))
	if got := rc.decRec.Calls(); got != 1 {
		t.Fatalf("decision model calls = %d, want 1", got)
	}
	rc.chat(t, toolTurn, convHeaders("sess-1"))
	if got := rc.decRec.Calls(); got != 1 {
		t.Fatalf("decision model calls = %d, want 1 (tool-result continuation must hit cache)", got)
	}
}

// per_message 无头：新真人 user 文本 → 新一轮重判。
func TestRouteCachePerMessageNewHumanTurnReJudges(t *testing.T) {
	rc := newRoutingCacheEnv(t, model.ClassificationFrequencyPerMessage, false)
	first := multiTurnFor("svc")
	second := `{"model":"svc","messages":[` +
		`{"role":"user","content":"analyze this system"},` +
		`{"role":"assistant","content":"sure"},` +
		`{"role":"user","content":"now please do a different thing"}]}`

	rc.chat(t, first, convHeaders("sess-1"))
	rc.chat(t, second, convHeaders("sess-1"))

	if got := rc.decRec.Calls(); got != 2 {
		t.Fatalf("decision model calls = %d, want 2 (new human turn must re-judge)", got)
	}
}

// 无会话头 + per_session → 每次判断（不查缓存）。
func TestRouteCachePerSessionWithoutSessionHeaderJudgesEachTime(t *testing.T) {
	rc := newRoutingCacheEnv(t, model.ClassificationFrequencyPerSession, false)
	body := multiTurnFor("svc")

	rc.chat(t, body, nil)
	rc.chat(t, body, nil)

	if got := rc.decRec.Calls(); got != 2 {
		t.Fatalf("decision model calls = %d, want 2 (no session header must not cache)", got)
	}
}

// 缓存里 down:<id> 命中 → 走 down 下钻，内层按自身频率，两层都校验。
func TestRouteCacheDownCandidateHit(t *testing.T) {
	// 第一层是我们的 per_session 判定命中；内层 down 是单候选（不调决策模型），
	// 见 TestRouteCacheDownInnerDecisionHit 覆盖内层多候选按自身频率复用。
	a := newAutoEnv(t, nil)
	decider := a.mustCreateDecisionModel(t, "decider")
	up := a.mustCreateChatModel(t, "chosen-model")
	down := mustCreateDown(t, a.store, "down-b")
	mustAddTarget(t, a.store, down.ID, up.ID, 0)
	svc := a.mustCreateService(t, "svc", decider.ID)
	a.addTarget(t, svc, down.ID, 0)
	updated, err := a.store.UpdateServiceModel(ctx(), svc.ID, map[string]any{
		"classification_frequency": model.ClassificationFrequencyPerSession,
	})
	if err != nil {
		t.Fatalf("update classification frequency: %v", err)
	}
	_ = updated
	_, token := a.bindKey(t, svc.ID)

	h := proxy.NewHandler(a.store, a.usage, 429)
	h.SetAutoPriceSource(billing.NewStoreSource(a.store))
	h.SetRouteCache(routecache.NewMemory())
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	a.server = srv
	a.client = srv.Client()

	body := reqWithModel("svc")
	first := postRouted(t, a, token, body, convHeaders("sess-1"))
	if first != "chosen-model" {
		t.Fatalf("routed model = %q, want chosen-model via down drill", first)
	}
	second := postRouted(t, a, token, body, convHeaders("sess-1"))
	if second != "chosen-model" {
		t.Fatalf("second routed model = %q, want chosen-model via down drill", second)
	}
	// 外层 per_session 命中：内层 down 的单候选不会调用决策模型。
	if got := a.decRec.Calls(); got != 0 {
		t.Fatalf("decision model calls = %d, want 0 (down target has single candidate)", got)
	}
}

// 内层 down 也有决策模型（多候选）：内层按自身频率复用缓存。
func TestRouteCacheDownInnerDecisionHit(t *testing.T) {
	a := newAutoEnv(t, nil)
	decider := a.mustCreateDecisionModel(t, "decider")
	cheap := a.mustCreateChatModel(t, "cheap-model")
	chosen := a.mustCreateChatModel(t, "chosen-model")
	a.addPrice(t, cheap.ID, 100)
	a.addPrice(t, chosen.ID, 10_000)

	// 内层 down：决策策略 + per_session；外层的 svc 是 every_request（默认）。
	inner := &model.AIModel{
		Name:                "inner-down",
		Enabled:             true,
		RoutingStrategy:     "decision",
		RoutingStrategyArgs: mustStrategyConfig(t, a, decider.ID),
	}
	if err := a.store.CreateServiceModel(ctx(), inner); err != nil {
		t.Fatalf("create inner down: %v", err)
	}
	if _, err := a.store.UpdateServiceModel(ctx(), inner.ID, map[string]any{
		"classification_frequency": model.ClassificationFrequencyPerSession,
	}); err != nil {
		t.Fatalf("set inner frequency: %v", err)
	}
	mustAddTarget(t, a.store, inner.ID, cheap.ID, 0)
	mustAddTarget(t, a.store, inner.ID, chosen.ID, 1)

	svc := a.mustCreateService(t, "svc", decider.ID)
	a.addTarget(t, svc, inner.ID, 0)
	_, token := a.bindKey(t, svc.ID)

	h := proxy.NewHandler(a.store, a.usage, 429)
	h.SetAutoPriceSource(billing.NewStoreSource(a.store))
	h.SetRouteCache(routecache.NewMemory())
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	a.server = srv
	a.client = srv.Client()

	body := multiTurnFor("svc")
	first := postRouted(t, a, token, body, convHeaders("sess-1"))
	if first != "chosen-model" {
		t.Fatalf("first routed model = %q, want chosen-model via inner decision", first)
	}
	if got := a.decRec.Calls(); got != 1 {
		t.Fatalf("decision model calls = %d, want 1 (outer svc has single candidate)", got)
	}
	second := postRouted(t, a, token, body, convHeaders("sess-1"))
	if second != "chosen-model" {
		t.Fatalf("second routed model = %q, want chosen-model via inner cache", second)
	}
	// 内层 per_session 命中：内层决策调用不应增加。
	if got := a.decRec.Calls(); got != 1 {
		t.Fatalf("decision model calls = %d, want 1 (inner per_session must hit cache)", got)
	}
}

// fakeCache 包装内存缓存并记录命中写回（Set/SetTurn）次数，用于钉住「命中刷新 TTL」。
type fakeCache struct {
	inner    routecache.Cache
	setCalls int
	turnSets int
}

func (c *fakeCache) Get(ctx context.Context, id uint, session string) (string, bool) {
	return c.inner.Get(ctx, id, session)
}
func (c *fakeCache) Set(ctx context.Context, id uint, session, candidateKey string) {
	c.setCalls++
	c.inner.Set(ctx, id, session, candidateKey)
}
func (c *fakeCache) GetTurn(ctx context.Context, id uint, session string) (string, bool) {
	return c.inner.GetTurn(ctx, id, session)
}
func (c *fakeCache) SetTurn(ctx context.Context, id uint, session, turnID string) {
	c.turnSets++
	c.inner.SetTurn(ctx, id, session, turnID)
}
func (c *fakeCache) Close() error { return c.inner.Close() }

// per_session 命中时重写一次缓存（刷新空闲过期）；per_message 同轮命中也会重写。
func TestRouteCacheHitRefreshesEntry(t *testing.T) {
	a := newAutoEnv(t, nil)
	decider := a.mustCreateDecisionModel(t, "decider")
	cheap := a.mustCreateChatModel(t, "cheap-model")
	chosen := a.mustCreateChatModel(t, "chosen-model")
	a.addPrice(t, cheap.ID, 100)
	a.addPrice(t, chosen.ID, 10_000)
	svc := a.mustCreateService(t, "svc", decider.ID)
	a.addTarget(t, svc, cheap.ID, 0)
	a.addTarget(t, svc, chosen.ID, 1)
	if _, err := a.store.UpdateServiceModel(ctx(), svc.ID, map[string]any{
		"classification_frequency": model.ClassificationFrequencyPerSession,
	}); err != nil {
		t.Fatalf("update classification frequency: %v", err)
	}
	_, token := a.bindKey(t, svc.ID)

	fc := &fakeCache{inner: routecache.NewMemory()}
	h := proxy.NewHandler(a.store, a.usage, 429)
	h.SetAutoPriceSource(billing.NewStoreSource(a.store))
	h.SetRouteCache(fc)
	mux := http.NewServeMux()
	h.Register(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	a.server = srv
	a.client = srv.Client()

	body := multiTurnFor("svc")
	postRouted(t, a, token, body, convHeaders("sess-1"))
	if fc.setCalls != 1 {
		t.Fatalf("Set calls after judge = %d, want 1", fc.setCalls)
	}
	postRouted(t, a, token, body, convHeaders("sess-1"))
	if fc.setCalls != 2 {
		t.Fatalf("Set calls after hit = %d, want 2 (hit must refresh TTL)", fc.setCalls)
	}
}

// mustStrategyConfig 把决策策略配置序列化为 JSON 字符串。
func mustStrategyConfig(t *testing.T, a *autoEnv, decisionModelID uint) string {
	t.Helper()
	if decisionModelID == 0 {
		t.Fatal("decision model id is required")
	}
	cfg := serviceConfig(decisionModelID)
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal strategy config: %v", err)
	}
	return string(b)
}

// postRouted 发一次请求并断言 200，返回 X-AIGate-Routed-Model。
func postRouted(t *testing.T, a *autoEnv, token, body string, headers map[string]string) string {
	t.Helper()
	resp := a.postChat(t, token, body, headers)
	assertStatus(t, resp, http.StatusOK)
	routed := resp.Header.Get("X-AIGate-Routed-Model")
	_ = readBody(t, resp)
	return routed
}
