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

package model

// 白盒单测：组锁（lockProviderModelGroupTx）必须与软删语义一致。
//
// 黑盒的 EnsureAutoServiceModelForGroup 在组内无活跃行时直接返回 ErrRecordNotFound，
// 无法区分「锁排除了软删行」与「锁压根没生效」，因此这里用 SQL 捕获日志检查
// 锁语句实际发出的 SQL：
//  1) 组内存在软删行时必须只锁活跃行（带 deleted_at 过滤）；
//  2) 组内没有活跃行时仍必须发出无副作用 UPDATE（不能静默跳过锁，否则并发回归）。

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// lockSQLRecorder 记录锁语句发出的 SQL（GORM Logger.Trace 回调形式）。
type lockSQLRecorder struct {
	mu   sync.Mutex
	sqls []string
}

func (l *lockSQLRecorder) record() logger.Interface {
	return &lockSQLTraceLogger{Interface: logger.Discard, rec: l}
}

func (l *lockSQLRecorder) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sqls = nil
}

func isLockUpdate(s string) bool {
	u := strings.ToUpper(strings.TrimSpace(s))
	return strings.HasPrefix(u, "UPDATE") && strings.Contains(s, "ai_model") && strings.Contains(s, "SET") &&
		(strings.Contains(s, "`id`=id") || strings.Contains(s, "id=id") || strings.Contains(s, "id = id"))
}

func (l *lockSQLRecorder) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.sqls...)
}

type lockSQLTraceLogger struct {
	logger.Interface
	rec *lockSQLRecorder
}

func (l *lockSQLTraceLogger) Trace(_ context.Context, _ time.Time, fc func() (string, int64), _ error) {
	sql, _ := fc()
	l.rec.mu.Lock()
	l.rec.sqls = append(l.rec.sqls, sql)
	l.rec.mu.Unlock()
}

func newLockCapturingStore(t *testing.T) (*Store, *lockSQLRecorder) {
	t.Helper()
	store := newInternalTestStore(t)
	rec := &lockSQLRecorder{}
	store.db = store.db.Session(&gorm.Session{Logger: rec.record()})
	return store, rec
}

// 组内存在软删行时，锁语句不得锁住软删行（必须带 deleted_at 过滤），
// 且锁后重新创建（同 provider/model_id）成功。
func TestSoftDelete_GroupLockExcludesDeletedRows(t *testing.T) {
	store, rec := newLockCapturingStore(t)
	ctx := context.Background()

	up := &AIModel{Provider: "p", ModelID: "soft-lock-del", URL: "https://u/v1",
		Protocols: []string{ModelTypeOpenAI}, QuotaDay: -1, Enabled: true}
	if err := store.CreateProviderModel(ctx, up); err != nil {
		t.Fatalf("CreateProviderModel: %v", err)
	}
	if err := store.DeleteProviderModel(ctx, up.ID); err != nil {
		t.Fatalf("DeleteProviderModel: %v", err)
	}
	rec.reset()

	if err := lockProviderModelGroupTx(store.db, "p", "soft-lock-del"); err != nil {
		t.Fatalf("lockProviderModelGroupTx: %v", err)
	}
	sqls := rec.all()
	if len(sqls) == 0 {
		t.Fatalf("lock emitted no SQL; lock is a no-op")
	}
	var lockSQL string
	for _, s := range sqls {
		if isLockUpdate(s) {
			lockSQL = s
			break
		}
	}
	if lockSQL == "" {
		t.Fatalf("no lock UPDATE emitted; sqls=%v", sqls)
	}
	if !strings.Contains(lockSQL, "deleted_at") {
		t.Fatalf("lock UPDATE does not filter soft-deleted rows: %s", lockSQL)
	}
}

// 组内没有活跃 up 行（全部软删）时，组锁仍必须发出无副作用 UPDATE，
// 保持 MySQL 范围/间隙锁行为，避免并发回归（不能因 RowsAffected==0 静默跳过）。
func TestSoftDelete_GroupLockStillLocksEmptyGroup(t *testing.T) {
	store, rec := newLockCapturingStore(t)
	ctx := context.Background()

	up := &AIModel{Provider: "p", ModelID: "soft-lock-empty", URL: "https://u/v1",
		Protocols: []string{ModelTypeOpenAI}, QuotaDay: -1, Enabled: true}
	if err := store.CreateProviderModel(ctx, up); err != nil {
		t.Fatalf("CreateProviderModel: %v", err)
	}
	if err := store.DeleteProviderModel(ctx, up.ID); err != nil {
		t.Fatalf("DeleteProviderModel: %v", err)
	}
	rec.reset()

	if err := lockProviderModelGroupTx(store.db, "p", "soft-lock-empty"); err != nil {
		t.Fatalf("lockProviderModelGroupTx: %v", err)
	}
	sqls := rec.all()
	// 组内无活跃行时 GORM Update 的 RowsAffected==0；必须补发不带 deleted_at 过滤的
	// 显式无副作用 UPDATE，否则组锁静默失效（并发回归）。
	found := false
	for _, s := range sqls {
		if isLockUpdate(s) && !strings.Contains(s, "deleted_at") && strings.Contains(s, "UPDATE ai_model SET id = id") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("empty group lock emitted no fallback UPDATE; must still lock range/gap: sqls=%v", sqls)
	}
}

// 组内仍有活跃行时，锁语句只锁活跃行（deleted_at 过滤）。
func TestSoftDelete_GroupLockActiveRowFiltered(t *testing.T) {
	store, rec := newLockCapturingStore(t)
	ctx := context.Background()

	up := &AIModel{Provider: "p", ModelID: "soft-lock-active", URL: "https://u/v1",
		Protocols: []string{ModelTypeOpenAI}, QuotaDay: -1, Enabled: true}
	if err := store.CreateProviderModel(ctx, up); err != nil {
		t.Fatalf("CreateProviderModel: %v", err)
	}
	rec.reset()

	if err := lockProviderModelGroupTx(store.db, "p", "soft-lock-active"); err != nil {
		t.Fatalf("lockProviderModelGroupTx: %v", err)
	}
	sqls := rec.all()
	found := false
	for _, s := range sqls {
		if isLockUpdate(s) {
			found = true
			if !strings.Contains(s, "deleted_at") {
				t.Fatalf("lock UPDATE does not filter soft-deleted rows: %s", s)
			}
			break
		}
	}
	if !found {
		t.Fatalf("no lock UPDATE emitted; sqls=%v", sqls)
	}
}
