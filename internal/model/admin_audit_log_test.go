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

package model_test

import (
	"errors"
	"testing"
	"time"

	"aigate/internal/model"
)

// TestAdminAuditLogCreateAndList 覆盖管理操作审计行的写入与查询：
// 零值 CreatedAt 回填、按时间倒序、各筛选条件、分页 total 与条数、空结果非 nil。
func TestAdminAuditLogCreateAndList(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	now := time.Now().UTC().Truncate(time.Millisecond)

	seed := []model.AdminAuditLog{
		{
			ActorID: 1, ActorUsername: "root", Action: "create", ResourceType: "user", ResourceID: 10,
			ResourceName: "alice", ChangesJSON: "[]", Method: "POST", Path: "/admin/users",
			StatusCode: 201, ClientIP: "127.0.0.1", CreatedAt: now.Add(-3 * time.Hour),
		},
		{
			ActorID: 2, ActorUsername: "bob", Action: "update", ResourceType: "user", ResourceID: 20,
			ResourceName: "carol", ChangesJSON: "[]", Method: "PUT", Path: "/admin/users/20",
			StatusCode: 200, ClientIP: "10.0.0.1", CreatedAt: now.Add(-2 * time.Hour),
		},
		{
			ActorID: 1, ActorUsername: "root", Action: "update", ResourceType: "api_key", ResourceID: 10,
			ResourceName: "k1", ChangesJSON: "[]", Method: "PUT", Path: "/admin/keys/10",
			StatusCode: 200, ClientIP: "127.0.0.1", CreatedAt: now.Add(-1 * time.Hour),
		},
	}
	for i := range seed {
		if err := store.CreateAdminAuditLog(ctx, &seed[i]); err != nil {
			t.Fatalf("create audit log %d: %v", i, err)
		}
		if seed[i].ID == 0 {
			t.Fatalf("create audit log %d: ID 未被回填", i)
		}
	}

	// 默认分页：按 created_at DESC, id DESC 排序。
	rows, total, err := store.ListAdminAuditLogs(ctx, model.AdminAuditLogFilter{})
	if err != nil {
		t.Fatalf("list audit logs: %v", err)
	}
	if total != 3 || len(rows) != 3 {
		t.Fatalf("默认分页 total/len = %d/%d, want 3/3", total, len(rows))
	}
	wantOrder := []uint{seed[2].ID, seed[1].ID, seed[0].ID}
	for i, id := range wantOrder {
		if rows[i].ID != id {
			t.Fatalf("默认排序第 %d 行 ID = %d, want %d", i, rows[i].ID, id)
		}
	}

	start := now.Add(-2 * time.Hour)
	end := now.Add(-1 * time.Hour)
	cases := []struct {
		name   string
		filter model.AdminAuditLogFilter
		want   int
	}{
		{"actor", model.AdminAuditLogFilter{ActorID: 1}, 2},
		{"action", model.AdminAuditLogFilter{Action: "update"}, 2},
		{"resource type", model.AdminAuditLogFilter{ResourceType: "user"}, 2},
		{"resource id", model.AdminAuditLogFilter{ResourceID: 10}, 2},
		{"start inclusive", model.AdminAuditLogFilter{Start: &start}, 2},
		{"end exclusive", model.AdminAuditLogFilter{End: &end}, 2},
		{"window", model.AdminAuditLogFilter{Start: &start, End: &end}, 1},
		{"combined", model.AdminAuditLogFilter{ActorID: 1, Action: "update", ResourceType: "api_key"}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, gotTotal, err := store.ListAdminAuditLogs(ctx, tc.filter)
			if err != nil {
				t.Fatalf("list audit logs: %v", err)
			}
			if gotTotal != int64(tc.want) || len(got) != tc.want {
				t.Fatalf("total/len = %d/%d, want %d/%d", gotTotal, len(got), tc.want, tc.want)
			}
		})
	}

	// 显式分页：page=2&page_size=2 → 只剩最早一条，total 仍是 3。
	pageRows, pageTotal, err := store.ListAdminAuditLogs(ctx, model.AdminAuditLogFilter{Page: 2, PageSize: 2})
	if err != nil {
		t.Fatalf("list page 2: %v", err)
	}
	if pageTotal != 3 || len(pageRows) != 1 {
		t.Fatalf("page 2 total/len = %d/%d, want 3/1", pageTotal, len(pageRows))
	}
	if pageRows[0].ID != seed[0].ID {
		t.Fatalf("page 2 首行 ID = %d, want %d", pageRows[0].ID, seed[0].ID)
	}

	// 空结果：返回空切片而非 nil。
	emptyRows, emptyTotal, err := store.ListAdminAuditLogs(ctx, model.AdminAuditLogFilter{ActorID: 999})
	if err != nil {
		t.Fatalf("list empty: %v", err)
	}
	if emptyTotal != 0 || len(emptyRows) != 0 {
		t.Fatalf("空结果 total/len = %d/%d, want 0/0", emptyTotal, len(emptyRows))
	}
	if emptyRows == nil {
		t.Fatal("空结果返回 nil 切片，应为空切片")
	}

	// 零值 CreatedAt 在写入时回填为当前 UTC 时间。
	before := time.Now().UTC().Add(-time.Second)
	backfilled := model.AdminAuditLog{
		ActorID: 3, ActorUsername: "carol", Action: "delete", ResourceType: "webhook", ResourceID: 30,
		ResourceName: "hook", ChangesJSON: "[]", Method: "DELETE", Path: "/admin/webhooks/30",
		StatusCode: 200, ClientIP: "127.0.0.1",
	}
	if err := store.CreateAdminAuditLog(ctx, &backfilled); err != nil {
		t.Fatalf("create backfilled audit log: %v", err)
	}
	after := time.Now().UTC().Add(time.Second)
	if backfilled.CreatedAt.IsZero() {
		t.Fatal("零值 CreatedAt 未被回填")
	}
	if backfilled.CreatedAt.Before(before) || backfilled.CreatedAt.After(after) {
		t.Fatalf("CreatedAt = %v, want 位于 [%v, %v]", backfilled.CreatedAt, before, after)
	}
	backRows, backTotal, err := store.ListAdminAuditLogs(ctx, model.AdminAuditLogFilter{ActorID: 3})
	if err != nil {
		t.Fatalf("list backfilled: %v", err)
	}
	if backTotal != 1 || len(backRows) != 1 || backRows[0].CreatedAt.IsZero() {
		t.Fatalf("回填后查询 total/len = %d/%d, CreatedAt=%v", backTotal, len(backRows), backRows[0].CreatedAt)
	}

	// 分页大小上限：PageSize 超过 500 时截断为 500。
	t.Run("page size cap", func(t *testing.T) {
		capStore := newTestStore(t)
		const totalRows = 505
		for i := 0; i < totalRows; i++ {
			row := model.AdminAuditLog{
				ActorID: 1, Action: "update", ResourceType: "user", ResourceID: uint(i + 1),
				ChangesJSON: "[]", Method: "PUT", Path: "/admin/users",
				CreatedAt: now.Add(-time.Duration(i) * time.Second),
			}
			if err := capStore.CreateAdminAuditLog(ctx, &row); err != nil {
				t.Fatalf("create audit log %d: %v", i, err)
			}
		}
		got, gotTotal, err := capStore.ListAdminAuditLogs(ctx, model.AdminAuditLogFilter{PageSize: 1000})
		if err != nil {
			t.Fatalf("list capped: %v", err)
		}
		if gotTotal != totalRows || len(got) != 500 {
			t.Fatalf("capped total/len = %d/%d, want %d/500", gotTotal, len(got), totalRows)
		}
	})
}

// TestExportAdminAuditLogs 覆盖审计记录的流式导出游标：
// 按 id 升序分批与批大小、各筛选条件与列表同口径、分页字段被忽略、
// 空结果不回调、batch<=0 取默认批大小、回调错误原样返回、
// 导出期间新写入的行不重不漏。
func TestExportAdminAuditLogs(t *testing.T) {
	store := newTestStore(t)
	ctx := testCtx()
	now := time.Now().UTC().Truncate(time.Millisecond)

	seed := []model.AdminAuditLog{
		{
			ActorID: 1, ActorUsername: "root", Action: "create", ResourceType: "user", ResourceID: 10,
			ResourceName: "alice", ChangesJSON: "[]", Method: "POST", Path: "/admin/users",
			StatusCode: 201, ClientIP: "127.0.0.1", CreatedAt: now.Add(-5 * time.Hour),
		},
		{
			ActorID: 2, ActorUsername: "bob", Action: "update", ResourceType: "user", ResourceID: 20,
			ResourceName: "carol", ChangesJSON: "[]", Method: "PUT", Path: "/admin/users/20",
			StatusCode: 200, ClientIP: "10.0.0.1", CreatedAt: now.Add(-4 * time.Hour),
		},
		{
			ActorID: 1, ActorUsername: "root", Action: "update", ResourceType: "api_key", ResourceID: 10,
			ResourceName: "k1", ChangesJSON: "[]", Method: "PUT", Path: "/admin/keys/10",
			StatusCode: 200, ClientIP: "127.0.0.1", CreatedAt: now.Add(-3 * time.Hour),
		},
		{
			ActorID: 3, ActorUsername: "carol", Action: "delete", ResourceType: "webhook", ResourceID: 30,
			ResourceName: "hook", ChangesJSON: "[]", Method: "DELETE", Path: "/admin/webhooks/30",
			StatusCode: 200, ClientIP: "127.0.0.1", CreatedAt: now.Add(-2 * time.Hour),
		},
		{
			ActorID: 2, ActorUsername: "bob", Action: "create", ResourceType: "api_key", ResourceID: 20,
			ResourceName: "k2", ChangesJSON: "[]", Method: "POST", Path: "/admin/keys",
			StatusCode: 201, ClientIP: "10.0.0.1", CreatedAt: now.Add(-1 * time.Hour),
		},
	}
	for i := range seed {
		if err := store.CreateAdminAuditLog(ctx, &seed[i]); err != nil {
			t.Fatalf("create audit log %d: %v", i, err)
		}
	}
	seedIDs := make([]uint, len(seed))
	for i := range seed {
		seedIDs[i] = seed[i].ID
	}

	// export 以给定过滤条件与批大小导出全部行，返回收集到的行与每批长度。
	export := func(t *testing.T, f model.AdminAuditLogFilter, batch int) ([]model.AdminAuditLog, []int) {
		t.Helper()
		var rows []model.AdminAuditLog
		var batchLens []int
		err := store.ExportAdminAuditLogs(ctx, f, batch, func(batchRows []model.AdminAuditLog) error {
			batchLens = append(batchLens, len(batchRows))
			rows = append(rows, batchRows...)
			return nil
		})
		if err != nil {
			t.Fatalf("export admin audit logs: %v", err)
		}
		return rows, batchLens
	}
	// assertIDs 断言导出行的 ID 序列与 want 完全一致（含顺序）。
	assertIDs := func(t *testing.T, got []model.AdminAuditLog, want ...uint) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("导出 %d 行, want %d 行", len(got), len(want))
		}
		for i, id := range want {
			if got[i].ID != id {
				t.Fatalf("第 %d 行 ID = %d, want %d", i, got[i].ID, id)
			}
		}
	}

	// 不分批过滤：batch=2 时 5 条行分 3 批（2、2、1），整体 ID 严格升序。
	t.Run("batches ascending", func(t *testing.T) {
		rows, batchLens := export(t, model.AdminAuditLogFilter{}, 2)
		if len(batchLens) != 3 || batchLens[0] != 2 || batchLens[1] != 2 || batchLens[2] != 1 {
			t.Fatalf("批次长度 = %v, want [2 2 1]", batchLens)
		}
		assertIDs(t, rows, seedIDs...)
		for i := 1; i < len(rows); i++ {
			if rows[i].ID <= rows[i-1].ID {
				t.Fatalf("导出顺序非严格升序: ID[%d]=%d, ID[%d]=%d", i-1, rows[i-1].ID, i, rows[i].ID)
			}
		}
	})

	// 筛选条件与 ListAdminAuditLogs 同口径：六个条件及其组合都生效。
	start := now.Add(-4 * time.Hour)
	end := now.Add(-2 * time.Hour)
	filterCases := []struct {
		name   string
		filter model.AdminAuditLogFilter
		want   []uint
	}{
		{"actor", model.AdminAuditLogFilter{ActorID: 1}, []uint{seedIDs[0], seedIDs[2]}},
		{"action", model.AdminAuditLogFilter{Action: "update"}, []uint{seedIDs[1], seedIDs[2]}},
		{"resource type", model.AdminAuditLogFilter{ResourceType: "user"}, []uint{seedIDs[0], seedIDs[1]}},
		{"resource id", model.AdminAuditLogFilter{ResourceID: 10}, []uint{seedIDs[0], seedIDs[2]}},
		{"start inclusive", model.AdminAuditLogFilter{Start: &start}, []uint{seedIDs[1], seedIDs[2], seedIDs[3], seedIDs[4]}},
		{"end exclusive", model.AdminAuditLogFilter{End: &end}, []uint{seedIDs[0], seedIDs[1], seedIDs[2]}},
		{"window", model.AdminAuditLogFilter{Start: &start, End: &end}, []uint{seedIDs[1], seedIDs[2]}},
		{
			"combined",
			model.AdminAuditLogFilter{ActorID: 1, Action: "update", ResourceType: "api_key", ResourceID: 10},
			[]uint{seedIDs[2]},
		},
	}
	for _, tc := range filterCases {
		t.Run("filter/"+tc.name, func(t *testing.T) {
			rows, _ := export(t, tc.filter, 2)
			assertIDs(t, rows, tc.want...)
		})
	}

	// 分页字段被忽略：Page/PageSize 不影响导出结果，筛选仍生效。
	t.Run("pagination ignored", func(t *testing.T) {
		rows, _ := export(t, model.AdminAuditLogFilter{Page: 99, PageSize: 1}, 2)
		assertIDs(t, rows, seedIDs...)
		filtered, _ := export(t, model.AdminAuditLogFilter{ActorID: 1, Page: 99, PageSize: 1}, 2)
		assertIDs(t, filtered, seedIDs[0], seedIDs[2])
	})

	// 空结果不调用回调且不报错。
	t.Run("empty result", func(t *testing.T) {
		called := 0
		if err := store.ExportAdminAuditLogs(ctx, model.AdminAuditLogFilter{ActorID: 999}, 2, func([]model.AdminAuditLog) error {
			called++
			return nil
		}); err != nil {
			t.Fatalf("export empty: %v", err)
		}
		if called != 0 {
			t.Fatalf("空结果回调次数 = %d, want 0", called)
		}
	})

	// 回调返回哨兵 error 时原样返回，且不再继续导出后续批次。
	t.Run("callback error propagated", func(t *testing.T) {
		errStop := errors.New("stop exporting")
		calls := 0
		err := store.ExportAdminAuditLogs(ctx, model.AdminAuditLogFilter{}, 2, func([]model.AdminAuditLog) error {
			calls++
			return errStop
		})
		if err != errStop {
			t.Fatalf("导出错误 = %v, want 原样返回哨兵 %v", err, errStop)
		}
		if calls != 1 {
			t.Fatalf("回调次数 = %d, want 1", calls)
		}
	})

	// batch<=0 取默认批大小：3 条行只回调一次。
	t.Run("batch <= 0 defaults", func(t *testing.T) {
		smallStore := newTestStore(t)
		for i := 0; i < 3; i++ {
			row := model.AdminAuditLog{
				ActorID: 1, ActorUsername: "root", Action: "update", ResourceType: "user", ResourceID: uint(i + 1),
				ChangesJSON: "[]", Method: "PUT", Path: "/admin/users",
				CreatedAt: now.Add(-time.Duration(i) * time.Second),
			}
			if err := smallStore.CreateAdminAuditLog(ctx, &row); err != nil {
				t.Fatalf("create audit log %d: %v", i, err)
			}
		}
		for _, batch := range []int{0, -1} {
			calls, got := 0, 0
			if err := smallStore.ExportAdminAuditLogs(ctx, model.AdminAuditLogFilter{}, batch, func(rows []model.AdminAuditLog) error {
				calls++
				got += len(rows)
				return nil
			}); err != nil {
				t.Fatalf("batch=%d export: %v", batch, err)
			}
			if calls != 1 || got != 3 {
				t.Fatalf("batch=%d 回调次数/行数 = %d/%d, want 1/3", batch, calls, got)
			}
		}
	})

	// 第一批回调期间写入一条更高 ID 的行：最终结果包含该新行恰好一次，
	// 原有行不重不漏。
	t.Run("concurrent insert during export", func(t *testing.T) {
		liveStore := newTestStore(t)
		orig := make([]model.AdminAuditLog, 5)
		for i := range orig {
			orig[i] = model.AdminAuditLog{
				ActorID: 1, ActorUsername: "root", Action: "update", ResourceType: "user", ResourceID: uint(i + 1),
				ChangesJSON: "[]", Method: "PUT", Path: "/admin/users",
				CreatedAt: now.Add(-time.Duration(5-i) * time.Minute),
			}
			if err := liveStore.CreateAdminAuditLog(ctx, &orig[i]); err != nil {
				t.Fatalf("create seed audit log %d: %v", i, err)
			}
		}

		var inserted model.AdminAuditLog
		var insertErr error
		var batches int
		var got []uint
		if err := liveStore.ExportAdminAuditLogs(ctx, model.AdminAuditLogFilter{}, 2, func(rows []model.AdminAuditLog) error {
			if batches == 0 {
				inserted = model.AdminAuditLog{
					ActorID: 1, ActorUsername: "root", Action: "create", ResourceType: "api_key", ResourceID: 99,
					ChangesJSON: "[]", Method: "POST", Path: "/admin/keys",
					CreatedAt: now,
				}
				insertErr = liveStore.CreateAdminAuditLog(ctx, &inserted)
			}
			batches++
			for _, row := range rows {
				got = append(got, row.ID)
			}
			return nil
		}); err != nil {
			t.Fatalf("export with concurrent insert: %v", err)
		}
		if insertErr != nil {
			t.Fatalf("insert during export: %v", insertErr)
		}
		if inserted.ID <= orig[4].ID {
			t.Fatalf("新行 ID = %d, want 大于既有最大 ID %d", inserted.ID, orig[4].ID)
		}
		want := []uint{orig[0].ID, orig[1].ID, orig[2].ID, orig[3].ID, orig[4].ID, inserted.ID}
		if len(got) != len(want) {
			t.Fatalf("导出 %d 行 %v, want %d 行 %v", len(got), got, len(want), want)
		}
		for i, id := range want {
			if got[i] != id {
				t.Fatalf("第 %d 行 ID = %d, want %d（got=%v）", i, got[i], id, got)
			}
		}
	})
}
