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
	"net/http"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// usageMetricsResp 解析 group-tree 的指标块；cost 因 JSON string 标签按字符串解析。
type usageMetricsResp struct {
	RequestCount           int64  `json:"request_count"`
	SuccessCount           int64  `json:"success_count"`
	FailureCount           int64  `json:"failure_count"`
	PromptTokens           int64  `json:"prompt_tokens"`
	CompletionTokens       int64  `json:"completion_tokens"`
	TotalTokens            int64  `json:"total_tokens"`
	PromptCacheReadTokens  int64  `json:"prompt_cache_read_tokens"`
	PromptCacheWriteTokens int64  `json:"prompt_cache_write_tokens"`
	LatencySumMS           int64  `json:"latency_sum_ms"`
	TimedRequests          int64  `json:"timed_requests"`
	CostPlatformNanos      string `json:"cost_platform_nanos"`
}

type usageGroupNodeResp struct {
	ID            uint             `json:"id"`
	Name          string           `json:"name"`
	ParentGroupID uint             `json:"parent_group_id"`
	Direct        usageMetricsResp `json:"direct"`
	Subtree       usageMetricsResp `json:"subtree"`
}

type usageGroupTreeResp struct {
	PlatformCurrency string               `json:"platform_currency"`
	CoverageStart    *string              `json:"coverage_start"`
	Groups           []usageGroupNodeResp `json:"groups"`
}

// mustSeedGroup 直接经 model 层建分组（含可选父分组），返回其 ID。
func mustSeedGroup(t *testing.T, store *model.Store, name string, parentID uint) uint {
	t.Helper()
	g := &model.Group{Name: name, ParentGroupID: parentID}
	if err := store.CreateGroup(context.Background(), g); err != nil {
		t.Fatalf("create group %q: %v", name, err)
	}
	return g.ID
}

// seedTreeUsage 在指定业务日期写入一笔归属分组（0 表示未分组）的用量。
func seedTreeUsage(t *testing.T, store *model.Store, groupID uint, day string, tokens int, cost int64) {
	t.Helper()
	d, err := model.ParseDateLabel(day)
	if err != nil {
		t.Fatalf("parse date %q: %v", day, err)
	}
	seedDashboardUsage(t, store, &model.LLMUsageLog{
		GroupID:           groupID,
		Endpoint:          "/v1/chat/completions",
		PromptTokens:      tokens,
		TotalTokens:       tokens,
		StatusCode:        http.StatusOK,
		Latency:           10,
		CostPlatformNanos: cost,
		CreatedAt:         d.Add(6 * time.Hour),
	})
}

// groupNodeMap 以分组 ID 索引 group-tree 响应节点。
func groupNodeMap(t *testing.T, groups []usageGroupNodeResp) map[uint]usageGroupNodeResp {
	t.Helper()
	out := make(map[uint]usageGroupNodeResp, len(groups))
	for _, g := range groups {
		if _, dup := out[g.ID]; dup {
			t.Fatalf("duplicate group id %d in response", g.ID)
		}
		out[g.ID] = g
	}
	return out
}

// TestUsageGroupTree_EmptyZeroFill 覆盖无用量时返回全部活跃分组、零值指标与默认币种。
func TestUsageGroupTree_EmptyZeroFill(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	root := mustSeedGroup(t, store, "root", 0)
	child := mustSeedGroup(t, store, "child", root)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/group-tree", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[usageGroupTreeResp](t, body)
	if got.PlatformCurrency != "CNY" {
		t.Errorf("platform_currency want CNY, got %q", got.PlatformCurrency)
	}
	if got.CoverageStart != nil {
		t.Errorf("coverage_start want null, got %q", *got.CoverageStart)
	}
	if len(got.Groups) != 2 {
		t.Fatalf("groups len = %d, want 2, body: %s", len(got.Groups), body)
	}
	if got.Groups[0].ID != root || got.Groups[1].ID != child {
		t.Fatalf("groups not ordered by id asc: %+v", got.Groups)
	}
	nodes := groupNodeMap(t, got.Groups)
	if nodes[child].ParentGroupID != root || nodes[root].ParentGroupID != 0 {
		t.Errorf("parent_group_id mismatch: root=%d child=%d",
			nodes[root].ParentGroupID, nodes[child].ParentGroupID)
	}
	for _, g := range got.Groups {
		if !isZeroUsageMetrics(g.Direct) || !isZeroUsageMetrics(g.Subtree) {
			t.Errorf("group %d metrics want zero value, got direct=%+v subtree=%+v", g.ID, g.Direct, g.Subtree)
		}
	}
}

// isZeroUsageMetrics 判断指标块是否为零值（cost 以字符串 "0" 序列化）。
func isZeroUsageMetrics(m usageMetricsResp) bool {
	return m == usageMetricsResp{CostPlatformNanos: "0"}
}

// TestUsageGroupTree_RollupAndDateFilter 覆盖三层子树汇总、未分组排除、区间过滤与覆盖起始日。
func TestUsageGroupTree_RollupAndDateFilter(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	root := mustSeedGroup(t, store, "root", 0)
	child := mustSeedGroup(t, store, "child", root)
	grand := mustSeedGroup(t, store, "grandchild", child)

	seedTreeUsage(t, store, root, "2026-09-01", 10, 100)
	seedTreeUsage(t, store, child, "2026-09-01", 20, 200)
	seedTreeUsage(t, store, child, "2026-09-02", 5, 50)
	seedTreeUsage(t, store, grand, "2026-09-01", 30, 300)
	seedTreeUsage(t, store, 0, "2026-09-01", 50, 500) // 未分组不进入树

	t.Run("unfiltered three-level rollup", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/group-tree", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageGroupTreeResp](t, body)
		if got.CoverageStart == nil || *got.CoverageStart != "2026-09-01" {
			t.Fatalf("coverage_start = %v, want 2026-09-01", got.CoverageStart)
		}
		nodes := groupNodeMap(t, got.Groups)
		checks := []struct {
			name            string
			id              uint
			direct, subtree int64
		}{
			{"root", root, 10, 65},
			{"child", child, 25, 55},
			{"grandchild", grand, 30, 30},
		}
		for _, c := range checks {
			n := nodes[c.id]
			if n.Direct.TotalTokens != c.direct {
				t.Errorf("%s direct tokens = %d, want %d", c.name, n.Direct.TotalTokens, c.direct)
			}
			if n.Subtree.TotalTokens != c.subtree {
				t.Errorf("%s subtree tokens = %d, want %d", c.name, n.Subtree.TotalTokens, c.subtree)
			}
		}
		if nodes[root].Subtree.CostPlatformNanos != "650" {
			t.Errorf("root subtree cost = %s, want 650", nodes[root].Subtree.CostPlatformNanos)
		}
	})

	t.Run("end date is inclusive", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/admin/usage/group-tree?start=2026-09-01&end=2026-09-01", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageGroupTreeResp](t, body)
		if got.CoverageStart == nil || *got.CoverageStart != "2026-09-01" {
			t.Fatalf("coverage_start = %v, want 2026-09-01", got.CoverageStart)
		}
		nodes := groupNodeMap(t, got.Groups)
		if nodes[child].Direct.TotalTokens != 20 || nodes[root].Subtree.TotalTokens != 60 {
			t.Errorf("end-inclusive filter mismatch: child direct=%d root subtree=%d",
				nodes[child].Direct.TotalTokens, nodes[root].Subtree.TotalTokens)
		}
	})

	t.Run("range excludes earlier date", func(t *testing.T) {
		status, body := doRequest(t, srv, http.MethodGet,
			"/admin/usage/group-tree?start=2026-09-02&end=2026-09-02", adminToken, nil)
		assertStatus(t, status, http.StatusOK, body)
		got := mustDecode[usageGroupTreeResp](t, body)
		if got.CoverageStart == nil || *got.CoverageStart != "2026-09-02" {
			t.Fatalf("coverage_start = %v, want 2026-09-02", got.CoverageStart)
		}
		nodes := groupNodeMap(t, got.Groups)
		if nodes[root].Direct.TotalTokens != 0 || nodes[root].Subtree.TotalTokens != 5 ||
			nodes[child].Direct.TotalTokens != 5 || nodes[grand].Subtree.TotalTokens != 0 {
			t.Errorf("range filter mismatch: root=%+v child=%+v grand=%+v",
				nodes[root], nodes[child], nodes[grand])
		}
	})
}

// TestUsageGroupTree_SoftDeletedDescendant 覆盖响应只列活跃分组，但祖先子树仍含已软删除后代用量。
func TestUsageGroupTree_SoftDeletedDescendant(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	parent := mustSeedGroup(t, store, "parent", 0)
	child := mustSeedGroup(t, store, "child", parent)
	seedTreeUsage(t, store, child, "2026-09-01", 40, 400)
	if err := store.DeleteGroup(context.Background(), child); err != nil {
		t.Fatalf("delete child group: %v", err)
	}

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/group-tree", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[usageGroupTreeResp](t, body)
	if len(got.Groups) != 1 || got.Groups[0].ID != parent {
		t.Fatalf("response should list only active parent, got %+v", got.Groups)
	}
	if got.Groups[0].Direct.TotalTokens != 0 {
		t.Errorf("parent direct tokens = %d, want 0", got.Groups[0].Direct.TotalTokens)
	}
	if got.Groups[0].Subtree.TotalTokens != 40 {
		t.Errorf("parent subtree tokens = %d, want 40 (soft-deleted descendant)", got.Groups[0].Subtree.TotalTokens)
	}
}

// TestUsageGroupTree_NotTruncatedOver50 覆盖分组超过 50 个时完整返回且按 id 升序。
func TestUsageGroupTree_NotTruncatedOver50(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	ids := make([]uint, 0, 60)
	for i := 0; i < 60; i++ {
		parent := uint(0)
		if i > 0 {
			parent = ids[0]
		}
		ids = append(ids, mustSeedGroup(t, store, "g-"+itoa(uint(i)), parent))
	}
	seedTreeUsage(t, store, ids[59], "2026-09-01", 7, 70)

	status, body := doRequest(t, srv, http.MethodGet, "/admin/usage/group-tree", adminToken, nil)
	assertStatus(t, status, http.StatusOK, body)
	got := mustDecode[usageGroupTreeResp](t, body)
	if len(got.Groups) != 60 {
		t.Fatalf("groups len = %d, want 60 (no truncation)", len(got.Groups))
	}
	for i := 1; i < len(got.Groups); i++ {
		if got.Groups[i-1].ID >= got.Groups[i].ID {
			t.Fatalf("groups not ordered ascending at %d: %d >= %d", i, got.Groups[i-1].ID, got.Groups[i].ID)
		}
	}
	nodes := groupNodeMap(t, got.Groups)
	if nodes[ids[0]].Subtree.TotalTokens != 7 {
		t.Errorf("root subtree tokens = %d, want 7", nodes[ids[0]].Subtree.TotalTokens)
	}
}

// TestUsageGroupTree_InvalidDates 覆盖非法日期与 start>end 返回 400。
func TestUsageGroupTree_InvalidDates(t *testing.T) {
	srv, _, adminToken := newAdminServer(t)
	for _, query := range []string{
		"start=not-a-date",
		"end=2026-02-30",
		"start=2026-09-02&end=2026-09-01",
	} {
		t.Run(query, func(t *testing.T) {
			status, body := doRequest(t, srv, http.MethodGet,
				"/admin/usage/group-tree?"+query, adminToken, nil)
			assertStatus(t, status, http.StatusBadRequest, body)
			if msg := decodeError(t, body).Error.Message; !strings.Contains(msg, "invalid") {
				t.Errorf("error = %q, want containing invalid", msg)
			}
		})
	}
}

// TestUsageGroupTree_DirectMatchesDashboard 覆盖 group-tree 的 direct 与看板 group_by=group 同口径对齐。
func TestUsageGroupTree_DirectMatchesDashboard(t *testing.T) {
	srv, store, adminToken := newAdminServer(t)
	g1 := mustSeedGroup(t, store, "one", 0)
	g2 := mustSeedGroup(t, store, "two", 0)
	seedTreeUsage(t, store, g1, "2026-09-01", 11, 110)
	seedTreeUsage(t, store, g2, "2026-09-02", 22, 220)
	seedTreeUsage(t, store, 0, "2026-09-02", 33, 330)

	status, treeBody := doRequest(t, srv, http.MethodGet,
		"/admin/usage/group-tree?start=2026-09-01&end=2026-09-02", adminToken, nil)
	assertStatus(t, status, http.StatusOK, treeBody)
	tree := mustDecode[usageGroupTreeResp](t, treeBody)

	status, dashBody := doRequest(t, srv, http.MethodGet,
		"/admin/usage/dashboard?group_by=group&start=2026-09-01&end=2026-09-02", adminToken, nil)
	assertStatus(t, status, http.StatusOK, dashBody)
	dash := mustDecode[dashboardEnvelope](t, dashBody)
	rowsByGroup := make(map[uint]map[string]any, len(dash.Rows))
	for _, row := range dash.Rows {
		id := uint(row["group_id"].(float64))
		rowsByGroup[id] = row
	}

	for _, g := range tree.Groups {
		if g.ID == 0 {
			t.Fatalf("ungrouped bucket must not enter tree: %+v", g)
		}
		row, ok := rowsByGroup[g.ID]
		if !ok {
			if !isZeroUsageMetrics(g.Direct) {
				t.Errorf("group %d has direct metrics but no dashboard row", g.ID)
			}
			continue
		}
		for _, c := range []struct {
			name string
			got  int64
		}{
			{"request_count", g.Direct.RequestCount},
			{"success_count", g.Direct.SuccessCount},
			{"failure_count", g.Direct.FailureCount},
			{"prompt_tokens", g.Direct.PromptTokens},
			{"total_tokens", g.Direct.TotalTokens},
			{"latency_sum_ms", g.Direct.LatencySumMS},
			{"timed_requests", g.Direct.TimedRequests},
		} {
			if want := int64(row[c.name].(float64)); c.got != want {
				t.Errorf("group %d %s = %d, dashboard = %d", g.ID, c.name, c.got, want)
			}
		}
		if want := row["cost_platform_nanos"].(string); g.Direct.CostPlatformNanos != want {
			t.Errorf("group %d cost = %s, dashboard = %s", g.ID, g.Direct.CostPlatformNanos, want)
		}
	}
}
