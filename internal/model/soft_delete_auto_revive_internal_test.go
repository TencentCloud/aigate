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

// 白盒单测：唯一键包含 deleted_at 后，自动路由实例/候选边的 ensure 在「删后重建」与
// 「不可见但占键的行」两种情形下必须仍然产出可用的活跃行。
//
// 必须白盒的理由：要人为制造「deleted_at 为非文本哨兵形态、GORM 查询不可见却占唯一键」的行，
// 只能绕过 GORM 软删直接写库；同时要冻结时钟复现删→重建的时序。

import (
	"context"
	"testing"
	"time"
)

// TestEnsureAutoServiceModelAfterDeleteRecreateWithFrozenClock 钉住「删上游→重建→ensure」
// 在同一 DATETIME(3) 刻度（冻结 NowFunc）下仍产出活跃候选边：新建候选边的 deleted_at 走
// 列默认值文本哨兵，不会被旧软删行的墙钟时间戳顶掉，MatchTargets 能看到新目标。
func TestEnsureAutoServiceModelAfterDeleteRecreateWithFrozenClock(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()
	// 冻结时钟：删除与重建落在同一时刻，复现批导入/快速重建的同一 DATETIME(3) 刻度。
	frozen := time.Date(2026, 12, 18, 21, 0, 0, 123_000_000, time.Local)
	store.db.NowFunc = func() time.Time { return frozen }

	newModel := func() *AIModel {
		return &AIModel{Provider: "p", ModelID: "m", ModelName: "M", URL: "https://up/v1",
			ProtocolType: ModelTypeOpenAI, QuotaDay: -1, Enabled: true}
	}
	first := newModel()
	if err := store.CreateProviderModelWithAutoServiceModel(ctx, first, nil); err != nil {
		t.Fatalf("create first provider model: %v", err)
	}
	if err := store.DeleteProviderModel(ctx, first.ID); err != nil {
		t.Fatalf("DeleteProviderModel: %v", err)
	}

	second := newModel()
	if err := store.CreateProviderModelWithAutoServiceModel(ctx, second, nil); err != nil {
		t.Fatalf("create second provider model: %v", err)
	}
	svc, err := store.GetServiceModelByNameKey(ctx, "p-m")
	if err != nil {
		t.Fatalf("GetServiceModelByNameKey: %v", err)
	}
	res, err := store.EnsureAutoServiceModelForGroup(ctx, "p", "m")
	if err != nil {
		t.Fatalf("EnsureAutoServiceModelForGroup: %v", err)
	}
	if res.Skipped || res.ServiceModel == nil || res.ServiceModel.ID != svc.ID {
		t.Fatalf("ensure result = %+v, want active service model %d", res, svc.ID)
	}

	targets, err := store.ListAIModelTargets(ctx, svc.ID)
	if err != nil || len(targets) != 1 || targets[0].UpstreamID != second.ID ||
		targets[0].DeletedAt.Valid == false || !targets[0].DeletedAt.Time.Equal(sentinelTime()) {
		t.Fatalf("active targets = %+v err=%v, want exactly the recreated upstream %d", targets, err, second.ID)
	}
	cands, err := store.MatchTargets(ctx, svc.ID, nil)
	if err != nil || len(cands) != 1 || cands[0].ProviderModelID != second.ID {
		t.Fatalf("MatchTargets = (%+v, %v), want candidate upstream %d", cands, err, second.ID)
	}
}

// TestEnsureAutoServiceModelRevivesHiddenTargetRow 钉住「不可见但占键」的候选边行：
// 唯一键 (router_id, upstream_id, scope, scope_id, deleted_at) 被一条 deleted_at 按时间值
// 等价哨兵、但文本不等于哨兵（SQLite 序列化为 "1970-01-01 00:00:00+00:00"）的行占住时，
// GORM 软删查询查不到它；reviveHiddenRowsTx 必须把它恢复为活跃文本哨兵并让它重新可见。
// 这里直接白盒调用 reviveHiddenRowsTx —— ensure 的跳过分支只有在插入真正被 ON CONFLICT
// 跳过时才会走到，而「隐藏行与列默认值文本不同」在 SQLite 上不产生冲突，故无法从 ensure
// 入口到达该分支（见报告中的机制说明）。
func TestEnsureAutoServiceModelRevivesHiddenTargetRow(t *testing.T) {
	store := newInternalTestStore(t)
	ctx := context.Background()

	up := &AIModel{Provider: "p", ModelID: "m", ModelName: "M", URL: "https://up/v1",
		ProtocolType: ModelTypeOpenAI, QuotaDay: -1, Enabled: true}
	if err := store.CreateProviderModelWithAutoServiceModel(ctx, up, nil); err != nil {
		t.Fatalf("create provider model: %v", err)
	}
	svc, err := store.GetServiceModelByNameKey(ctx, "p-m")
	if err != nil {
		t.Fatalf("GetServiceModelByNameKey: %v", err)
	}
	// 软删活跃候选边，再把它的 deleted_at 改成时间值形态（SQLite 序列化带 +00:00），
	// 使其对 GORM 软删查询不可见。
	if err := store.db.Where("router_id = ? AND upstream_id = ?", svc.ID, up.ID).
		Delete(&AIModelTarget{}).Error; err != nil {
		t.Fatalf("soft delete auto target: %v", err)
	}
	if err := store.db.Exec(
		"UPDATE ai_model_targets SET deleted_at = ? WHERE router_id = ? AND upstream_id = ?",
		"1970-01-01 00:00:00+00:00", svc.ID, up.ID).Error; err != nil {
		t.Fatalf("mark hidden target row: %v", err)
	}
	var visible int64
	if err := store.db.Model(&AIModelTarget{}).
		Where("router_id = ? AND upstream_id = ?", svc.ID, up.ID).Count(&visible).Error; err != nil {
		t.Fatalf("count visible targets: %v", err)
	}
	if visible != 0 {
		t.Fatalf("target row should be invisible before revive, count = %d", visible)
	}

	revived, err := reviveHiddenRowsTx(store.db, &AIModelTarget{},
		"router_id = ? AND upstream_id = ?", svc.ID, up.ID)
	if err != nil {
		t.Fatalf("reviveHiddenRowsTx: %v", err)
	}
	if revived != 1 {
		t.Fatalf("revived = %d, want 1", revived)
	}
	targets, err := store.ListAIModelTargets(ctx, svc.ID)
	if err != nil || len(targets) != 1 || targets[0].UpstreamID != up.ID {
		t.Fatalf("active targets = %+v err=%v, want revived upstream %d", targets, err, up.ID)
	}
	cands, err := store.MatchTargets(ctx, svc.ID, nil)
	if err != nil || len(cands) != 1 || cands[0].ProviderModelID != up.ID {
		t.Fatalf("MatchTargets = (%+v, %v), want candidate upstream %d", cands, err, up.ID)
	}
	var text string
	if err := store.db.Unscoped().Raw(
		"SELECT CAST(deleted_at AS TEXT) FROM ai_model_targets WHERE router_id = ? AND upstream_id = ?",
		svc.ID, up.ID).Scan(&text).Error; err != nil {
		t.Fatalf("read revived deleted_at text: %v", err)
	}
	if text != deletedAtSentinel {
		t.Fatalf("revived deleted_at text = %q, want %q", text, deletedAtSentinel)
	}
}

// sentinelTime 返回列默认/zerovalue 对应的哨兵时间（与模型 tag 一致）。
func sentinelTime() time.Time {
	return time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
}
