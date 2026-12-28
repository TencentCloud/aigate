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

package proxy

// 白盒单测：站点 / 分组 / 用户三层限流上限、并发租约生命周期与配额软告警事件载荷。

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
	"aigate/internal/quota"
	"aigate/internal/ratelimit"
)

func newHierarchyStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "hierarchy-quota.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func mustCreateHierarchyUser(t *testing.T, store *model.Store, user *model.User) *model.User {
	t.Helper()
	_, hash, _, err := model.GenerateToken(model.TokenPrefixAccess)
	if err != nil {
		t.Fatalf("generate user token: %v", err)
	}
	user.APITokenHash = hash
	if err := store.CreateUser(context.Background(), user); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return user
}

func TestHierarchyScopesAndMessages(t *testing.T) {
	key := &model.APIKey{ID: 3, GroupID: 40, UserID: 20, MaxParallelRequests: 2}
	hierarchy := rateLimitHierarchy{
		orgRPM: 100, orgTPM: 1000, orgParallel: 8,
		groupRPM: 50, groupTPM: 500, groupParallel: 4,
		userRPM: 30, userTPM: 300, userParallel: 1,
		userOK: true,
	}
	wantScopes := []ratelimit.Scope{
		{Kind: ratelimit.RPM, Key: "org:rpm", Limit: 100, Class: rateLimitClassOrg},
		{Kind: ratelimit.TPM, Key: "org:tpm", Limit: 1000, Class: rateLimitClassOrg},
		{Kind: ratelimit.RPM, Key: "user:20:rpm", Limit: 30, Class: rateLimitClassUser},
		{Kind: ratelimit.TPM, Key: "user:20:tpm", Limit: 300, Class: rateLimitClassUser},
	}
	if got := hierarchyScopes(key, hierarchy); !reflect.DeepEqual(got, wantScopes) {
		t.Fatalf("hierarchyScopes = %+v, want %+v", got, wantScopes)
	}

	wantParallel := []ratelimit.ParallelScope{
		{Key: "org:parallel", Limit: 8, Class: rateLimitClassOrg},
		{Key: "user:20:parallel", Limit: 1, Class: rateLimitClassUser},
		{Key: "key:3:parallel", Limit: 2, Class: rateLimitClassKey},
	}
	if got := hierarchyParallelScopes(key, hierarchy); !reflect.DeepEqual(got, wantParallel) {
		t.Fatalf("hierarchyParallelScopes = %+v, want %+v", got, wantParallel)
	}

	// 未配置层级不生成 scope。
	if got := hierarchyScopes(&model.APIKey{ID: 9, GroupID: 4, UserID: 5}, rateLimitHierarchy{}); len(got) != 0 {
		t.Errorf("empty hierarchy scopes = %+v, want none", got)
	}
	partial := hierarchyScopes(&model.APIKey{ID: 9, GroupID: 4, UserID: 5},
		rateLimitHierarchy{userTPM: 15, userOK: true})
	wantPartial := []ratelimit.Scope{
		{Kind: ratelimit.TPM, Key: "user:5:tpm", Limit: 15, Class: rateLimitClassUser},
	}
	if !reflect.DeepEqual(partial, wantPartial) {
		t.Fatalf("partial hierarchy scopes = %+v, want %+v", partial, wantPartial)
	}
	if got := hierarchyParallelScopes(&model.APIKey{ID: 9}, rateLimitHierarchy{}); len(got) != 0 {
		t.Errorf("empty hierarchy parallel scopes = %+v, want none", got)
	}
	if got := hierarchyParallelScopes(&model.APIKey{ID: 9, GroupID: 4, UserID: 5},
		rateLimitHierarchy{orgParallel: 3}); len(got) != 1 || got[0].Key != "org:parallel" || got[0].Limit != 3 || got[0].Class != rateLimitClassOrg {
		t.Errorf("org-only parallel scopes = %+v", got)
	}

	// 无有效用户层时，组链有效值并入 Key 桶（与 Key 自身限额取非零最小值）。
	fallbackKey := &model.APIKey{ID: 9, GroupID: 4}
	fallback := rateLimitHierarchy{groupRPM: 50, groupTPM: 500, groupParallel: 4}
	if got := hierarchyScopes(fallbackKey, fallback); len(got) != 0 {
		t.Errorf("fallback scopes = %+v, want no group scope", got)
	}
	wantFallbackParallel := []ratelimit.ParallelScope{
		{Key: "key:9:parallel", Limit: 4, Class: rateLimitClassKey},
	}
	if got := hierarchyParallelScopes(fallbackKey, fallback); !reflect.DeepEqual(got, wantFallbackParallel) {
		t.Fatalf("fallback parallel scopes = %+v, want %+v", got, wantFallbackParallel)
	}
	if rpm, tpm, parallel := fallback.keyLimits(fallbackKey); rpm != 50 || tpm != 500 || parallel != 4 {
		t.Errorf("fallback keyLimits = (%d, %d, %d), want (50, 500, 4)", rpm, tpm, parallel)
	}

	// Key 自身更低的限额仍然收窄组链兜底值。
	narrowKey := &model.APIKey{ID: 10, GroupID: 4, RPMLimit: 20, TPMLimit: 200, MaxParallelRequests: 2}
	if rpm, tpm, parallel := fallback.keyLimits(narrowKey); rpm != 20 || tpm != 200 || parallel != 2 {
		t.Errorf("narrow keyLimits = (%d, %d, %d), want (20, 200, 2)", rpm, tpm, parallel)
	}
	wantNarrowParallel := []ratelimit.ParallelScope{
		{Key: "key:10:parallel", Limit: 2, Class: rateLimitClassKey},
	}
	if got := hierarchyParallelScopes(narrowKey, fallback); !reflect.DeepEqual(got, wantNarrowParallel) {
		t.Fatalf("narrow parallel scopes = %+v, want %+v", got, wantNarrowParallel)
	}

	cases := []struct {
		class string
		kind  ratelimit.Kind
		want  string
	}{
		{rateLimitClassOrg, ratelimit.RPM, "Org rate limit exceeded (rpm)"},
		{rateLimitClassOrg, ratelimit.TPM, "Org rate limit exceeded (tpm)"},
		{rateLimitClassUser, ratelimit.RPM, "User rate limit exceeded (rpm)"},
		{rateLimitClassUser, ratelimit.TPM, "User rate limit exceeded (tpm)"},
		{rateLimitClassKey, ratelimit.RPM, "Key rate limit exceeded (rpm)"},
		{rateLimitClassKeyModel, ratelimit.TPM, "Key model rate limit exceeded (tpm)"},
		{rateLimitClassUpstream, ratelimit.RPM, msgUpstreamRateLimit},
	}
	for _, tc := range cases {
		if got := rateLimitMessage(tc.class, tc.kind); got != tc.want {
			t.Errorf("rateLimitMessage(%q, %q) = %q, want %q", tc.class, tc.kind, got, tc.want)
		}
	}
	if msgMaxParallelRequests != "Max parallel requests exceeded" {
		t.Errorf("msgMaxParallelRequests = %q", msgMaxParallelRequests)
	}
}

func TestLoadRateLimitHierarchyGroupInheritance(t *testing.T) {
	ctx := context.Background()
	store := newHierarchyStore(t)
	root := &model.Group{Name: "root", RPMLimit: 100, TPMLimit: 1000, MaxParallelRequests: 10}
	if err := store.CreateGroup(ctx, root); err != nil {
		t.Fatalf("create root group: %v", err)
	}
	child := &model.Group{Name: "child", ParentGroupID: root.ID, RPMLimit: 200, TPMLimit: 500, MaxParallelRequests: 20}
	if err := store.CreateGroup(ctx, child); err != nil {
		t.Fatalf("create child group: %v", err)
	}
	lowChild := &model.Group{Name: "low-child", ParentGroupID: root.ID, RPMLimit: 50}
	if err := store.CreateGroup(ctx, lowChild); err != nil {
		t.Fatalf("create low child group: %v", err)
	}
	user := mustCreateHierarchyUser(t, store, &model.User{Username: "u"})
	lowUser := mustCreateHierarchyUser(t, store, &model.User{Username: "low", RPMLimit: 30})
	h := &Handler{store: store}

	// 父 100、子 200 → 有效 100；用户自身未配置则继承组链有效值。
	key := &model.APIKey{ID: 3, GroupID: child.ID, UserID: user.ID}
	got := h.loadRateLimitHierarchy(ctx, key)
	if !got.userOK {
		t.Fatal("userOK = false, want true for existing user")
	}
	if got.userRPM != 100 || got.userTPM != 500 || got.userParallel != 10 {
		t.Fatalf("user limits = (%d, %d, %d), want (100, 500, 10)", got.userRPM, got.userTPM, got.userParallel)
	}

	// 子分组 50 更严 → 有效 50；其他维度仍从父继承。
	key.GroupID = lowChild.ID
	got = h.loadRateLimitHierarchy(ctx, key)
	if got.userRPM != 50 || got.userTPM != 1000 || got.userParallel != 10 {
		t.Fatalf("low-child user limits = (%d, %d, %d), want (50, 1000, 10)", got.userRPM, got.userTPM, got.userParallel)
	}

	// 用户自身更低的限额不被组链放宽。
	key.GroupID = child.ID
	key.UserID = lowUser.ID
	got = h.loadRateLimitHierarchy(ctx, key)
	if got.userRPM != 30 || got.userTPM != 500 || got.userParallel != 10 {
		t.Fatalf("narrow user limits = (%d, %d, %d), want (30, 500, 10)", got.userRPM, got.userTPM, got.userParallel)
	}

	// UserID 为 0：不生成 user 桶，组链有效值兜底并入 Key 桶。
	noUserKey := &model.APIKey{ID: 4, GroupID: child.ID}
	got = h.loadRateLimitHierarchy(ctx, noUserKey)
	if got.userOK {
		t.Fatal("userOK = true, want false when key has no user")
	}
	if scopes := hierarchyScopes(noUserKey, got); len(scopes) != 0 {
		t.Fatalf("scopes = %+v, want none without org/user caps", scopes)
	}
	if rpm, tpm, parallel := got.keyLimits(noUserKey); rpm != 100 || tpm != 500 || parallel != 10 {
		t.Fatalf("fallback keyLimits = (%d, %d, %d), want (100, 500, 10)", rpm, tpm, parallel)
	}
	wantParallel := []ratelimit.ParallelScope{{Key: "key:4:parallel", Limit: 10, Class: rateLimitClassKey}}
	if scopes := hierarchyParallelScopes(noUserKey, got); !reflect.DeepEqual(scopes, wantParallel) {
		t.Fatalf("fallback parallel scopes = %+v, want %+v", scopes, wantParallel)
	}

	// 用户记录缺失同样按 userOK=false 处理。
	missingKey := &model.APIKey{ID: 5, GroupID: child.ID, UserID: 999999}
	got = h.loadRateLimitHierarchy(ctx, missingKey)
	if got.userOK {
		t.Fatal("userOK = true, want false for missing user row")
	}
	if rpm, _, _ := got.keyLimits(missingKey); rpm != 100 {
		t.Fatalf("missing-user fallback rpm = %d, want group fallback 100", rpm)
	}
}

func TestAdmitKeyRateLimit_HierarchyLayers(t *testing.T) {
	resolved := &model.Resolved{ProviderModelID: 9, ServiceModelID: 7}
	body := map[string]any{}
	newRequest := func() *http.Request {
		return httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	}

	for _, tc := range []struct {
		name     string
		settings map[string]any
		groupRPM int
		userRPM  int
		wantMsg  string
	}{
		{
			name:     "org rpm",
			settings: map[string]any{"global_rpm_limit": 1},
			wantMsg:  "Org rate limit exceeded (rpm)",
		},
		{
			name:     "group rpm inherited by user",
			groupRPM: 1,
			wantMsg:  "User rate limit exceeded (rpm)",
		},
		{
			name:     "group rpm capped by lower user",
			groupRPM: 100,
			userRPM:  1,
			wantMsg:  "User rate limit exceeded (rpm)",
		},
		{
			name:    "user rpm",
			userRPM: 1,
			wantMsg: "User rate limit exceeded (rpm)",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newHierarchyStore(t)
			if len(tc.settings) > 0 {
				if _, err := store.GetSettings(context.Background()); err != nil {
					t.Fatalf("get settings: %v", err)
				}
				if _, err := store.UpdateSettings(context.Background(), tc.settings); err != nil {
					t.Fatalf("update settings: %v", err)
				}
			}
			group := &model.Group{Name: "g", RPMLimit: tc.groupRPM}
			if err := store.CreateGroup(context.Background(), group); err != nil {
				t.Fatalf("create group: %v", err)
			}
			user := mustCreateHierarchyUser(t, store, &model.User{Username: "u", RPMLimit: tc.userRPM})
			key := &model.APIKey{ID: 3, GroupID: group.ID, UserID: user.ID}
			h := &Handler{store: store, rateLimiter: ratelimit.NewMemory()}

			st, ok := h.admitKeyRateLimit(httptest.NewRecorder(), newRequest(), key, resolved, body, KindChat)
			if !ok || st == nil {
				t.Fatalf("first admit = (%+v, %v), want allowed", st, ok)
			}

			w := httptest.NewRecorder()
			st2, ok := h.admitKeyRateLimit(w, newRequest(), key, resolved, body, KindChat)
			if ok || st2 != nil {
				t.Fatalf("second admit = (%+v, %v), want (nil, false)", st2, ok)
			}
			if w.Code != http.StatusTooManyRequests {
				t.Errorf("status = %d, want 429", w.Code)
			}
			if w.Header().Get("Retry-After") == "" {
				t.Error("Retry-After header missing")
			}
			if !strings.Contains(w.Body.String(), tc.wantMsg) {
				t.Errorf("body = %s, want message %q", w.Body.String(), tc.wantMsg)
			}
		})
	}

	t.Run("user parallel release lifecycle", func(t *testing.T) {
		store := newHierarchyStore(t)
		user := mustCreateHierarchyUser(t, store, &model.User{Username: "u", MaxParallelRequests: 1})
		key := &model.APIKey{ID: 3, UserID: user.ID}
		h := &Handler{store: store, rateLimiter: ratelimit.NewMemory()}

		st1, ok := h.admitKeyRateLimit(httptest.NewRecorder(), newRequest(), key, resolved, body, KindChat)
		if !ok || st1 == nil {
			t.Fatalf("first admit = (%+v, %v), want allowed", st1, ok)
		}

		w := httptest.NewRecorder()
		st2, ok := h.admitKeyRateLimit(w, newRequest(), key, resolved, body, KindChat)
		if ok || st2 != nil {
			t.Fatalf("second admit = (%+v, %v), want (nil, false)", st2, ok)
		}
		if w.Code != http.StatusTooManyRequests {
			t.Errorf("status = %d, want 429", w.Code)
		}
		if w.Header().Get("Retry-After") == "" {
			t.Error("Retry-After header missing")
		}
		if !strings.Contains(w.Body.String(), "Max parallel requests exceeded") {
			t.Errorf("body = %s, want parallel limit message", w.Body.String())
		}

		// refundUnsettled 释放并发租约；重复释放无副作用。
		st1.refundUnsettled()
		st1.refundUnsettled()
		st3, ok := h.admitKeyRateLimit(httptest.NewRecorder(), newRequest(), key, resolved, body, KindChat)
		if !ok || st3 == nil {
			t.Fatalf("third admit after refund = (%+v, %v), want allowed", st3, ok)
		}

		// transfer 后普通兜底不得提前释放，必须 refundUnsettledForce。
		st3.transfer()
		st3.refundUnsettled()
		w2 := httptest.NewRecorder()
		st4, ok := h.admitKeyRateLimit(w2, newRequest(), key, resolved, body, KindChat)
		if ok || st4 != nil {
			t.Fatalf("admit after transferred refund = (%+v, %v), want (nil, false)", st4, ok)
		}
		st3.refundUnsettledForce()
		st5, ok := h.admitKeyRateLimit(httptest.NewRecorder(), newRequest(), key, resolved, body, KindChat)
		if !ok || st5 == nil {
			t.Fatalf("admit after forced refund = (%+v, %v), want allowed", st5, ok)
		}
		st5.refundUnsettled()
	})

	t.Run("panic refund releases parallel lease", func(t *testing.T) {
		store := newHierarchyStore(t)
		user := mustCreateHierarchyUser(t, store, &model.User{Username: "u", MaxParallelRequests: 1})
		key := &model.APIKey{ID: 3, UserID: user.ID}
		h := &Handler{store: store, rateLimiter: ratelimit.NewMemory()}

		admitted := false
		func() {
			defer func() { _ = recover() }()
			st, ok := h.admitKeyRateLimit(httptest.NewRecorder(), newRequest(), key, resolved, body, KindChat)
			admitted = ok && st != nil
			if !admitted {
				return
			}
			defer st.refundUnsettled()
			panic("handler panic")
		}()
		if !admitted {
			t.Fatal("admit before panic failed")
		}
		st2, ok := h.admitKeyRateLimit(httptest.NewRecorder(), newRequest(), key, resolved, body, KindChat)
		if !ok || st2 == nil {
			t.Fatalf("admit after panic = (%+v, %v), want allowed", st2, ok)
		}
		st2.refundUnsettled()
	})
}

func TestAdmitKeyRateLimit_GroupFallbackAndInheritance(t *testing.T) {
	resolved := &model.Resolved{ProviderModelID: 9, ServiceModelID: 7}
	body := map[string]any{}
	newRequest := func() *http.Request {
		return httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	}

	t.Run("rpm group fallback narrows key bucket", func(t *testing.T) {
		store := newHierarchyStore(t)
		group := &model.Group{Name: "g", RPMLimit: 1}
		if err := store.CreateGroup(context.Background(), group); err != nil {
			t.Fatalf("create group: %v", err)
		}
		key := &model.APIKey{ID: 3, GroupID: group.ID}
		h := &Handler{store: store, rateLimiter: ratelimit.NewMemory()}

		st, ok := h.admitKeyRateLimit(httptest.NewRecorder(), newRequest(), key, resolved, body, KindChat)
		if !ok || st == nil {
			t.Fatalf("first admit = (%+v, %v), want allowed", st, ok)
		}
		w := httptest.NewRecorder()
		st2, ok := h.admitKeyRateLimit(w, newRequest(), key, resolved, body, KindChat)
		if ok || st2 != nil {
			t.Fatalf("second admit = (%+v, %v), want (nil, false)", st2, ok)
		}
		if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), "Key rate limit exceeded (rpm)") {
			t.Fatalf("second admit status/body = %d/%s, want 429 with Key rpm message", w.Code, w.Body.String())
		}
		st.refundUnsettled()
	})

	t.Run("parallel group inherited by user bucket", func(t *testing.T) {
		store := newHierarchyStore(t)
		group := &model.Group{Name: "g", MaxParallelRequests: 1}
		if err := store.CreateGroup(context.Background(), group); err != nil {
			t.Fatalf("create group: %v", err)
		}
		user := mustCreateHierarchyUser(t, store, &model.User{Username: "u"})
		key := &model.APIKey{ID: 3, GroupID: group.ID, UserID: user.ID}
		h := &Handler{store: store, rateLimiter: ratelimit.NewMemory()}

		st, ok := h.admitKeyRateLimit(httptest.NewRecorder(), newRequest(), key, resolved, body, KindChat)
		if !ok || st == nil || st.parallel == nil {
			t.Fatalf("first admit = (%+v, %v), want allowed with parallel lease", st, ok)
		}
		want := []ratelimit.ParallelScope{{
			Key:   "user:" + strconv.FormatUint(uint64(user.ID), 10) + ":parallel",
			Limit: 1, Class: rateLimitClassUser,
		}}
		if !reflect.DeepEqual(st.parallel.scopes, want) {
			t.Fatalf("parallel scopes = %+v, want %+v", st.parallel.scopes, want)
		}
		w := httptest.NewRecorder()
		st2, ok := h.admitKeyRateLimit(w, newRequest(), key, resolved, body, KindChat)
		if ok || st2 != nil {
			t.Fatalf("second admit = (%+v, %v), want (nil, false)", st2, ok)
		}
		if w.Code != http.StatusTooManyRequests || !strings.Contains(w.Body.String(), msgMaxParallelRequests) {
			t.Fatalf("second admit status/body = %d/%s, want 429 with parallel message", w.Code, w.Body.String())
		}
		st.refundUnsettled()
	})

	t.Run("parallel group fallback narrows key bucket", func(t *testing.T) {
		store := newHierarchyStore(t)
		group := &model.Group{Name: "g", MaxParallelRequests: 4}
		if err := store.CreateGroup(context.Background(), group); err != nil {
			t.Fatalf("create group: %v", err)
		}
		key := &model.APIKey{ID: 3, GroupID: group.ID, MaxParallelRequests: 2}
		h := &Handler{store: store, rateLimiter: ratelimit.NewMemory()}

		st, ok := h.admitKeyRateLimit(httptest.NewRecorder(), newRequest(), key, resolved, body, KindChat)
		if !ok || st == nil || st.parallel == nil {
			t.Fatalf("first admit = (%+v, %v), want allowed with parallel lease", st, ok)
		}
		want := []ratelimit.ParallelScope{{
			Key:   "key:" + strconv.FormatUint(uint64(key.ID), 10) + ":parallel",
			Limit: 2, Class: rateLimitClassKey,
		}}
		if !reflect.DeepEqual(st.parallel.scopes, want) {
			t.Fatalf("parallel scopes = %+v, want %+v", st.parallel.scopes, want)
		}
		st.refundUnsettled()
	})
}

type reserveFailLimiter struct{ ratelimit.Limiter }

func (l *reserveFailLimiter) Reserve(context.Context, []ratelimit.Scope, int, time.Time) (ratelimit.Decision, error) {
	return ratelimit.Decision{}, errors.New("reserve failed")
}

type acquireFailLimiter struct{ ratelimit.Limiter }

func (l *acquireFailLimiter) AcquireParallel(context.Context, []ratelimit.ParallelScope, string, time.Time) (ratelimit.ParallelDecision, error) {
	return ratelimit.ParallelDecision{}, errors.New("acquire failed")
}

func TestAdmitKeyRateLimit_ParallelFailOpen(t *testing.T) {
	resolved := &model.Resolved{ProviderModelID: 9, ServiceModelID: 7}
	body := map[string]any{}
	newRequest := func() *http.Request {
		return httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	}

	t.Run("reserve error releases acquired parallel lease", func(t *testing.T) {
		store := newHierarchyStore(t)
		user := mustCreateHierarchyUser(t, store, &model.User{Username: "u", RPMLimit: 1, MaxParallelRequests: 1})
		key := &model.APIKey{ID: 3, UserID: user.ID}
		mem := ratelimit.NewMemory()
		h := &Handler{store: store, rateLimiter: &reserveFailLimiter{Limiter: mem}}

		st, ok := h.admitKeyRateLimit(httptest.NewRecorder(), newRequest(), key, resolved, body, KindChat)
		if !ok || st == nil {
			t.Fatalf("admit with reserve error = (%+v, %v), want fail-open allowed", st, ok)
		}
		// 并发租约已释放：额度为 1 时仍可再次占用。
		scope := ratelimit.ParallelScope{
			Key:   "user:" + strconv.FormatUint(uint64(user.ID), 10) + ":parallel",
			Limit: 1, Class: rateLimitClassUser,
		}
		d, err := mem.AcquireParallel(context.Background(), []ratelimit.ParallelScope{scope}, "probe", time.Now())
		if err != nil || !d.Allowed {
			t.Fatalf("parallel lease not released after reserve error: (%+v, %v)", d, err)
		}
	})

	t.Run("acquire error fails open without lease", func(t *testing.T) {
		store := newHierarchyStore(t)
		user := mustCreateHierarchyUser(t, store, &model.User{Username: "u", RPMLimit: 1, MaxParallelRequests: 1})
		key := &model.APIKey{ID: 3, UserID: user.ID}
		h := &Handler{store: store, rateLimiter: &acquireFailLimiter{Limiter: ratelimit.NewMemory()}}

		st, ok := h.admitKeyRateLimit(httptest.NewRecorder(), newRequest(), key, resolved, body, KindChat)
		if !ok || st == nil {
			t.Fatalf("admit with acquire error = (%+v, %v), want fail-open allowed", st, ok)
		}
	})
}

func TestRoutingTPMReserveIncludesHierarchy(t *testing.T) {
	store := newHierarchyStore(t)
	ctx := context.Background()
	group := &model.Group{Name: "g"}
	if err := store.CreateGroup(ctx, group); err != nil {
		t.Fatalf("create group: %v", err)
	}
	user := mustCreateHierarchyUser(t, store, &model.User{Username: "u"})
	key := &model.APIKey{ID: 3, GroupID: group.ID, UserID: user.ID, TPMLimit: 100000}
	body := map[string]any{
		"messages":   []any{map[string]any{"role": "user", "content": "hello hierarchy tpm reserve"}},
		"max_tokens": float64(200),
	}
	candidates := []model.Candidate{{ProviderModelID: 11, TPMLimit: 10000}}
	h := &Handler{store: store, rateLimiter: ratelimit.NewMemory()}

	base := h.routingTPMReserve(ctx, key, 7, candidates, body, KindChat)
	if want := int64(reserveTokensFor(KindChat, body)); base != want {
		t.Fatalf("unconfigured routingTPMReserve = %d, want %d", base, want)
	}

	if _, err := store.UpdateSettings(ctx, map[string]any{"global_tpm_limit": int(base) - 10}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if got := h.routingTPMReserve(ctx, key, 7, candidates, body, KindChat); got != base-10 {
		t.Fatalf("org-capped routingTPMReserve = %d, want %d", got, base-10)
	}

	if _, err := store.UpdateGroup(ctx, group.ID, map[string]any{"tpm_limit": int(base) - 20}); err != nil {
		t.Fatalf("update group: %v", err)
	}
	if got := h.routingTPMReserve(ctx, key, 7, candidates, body, KindChat); got != base-20 {
		t.Fatalf("group-capped routingTPMReserve = %d, want %d", got, base-20)
	}

	limited := mustCreateHierarchyUser(t, store, &model.User{Username: "u2", TPMLimit: int(base) - 30})
	key.UserID = limited.ID
	if got := h.routingTPMReserve(ctx, key, 7, candidates, body, KindChat); got != base-30 {
		t.Fatalf("user-capped routingTPMReserve = %d, want %d", got, base-30)
	}

	// 准入预留与路由预留保持同一上限。
	r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	st, ok := h.admitKeyRateLimit(httptest.NewRecorder(), r, key,
		&model.Resolved{ProviderModelID: 11, ServiceModelID: 7}, body, KindChat)
	if !ok || st == nil {
		t.Fatalf("admitKeyRateLimit = (%+v, %v), want allowed", st, ok)
	}
	if got := st.reserve(); got != base-30 {
		t.Fatalf("admission reserve = %d, want hierarchy-capped %d", got, base-30)
	}
}

func TestSoftAlertEventData(t *testing.T) {
	end := int64(1700003600)
	alert := quota.SoftAlert{
		Scope: "group", ScopeID: 7, RuleIndex: 2, Mode: "day", Unit: "token",
		Used: 75, SoftLimit: 50, Limit: 100, WindowStart: 1700000000, WindowEnd: &end,
	}
	want := map[string]any{
		"scope":        "group",
		"scope_id":     uint(7),
		"rule_index":   2,
		"mode":         "day",
		"unit":         "token",
		"used":         int64(75),
		"soft_limit":   50,
		"limit":        100,
		"window_start": int64(1700000000),
		"window_end":   int64(1700003600),
	}
	if got := softAlertEventData(alert); !reflect.DeepEqual(got, want) {
		t.Fatalf("softAlertEventData = %#v, want %#v", got, want)
	}

	alert.WindowEnd = nil
	got := softAlertEventData(alert)
	if _, ok := got["window_end"]; ok {
		t.Errorf("window_end should be omitted when nil: %#v", got)
	}
	want["window_end"] = nil
	delete(want, "window_end")
	if !reflect.DeepEqual(got, want) {
		t.Errorf("softAlertEventData(no end) = %#v, want %#v", got, want)
	}
}
