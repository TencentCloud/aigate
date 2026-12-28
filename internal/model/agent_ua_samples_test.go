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
	"crypto/sha256"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"aigate/internal/model"
)

// listAgentUASamples 读取全部样本，测试内统一用它断言落库结果。
func listAgentUASamples(t *testing.T, store *model.Store) []model.AgentUASample {
	t.Helper()
	rows, err := store.ListAgentUASamples(testCtx())
	if err != nil {
		t.Fatalf("list agent ua samples: %v", err)
	}
	if rows == nil {
		t.Fatal("ListAgentUASamples 返回 nil 切片，期望非 nil 空切片")
	}
	return rows
}

// TestRecordAgentUASample_Accumulate 断言同一 UA 累加计数且首见时间不变、末见时间推进。
func TestRecordAgentUASample_Accumulate(t *testing.T) {
	store := newTestStore(t)
	first := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)
	second := first.Add(time.Hour)

	if err := store.RecordAgentUASample(testCtx(), "codex/1.0", first); err != nil {
		t.Fatalf("first record: %v", err)
	}
	if err := store.RecordAgentUASample(testCtx(), "codex/1.0", second); err != nil {
		t.Fatalf("second record: %v", err)
	}

	rows := listAgentUASamples(t, store)
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1", len(rows))
	}
	got := rows[0]
	if got.UserAgent != "codex/1.0" || got.RequestCount != 2 {
		t.Errorf("got user_agent=%q request_count=%d, want codex/1.0 / 2", got.UserAgent, got.RequestCount)
	}
	if !got.FirstSeenAt.Equal(first) {
		t.Errorf("first_seen_at=%v, want %v", got.FirstSeenAt, first)
	}
	if !got.LastSeenAt.Equal(second) {
		t.Errorf("last_seen_at=%v, want %v", got.LastSeenAt, second)
	}
}

// TestRecordAgentUASample_CaseSensitiveDistinct 断言大小写不同的 UA 是两条样本（字节精确去重）。
func TestRecordAgentUASample_CaseSensitiveDistinct(t *testing.T) {
	store := newTestStore(t)
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	for _, ua := range []string{"Codex/1.0", "codex/1.0"} {
		if err := store.RecordAgentUASample(testCtx(), ua, at); err != nil {
			t.Fatalf("record %q: %v", ua, err)
		}
	}

	rows := listAgentUASamples(t, store)
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(rows))
	}
	seen := map[string]bool{}
	for _, row := range rows {
		seen[row.UserAgent] = true
		if row.RequestCount != 1 {
			t.Errorf("UA %q request_count=%d, want 1", row.UserAgent, row.RequestCount)
		}
	}
	if !seen["Codex/1.0"] || !seen["codex/1.0"] {
		t.Errorf("samples = %v, want both Codex/1.0 and codex/1.0", seen)
	}
}

// TestRecordAgentUASample_EmptyAndTruncate 断言空白 UA 不落行、去空白、超长 UA 按 UTF-8 边界截断。
func TestRecordAgentUASample_EmptyAndTruncate(t *testing.T) {
	store := newTestStore(t)
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	for _, ua := range []string{"", "   "} {
		if err := store.RecordAgentUASample(testCtx(), ua, at); err != nil {
			t.Fatalf("record %q: %v", ua, err)
		}
	}
	if rows := listAgentUASamples(t, store); len(rows) != 0 {
		t.Fatalf("blank UA stored %d rows, want 0", len(rows))
	}

	if err := store.RecordAgentUASample(testCtx(), "  trimmed/1.0  ", at); err != nil {
		t.Fatalf("record trimmed UA: %v", err)
	}
	long := strings.Repeat("界", 200) // 600 字节，512 字节内恰好容纳 170 个 rune（510 字节）
	if err := store.RecordAgentUASample(testCtx(), long, at); err != nil {
		t.Fatalf("record long UA: %v", err)
	}

	rows := listAgentUASamples(t, store)
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(rows))
	}
	byUA := map[string]model.AgentUASample{}
	for _, row := range rows {
		byUA[row.UserAgent] = row
	}
	if _, ok := byUA["trimmed/1.0"]; !ok {
		t.Errorf("UA 未去空白，落库值集合 = %v", byUA)
	}
	want := strings.Repeat("界", 170)
	stored, ok := byUA[want]
	if !ok {
		t.Fatalf("超长 UA 未截断到 %d 字节，落库值集合 = %v", len(want), byUA)
	}
	if !utf8.ValidString(stored.UserAgent) || len(stored.UserAgent) > 512 {
		t.Errorf("截断结果非法 UTF-8 或超过 512 字节：%q (%d bytes)", stored.UserAgent, len(stored.UserAgent))
	}
}

// TestRecordAgentUASample_Cap 断言达到上限后不新增行，但已有行仍可继续累加。
func TestRecordAgentUASample_Cap(t *testing.T) {
	if model.MaxAgentUASamples != 2000 {
		t.Fatalf("MaxAgentUASamples = %d, want 2000", model.MaxAgentUASamples)
	}
	store := newTestStore(t)
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	for i := 0; i < model.MaxAgentUASamples; i++ {
		ua := fmt.Sprintf("ua-%04d", i)
		if err := store.RecordAgentUASample(testCtx(), ua, at); err != nil {
			t.Fatalf("record %q: %v", ua, err)
		}
	}
	if rows := listAgentUASamples(t, store); len(rows) != model.MaxAgentUASamples {
		t.Fatalf("got %d rows, want %d", len(rows), model.MaxAgentUASamples)
	}

	if err := store.RecordAgentUASample(testCtx(), "new-ua", at); err != nil {
		t.Fatalf("record over cap: %v", err)
	}
	rows := listAgentUASamples(t, store)
	if len(rows) != model.MaxAgentUASamples {
		t.Fatalf("超上限后 got %d rows, want %d", len(rows), model.MaxAgentUASamples)
	}
	for _, row := range rows {
		if row.UserAgent == "new-ua" {
			t.Error("超上限后仍新增了 new-ua 行")
		}
	}

	later := at.Add(time.Hour)
	if err := store.RecordAgentUASample(testCtx(), "ua-0000", later); err != nil {
		t.Fatalf("record existing UA over cap: %v", err)
	}
	rows = listAgentUASamples(t, store)
	var found *model.AgentUASample
	for i := range rows {
		if rows[i].UserAgent == "ua-0000" {
			found = &rows[i]
		}
	}
	if found == nil {
		t.Fatal("已有行 ua-0000 丢失")
	}
	if found.RequestCount != 2 || !found.LastSeenAt.Equal(later) {
		t.Errorf("已有行累加结果 request_count=%d last_seen_at=%v, want 2 / %v", found.RequestCount, found.LastSeenAt, later)
	}
}

// TestRecordAgentUASample_CapWarnSummary 断言上限告警只写被丢弃 UA 的有界摘要：
// 既不输出完整 UA，也不把客户端可控的控制字符带进日志。
func TestRecordAgentUASample_CapWarnSummary(t *testing.T) {
	store := newTestStore(t)
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	for i := 0; i < model.MaxAgentUASamples; i++ {
		if err := store.RecordAgentUASample(testCtx(), fmt.Sprintf("ua-%04d", i), at); err != nil {
			t.Fatalf("record ua-%04d: %v", i, err)
		}
	}

	var logs strings.Builder
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })

	// 带换行伪造行与超长尾部的客户端 UA，验证告警不会放大或污染日志。
	ua := "dropped-ua\nFORGED LOG LINE " + strings.Repeat("X", 400)
	if err := store.RecordAgentUASample(testCtx(), ua, at); err != nil {
		t.Fatalf("record over cap: %v", err)
	}
	out := logs.String()
	digest := sha256.Sum256([]byte(ua))
	want := fmt.Sprintf("%x", digest)[:16]
	if !strings.Contains(out, "agent ua sample dropped: capacity reached") {
		t.Errorf("上限告警未输出：%q", out)
	}
	if !strings.Contains(out, fmt.Sprintf("cap=%d", model.MaxAgentUASamples)) {
		t.Errorf("上限告警缺少 cap=%d：%q", model.MaxAgentUASamples, out)
	}
	if !strings.Contains(out, "ua_digest="+want) {
		t.Errorf("上限告警缺少有界摘要 ua_digest=%s：%q", want, out)
	}
	if strings.Contains(out, ua) || strings.Contains(out, "FORGED LOG LINE") {
		t.Errorf("上限告警泄漏了完整 UA 或客户端控制字符：%q", out)
	}
	if strings.Count(out, "\n") != 1 {
		t.Errorf("告警日志出现额外换行（伪造日志行）：%q", out)
	}
	if rows := listAgentUASamples(t, store); len(rows) != model.MaxAgentUASamples {
		t.Fatalf("超上限后 got %d rows, want %d", len(rows), model.MaxAgentUASamples)
	}
}

// TestListAgentUASamples_Sorted 断言按 request_count DESC, last_seen_at DESC, id ASC 排序。
func TestListAgentUASamples_Sorted(t *testing.T) {
	store := newTestStore(t)
	at := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	record := func(ua string, times ...time.Time) {
		t.Helper()
		for _, at := range times {
			if err := store.RecordAgentUASample(testCtx(), ua, at); err != nil {
				t.Fatalf("record %q: %v", ua, err)
			}
		}
	}
	record("count-3", at, at, at)
	record("count-2-late", at, at.Add(2*time.Hour))
	record("count-2-early", at, at.Add(time.Hour))
	record("tie-1", at)
	record("tie-2", at)

	rows := listAgentUASamples(t, store)
	want := []string{"count-3", "count-2-late", "count-2-early", "tie-1", "tie-2"}
	if len(rows) != len(want) {
		t.Fatalf("got %d rows, want %d", len(rows), len(want))
	}
	for i, row := range rows {
		if row.UserAgent != want[i] {
			t.Errorf("row %d = %q, want %q", i, row.UserAgent, want[i])
		}
	}
	if rows[len(rows)-2].ID >= rows[len(rows)-1].ID {
		t.Error("相同计数与末见时间时应按 id ASC 排序")
	}
}

// TestAgentUASampleDDLMatchesModel 断言 MySQL 建表脚本的排序规则与唯一键名不被 parity 测试漏掉：
// GORM/SQLite 的唯一索引天然是 BINARY（大小写敏感），MySQL 必须靠 utf8mb4_bin 达到同样语义。
func TestAgentUASampleDDLMatchesModel(t *testing.T) {
	raw, err := os.ReadFile("../../sql/init.sql")
	if err != nil {
		t.Fatalf("read sql/init.sql: %v", err)
	}
	content := string(raw)
	const marker = "CREATE TABLE IF NOT EXISTS `agent_ua_samples` ("
	start := strings.Index(content, marker)
	if start < 0 {
		t.Fatalf("sql/init.sql 缺少 %q", marker)
	}
	body := content[start:]
	if semi := strings.Index(body, ";"); semi >= 0 {
		body = body[:semi+1]
	}
	end := strings.Index(body, "\n) ENGINE")
	if end < 0 {
		t.Fatal("sql/init.sql 的 agent_ua_samples 建表语句格式不符")
	}
	block := body[:end]
	for _, line := range strings.Split(block, "\n") {
		if strings.Contains(line, "`user_agent`") && strings.Contains(line, "VARCHAR") {
			if !strings.Contains(line, "COLLATE utf8mb4_bin") {
				t.Errorf("user_agent 列必须使用 utf8mb4_bin：%q", line)
			}
		}
	}
	for _, want := range []string{
		"UNIQUE KEY `uk_agent_ua_samples_user_agent` (`user_agent`)",
		"KEY `idx_agent_ua_samples_last_seen_at` (`last_seen_at`)",
		"`request_count`",
		"`first_seen_at`",
		"`last_seen_at`",
		"ENGINE = InnoDB DEFAULT CHARSET = utf8mb4 COLLATE = utf8mb4_unicode_ci",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("sql/init.sql 的 agent_ua_samples 建表语句缺少 %q", want)
		}
	}
}
