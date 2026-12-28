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

package guardrail

// 白盒单测：引擎 Reload 按 (kind, config) 复用未变化的 Kind 实例，避免每次刷新重建
// 实现（http 并发信号量被重置、keyword 编译缓存被丢弃）。绑定关系变化不应重建；
// Deps 变化整表淘汰；被删除护栏的缓存项随快照一起淘汰。

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/tokenvault"
)

// reloadProbeKind 是实例复用测试用的 Kind：统计自身被校验的次数。
type reloadProbeKind struct {
	name       string
	invalidCfg string
	validateN  atomic.Int32
}

func (k *reloadProbeKind) Name() string { return k.name }
func (k *reloadProbeKind) Validate(cfg json.RawMessage) error {
	k.validateN.Add(1)
	if k.invalidCfg != "" && string(cfg) == k.invalidCfg {
		return errors.New("bad config")
	}
	return nil
}
func (*reloadProbeKind) SupportsMask() bool { return false }
func (*reloadProbeKind) Evaluate(context.Context, *EvalInput, json.RawMessage) (*Verdict, error) {
	return &Verdict{Action: ActionAllow}, nil
}

// reloadProbeFactory 记录构造出的实例与注入的 Deps。
type reloadProbeFactory struct {
	mu        sync.Mutex
	instances []*reloadProbeKind
	deps      []*Deps
}

func registerReloadProbe(t *testing.T, kind, invalidCfg string) *reloadProbeFactory {
	t.Helper()
	f := &reloadProbeFactory{}
	Register(kind, func(d *Deps) Kind {
		k := &reloadProbeKind{name: kind, invalidCfg: invalidCfg}
		f.mu.Lock()
		f.instances = append(f.instances, k)
		f.deps = append(f.deps, d)
		f.mu.Unlock()
		return k
	})
	return f
}

func (f *reloadProbeFactory) built() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.instances)
}

func (f *reloadProbeFactory) lastDeps() *Deps {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.deps) == 0 {
		return nil
	}
	return f.deps[len(f.deps)-1]
}

// reloadFakeVault 仅用于断言 Deps 注入后的失效行为，不读写任何映射。
type reloadFakeVault struct{}

func (*reloadFakeVault) Put(
	context.Context, tokenvault.Scope, string, string, time.Duration,
) (string, error) {
	return "", nil
}
func (*reloadFakeVault) Snapshot(
	context.Context, tokenvault.Scope, time.Duration,
) (map[string]string, error) {
	return nil, nil
}
func (*reloadFakeVault) Close() error { return nil }

func probeImpl(t *testing.T, e *Engine, id uint) *reloadProbeKind {
	t.Helper()
	entry, ok := e.current().byID[id]
	if !ok {
		t.Fatalf("快照中缺少护栏 %d", id)
	}
	impl, ok := entry.impl.(*reloadProbeKind)
	if !ok {
		t.Fatalf("护栏 %d 的实现类型 = %T, want *reloadProbeKind", id, entry.impl)
	}
	return impl
}

// TestReloadReusesKindInstanceWhenConfigUnchanged 钉住：配置与绑定都不变时，
// Reload 复用同一 Kind 实例、不调用构造器、不重复 Validate。
func TestReloadReusesKindInstanceWhenConfigUnchanged(t *testing.T) {
	ctx := context.Background()
	store := newEngineTestStore(t)
	const kindName = "reload_reuse_stable_probe"
	f := registerReloadProbe(t, kindName, "")
	id := seedGuardrail(t, store, model.Guardrail{
		Name: "reuse-stable", Kind: kindName, Enabled: true, Config: `{"v":1}`,
	})
	bindGuardrail(t, store, id, model.GuardrailScopeSite, 0)

	e := newLoadedEngine(t, store)
	if got := f.built(); got != 1 {
		t.Fatalf("首次加载构造次数 = %d, want 1", got)
	}
	first := probeImpl(t, e, id)
	if got := first.validateN.Load(); got != 1 {
		t.Fatalf("首次加载校验次数 = %d, want 1", got)
	}

	if err := e.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := probeImpl(t, e, id); got != first {
		t.Error("配置未变化的 Reload 应复用同一 Kind 实例")
	}
	if got := first.validateN.Load(); got != 1 {
		t.Errorf("缓存命中时不应重复 Validate，校验次数 = %d, want 1", got)
	}
	if got := f.built(); got != 1 {
		t.Errorf("缓存命中时不应调用构造器，构造次数 = %d, want 1", got)
	}

	// 绑定关系变化不参与缓存键：替换成模型级绑定后仍复用同一实例。
	ensureBindingTargets(t, store)
	bindGuardrail(t, store, id, model.GuardrailScopeModel, testModelID)
	if err := e.Reload(ctx); err != nil {
		t.Fatalf("Reload(绑定变化): %v", err)
	}
	if got := probeImpl(t, e, id); got != first {
		t.Error("绑定变化后仍应复用同一 Kind 实例")
	}
	if got := f.built(); got != 1 {
		t.Errorf("绑定变化不应调用构造器，构造次数 = %d, want 1", got)
	}
}

// TestReloadRebuildsKindInstanceOnConfigChange 钉住：配置变更后使用新实例并重新
// 校验（含校验失败进入 RuntimeState.Invalid）；非法配置的校验结论同样随实例缓存。
func TestReloadRebuildsKindInstanceOnConfigChange(t *testing.T) {
	ctx := context.Background()
	store := newEngineTestStore(t)
	const kindName = "reload_reuse_config_probe"
	const badCfg = `{"v":"bad"}`
	f := registerReloadProbe(t, kindName, badCfg)
	id := seedGuardrail(t, store, model.Guardrail{
		Name: "reuse-config", Kind: kindName, Enabled: true, Config: `{"v":1}`,
	})
	bindGuardrail(t, store, id, model.GuardrailScopeSite, 0)

	e := newLoadedEngine(t, store)
	first := probeImpl(t, e, id)

	if _, err := store.UpdateGuardrail(ctx, id, map[string]any{"config": `{"v":2}`}); err != nil {
		t.Fatalf("update config: %v", err)
	}
	if err := e.Reload(ctx); err != nil {
		t.Fatalf("Reload(配置变化): %v", err)
	}
	second := probeImpl(t, e, id)
	if second == first {
		t.Error("配置变化后应重建 Kind 实例")
	}
	if got := f.built(); got != 2 {
		t.Errorf("配置变化后构造次数 = %d, want 2", got)
	}
	if got := second.validateN.Load(); got != 1 {
		t.Errorf("新实例应校验一次，校验次数 = %d, want 1", got)
	}
	if state := e.RuntimeState(id); state.Invalid {
		t.Errorf("合法配置不应标记 Invalid，实得 %+v", state)
	}

	if _, err := store.UpdateGuardrail(ctx, id, map[string]any{"config": badCfg}); err != nil {
		t.Fatalf("update config(bad): %v", err)
	}
	if err := e.Reload(ctx); err != nil {
		t.Fatalf("Reload(非法配置): %v", err)
	}
	third := probeImpl(t, e, id)
	if third == second {
		t.Error("换成非法配置后应重建 Kind 实例")
	}
	if got := f.built(); got != 3 {
		t.Errorf("非法配置构造次数 = %d, want 3", got)
	}
	if state := e.RuntimeState(id); !state.Invalid || !strings.Contains(state.LastError, "bad config") {
		t.Errorf("非法配置应标记 Invalid 并记录校验错误，实得 %+v", state)
	}

	// 非法配置的结论也随实例缓存：再次 Reload 不重建、不重复校验。
	if err := e.Reload(ctx); err != nil {
		t.Fatalf("Reload(非法配置重复): %v", err)
	}
	if got := probeImpl(t, e, id); got != third {
		t.Error("非法配置未变化时应复用同一实例")
	}
	if got := third.validateN.Load(); got != 1 {
		t.Errorf("非法配置缓存命中时不应重复 Validate，校验次数 = %d, want 1", got)
	}
	if got := f.built(); got != 3 {
		t.Errorf("重复 Reload 不应调用构造器，构造次数 = %d, want 3", got)
	}
}

// TestReloadInvalidatesKindCacheWhenDepsChange 钉住：Deps 变化（SetTokenVault）
// 使缓存整批失效，下一次加载重建实例并拿到新的依赖。
func TestReloadInvalidatesKindCacheWhenDepsChange(t *testing.T) {
	ctx := context.Background()
	store := newEngineTestStore(t)
	const kindName = "reload_reuse_deps_probe"
	f := registerReloadProbe(t, kindName, "")
	id := seedGuardrail(t, store, model.Guardrail{
		Name: "reuse-deps", Kind: kindName, Enabled: true, Config: `{"v":1}`,
	})
	bindGuardrail(t, store, id, model.GuardrailScopeSite, 0)

	e := newLoadedEngine(t, store)
	first := probeImpl(t, e, id)
	if err := e.Reload(ctx); err != nil {
		t.Fatalf("Reload(无变化): %v", err)
	}
	if got := probeImpl(t, e, id); got != first {
		t.Fatal("Deps 未变化时应复用实例")
	}

	vault := &reloadFakeVault{}
	e.SetTokenVault(vault)
	if err := e.Reload(ctx); err != nil {
		t.Fatalf("Reload(Deps 变化): %v", err)
	}
	second := probeImpl(t, e, id)
	if second == first {
		t.Error("SetTokenVault 后应淘汰旧实例并重建")
	}
	if got := f.built(); got != 2 {
		t.Errorf("Deps 变化后构造次数 = %d, want 2", got)
	}
	if deps := f.lastDeps(); deps == nil || deps.TokenVault != vault {
		t.Errorf("新实例收到的 TokenVault = %v, want 注入的 vault", deps)
	}
}

// TestReloadDropsKindCacheForRemovedGuardrail 钉住：被删除护栏的缓存项随快照替换
// 一起淘汰（缓存规模不随 Reload 次数无界增长），重新创建同配置护栏时会构造新实例。
func TestReloadDropsKindCacheForRemovedGuardrail(t *testing.T) {
	ctx := context.Background()
	store := newEngineTestStore(t)
	const kindName = "reload_reuse_remove_probe"
	f := registerReloadProbe(t, kindName, "")
	keepID := seedGuardrail(t, store, model.Guardrail{
		Name: "reuse-keep", Kind: kindName, Enabled: true, Config: `{"v":1}`,
	})
	dropID := seedGuardrail(t, store, model.Guardrail{
		Name: "reuse-drop", Kind: kindName, Enabled: true, Config: `{"v":2}`,
	})
	bindGuardrail(t, store, keepID, model.GuardrailScopeSite, 0)
	bindGuardrail(t, store, dropID, model.GuardrailScopeSite, 0)

	e := newLoadedEngine(t, store)
	if got := f.built(); got != 2 {
		t.Fatalf("首次加载构造次数 = %d, want 2", got)
	}
	keep := probeImpl(t, e, keepID)
	drop := probeImpl(t, e, dropID)

	if err := store.DeleteGuardrail(ctx, dropID); err != nil {
		t.Fatalf("DeleteGuardrail: %v", err)
	}
	if err := e.Reload(ctx); err != nil {
		t.Fatalf("Reload(删除后): %v", err)
	}
	if got := probeImpl(t, e, keepID); got != keep {
		t.Error("未删除护栏应继续复用原实例")
	}
	if _, ok := e.current().byID[dropID]; ok {
		t.Error("已删除护栏不应仍出现在快照中")
	}
	if got := len(e.implCache); got != 1 {
		t.Errorf("删除后缓存项数 = %d, want 1（仅保留存续护栏）", got)
	}
	if err := e.Reload(ctx); err != nil {
		t.Fatalf("Reload(再次): %v", err)
	}
	if got := f.built(); got != 2 {
		t.Errorf("删除后的 Reload 不应新建实例，构造次数 = %d, want 2", got)
	}

	rebornID := seedGuardrail(t, store, model.Guardrail{
		Name: "reuse-drop-reborn", Kind: kindName, Enabled: true, Config: `{"v":2}`,
	})
	bindGuardrail(t, store, rebornID, model.GuardrailScopeSite, 0)
	if err := e.Reload(ctx); err != nil {
		t.Fatalf("Reload(重建后): %v", err)
	}
	if got := probeImpl(t, e, rebornID); got == drop {
		t.Error("已删除护栏的旧实例不应被重新创建的护栏复用")
	}
	if got := f.built(); got != 3 {
		t.Errorf("重新创建护栏后构造次数 = %d, want 3", got)
	}
}
