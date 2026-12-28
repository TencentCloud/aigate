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

// 本文件以黑盒方式钉住下游模型全局别名的两项数据面行为：/v1/models 列出别名条目，
// 以及用别名发起 chat 请求时命中规范名对应的同一条解析链。

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"aigate/internal/model"
)

// mustSetServiceModelAliases 经 Store 更新入口写入别名编码值（别名原文保留）。
func mustSetServiceModelAliases(t *testing.T, e *env, id uint, aliases ...string) {
	t.Helper()
	if _, err := e.store.UpdateServiceModel(ctx(), id, map[string]any{
		"aliases": model.EncodeServiceModelAliases(aliases),
	}); err != nil {
		t.Fatalf("set aliases on service model %d: %v", id, err)
	}
}

// indexServiceModelAliasEntries 把 /v1/models 的条目按 id 建索引，同时钉住 id 唯一性。
func indexServiceModelAliasEntries(t *testing.T, entries []map[string]any) map[string]map[string]any {
	t.Helper()
	out := make(map[string]map[string]any, len(entries))
	for _, entry := range entries {
		id, ok := entry["id"].(string)
		if !ok {
			t.Fatalf("id = %v, want string", entry["id"])
		}
		if _, dup := out[id]; dup {
			t.Fatalf("duplicate model id %q: %+v", id, entries)
		}
		out[id] = entry
	}
	return out
}

// TestListModelsIncludesAliases 覆盖别名条目的 id 与字段一致性，以及密钥可见性/启用状态口径。
func TestListModelsIncludesAliases(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	chatUp := mustCreateProviderModel(t, e.store, newProviderModel("alias-chat-up", e.upstream.URL))
	// 混入嵌入协议候选，使推导出的 mode 不是默认的 chat，便于钉住别名沿用同一 mode。
	embedUp := newProviderModel("alias-embed-up", e.upstream.URL)
	embedUp.Protocols = []string{model.ModelTypeEmbeddings}
	embedUp = mustCreateProviderModel(t, e.store, embedUp)
	svc := mustAddCandidateService(t, e.store, "primary", chatUp, embedUp)
	mustSetServiceModelAliases(t, e, svc.ID, "legacy", "x/y")
	// 能力字段取非默认值，逐字段比对时才不是「两边都为零值」的假阳性。
	if _, err := e.store.UpdateServiceModel(ctx(), svc.ID, map[string]any{
		"context_window":    200000,
		"max_output_tokens": 64000,
		"supports_image":    true,
		"effort_levels":     "none,low,high",
	}); err != nil {
		t.Fatalf("set capability fields on primary: %v", err)
	}
	// 停用模型的别名不应出现在任何列表里。
	retired := mustAddCandidateService(t, e.store, "retired", chatUp)
	mustSetServiceModelAliases(t, e, retired.ID, "old-name")
	if _, err := e.store.UpdateServiceModel(ctx(), retired.ID, map[string]any{"enabled": false}); err != nil {
		t.Fatalf("disable service model retired: %v", err)
	}

	key, token := mustCreateKey(t, e.store, e.user.ID, 0)
	mustBindServiceModels(t, e.store, key.ID, svc.ID)
	_, unboundToken := mustCreateKey(t, e.store, e.user.ID, 0)
	wild, wildToken := mustCreateKey(t, e.store, e.user.ID, 0)
	mustBindServiceModels(t, e.store, wild.ID, 0)

	entries := listModelEntries(t, e, token)
	byID := indexServiceModelAliasEntries(t, entries)
	if len(byID) != 3 {
		t.Fatalf("ids = %v, want primary / legacy / x/y: %+v", byID, entries)
	}
	canonical, ok := byID["primary"]
	if !ok {
		t.Fatalf("canonical name primary missing: %+v", entries)
	}
	for _, id := range []string{"legacy", "x/y"} {
		if _, ok := byID[id]; !ok {
			t.Fatalf("alias %q missing from /v1/models: %+v", id, entries)
		}
	}
	if canonical["mode"] != "embedding" {
		t.Fatalf("canonical mode = %v, want embedding (derived from candidates)", canonical["mode"])
	}
	for _, alias := range []string{"legacy", "x/y"} {
		got := byID[alias]
		for field, want := range canonical {
			if field == "id" {
				continue
			}
			if !reflect.DeepEqual(got[field], want) {
				t.Fatalf("alias %q field %s = %v, want canonical %v", alias, field, got[field], want)
			}
		}
		for field := range got {
			if field != "id" {
				if _, ok := canonical[field]; !ok {
					t.Fatalf("alias %q has extra field %s", alias, field)
				}
			}
		}
		for _, field := range []string{"mode", "context_window", "max_output_tokens", "owned_by"} {
			if got[field] != canonical[field] {
				t.Fatalf("alias %q field %s = %v, want canonical %v", alias, field, got[field], canonical[field])
			}
		}
	}

	if got := listModelEntries(t, e, unboundToken); len(got) != 0 {
		t.Fatalf("unbound key must see no alias entries: %+v", got)
	}
	wildIDs := indexServiceModelAliasEntries(t, listModelEntries(t, e, wildToken))
	if len(wildIDs) != 3 {
		t.Fatalf("wildcard ids = %v, want enabled model with its two aliases: %+v", wildIDs, wildIDs)
	}
	for _, id := range []string{"primary", "legacy", "x/y"} {
		if _, ok := wildIDs[id]; !ok {
			t.Fatalf("wildcard key must list %q: %+v", id, wildIDs)
		}
	}
	for _, id := range []string{"retired", "old-name"} {
		if _, ok := wildIDs[id]; ok {
			t.Fatalf("disabled model or its alias %q must not be listed: %+v", id, wildIDs)
		}
	}
}

// TestChatRequestResolvesViaAlias 覆盖别名请求命中同一条路由链：上游与响应体都用规范名。
func TestChatRequestResolvesViaAlias(t *testing.T) {
	e := newEnv(t, respondConstantJSON(http.StatusOK, okChatBody))
	up := mustCreateProviderModel(t, e.store, newProviderModel("up-primary", e.upstream.URL))
	svc := mustAddCandidateService(t, e.store, "primary", up)
	mustSetServiceModelAliases(t, e, svc.ID, "legacy", "x/y")
	key, token := mustCreateKey(t, e.store, e.user.ID, 0)
	mustBindServiceModels(t, e.store, key.ID, svc.ID)
	_, unboundToken := mustCreateKey(t, e.store, e.user.ID, 0)

	for _, alias := range []string{"legacy", "x/y"} {
		resp := e.postChat(t, token, reqWithModel(alias), nil)
		assertStatus(t, resp, http.StatusOK)
		body := readBody(t, resp)
		if !strings.Contains(body, `"model":"primary"`) {
			t.Fatalf("response must echo canonical name primary: %s", body)
		}
		if got := e.rec.Body()["model"]; got != "up-primary" {
			t.Fatalf("upstream model = %v, want up-primary", got)
		}
		if got := resp.Header.Get("X-AIGate-Routed-Model"); got != "up-primary" {
			t.Fatalf("X-AIGate-Routed-Model = %q, want up-primary", got)
		}
	}
	if got := e.rec.Calls(); got != 2 {
		t.Fatalf("upstream calls = %d, want 2 (one per alias)", got)
	}

	resp := e.postChat(t, unboundToken, reqWithModel("legacy"), nil)
	assertErrorResponse(t, resp, http.StatusBadRequest, "model not allowed for this key")
	if got := e.rec.Calls(); got != 2 {
		t.Fatalf("upstream calls = %d, want 2 (unbound key must not reach upstream)", got)
	}
}
