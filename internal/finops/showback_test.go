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

package finops

import (
	"context"
	"reflect"
	"testing"
	"time"

	"aigate/internal/model"
)

// setShowbackLocation 设置业务时区并在子测试结束时还原。
func setShowbackLocation(t *testing.T, loc *time.Location) {
	t.Helper()
	prev := model.BusinessLocation()
	model.SetLocation(loc)
	t.Cleanup(func() { model.SetLocation(prev) })
}

// seedShowbackGroup 创建分组并返回实体（ID 由数据库分配）。
func seedShowbackGroup(t *testing.T, store *model.Store, name string, parentID uint) *model.Group {
	t.Helper()
	g := &model.Group{Name: name, ParentGroupID: parentID}
	if err := store.CreateGroup(context.Background(), g); err != nil {
		t.Fatalf("create group %s: %v", name, err)
	}
	return g
}

// seedShowbackUser 创建项目或普通用户并返回 ID。
func seedShowbackUser(t *testing.T, store *model.Store, name, userType string, groupID uint) uint {
	t.Helper()
	u := &model.User{
		Username: name,
		Type:     userType,
		Role:     model.RoleUser,
		GroupID:  groupID,
		Enabled:  true,
	}
	if err := store.CreateUser(context.Background(), u); err != nil {
		t.Fatalf("create user %s: %v", name, err)
	}
	return u.ID
}

// seedShowbackUsage 写入一条用量明细；countTowardQuota 显式落库。
func seedShowbackUsage(
	t *testing.T,
	store *model.Store,
	userID, groupID uint,
	cost int64,
	at time.Time,
	countTowardQuota bool,
) {
	t.Helper()
	entry := &model.LLMUsageLog{
		UserID:            userID,
		GroupID:           groupID,
		CostPlatformNanos: cost,
		CreatedAt:         at,
	}
	entry.SetCountTowardQuota(countTowardQuota)
	if err := store.InsertUsageLog(context.Background(), entry); err != nil {
		t.Fatalf("insert usage log: %v", err)
	}
}

// TestParseShowbackPeriod 覆盖空账期按业务时区当月解析、时区转换与严格格式校验。
func TestParseShowbackPeriod(t *testing.T) {
	now := time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)

	t.Run("empty period in UTC business timezone", func(t *testing.T) {
		setShowbackLocation(t, time.UTC)
		got, err := ParseShowbackPeriod("", now)
		if err != nil {
			t.Fatalf("ParseShowbackPeriod: %v", err)
		}
		if got.Label != "2026-12" {
			t.Fatalf("Label = %q, want 2026-12", got.Label)
		}
		wantStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		wantEnd := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
		if !got.Start.Equal(wantStart) || got.Start.Location() != time.UTC {
			t.Fatalf("Start = %v, want %v", got.Start, wantStart)
		}
		if !got.End.Equal(wantEnd) || got.End.Location() != time.UTC {
			t.Fatalf("End = %v, want %v", got.End, wantEnd)
		}
	})

	t.Run("empty period in Asia/Shanghai business timezone", func(t *testing.T) {
		loc, err := time.LoadLocation("Asia/Shanghai")
		if err != nil {
			t.Fatalf("load Asia/Shanghai: %v", err)
		}
		setShowbackLocation(t, loc)
		got, err := ParseShowbackPeriod("", now)
		if err != nil {
			t.Fatalf("ParseShowbackPeriod: %v", err)
		}
		if got.Label != "2026-12" {
			t.Fatalf("Label = %q, want 2026-12", got.Label)
		}
		wantStart := time.Date(2026, 11, 30, 16, 0, 0, 0, time.UTC)
		wantEnd := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
		if !got.Start.Equal(wantStart) {
			t.Fatalf("Start = %v, want %v", got.Start, wantStart)
		}
		if !got.End.Equal(wantEnd) {
			t.Fatalf("End = %v, want %v", got.End, wantEnd)
		}
	})

	t.Run("explicit period label and natural month end", func(t *testing.T) {
		setShowbackLocation(t, time.UTC)
		got, err := ParseShowbackPeriod("2026-02", now)
		if err != nil {
			t.Fatalf("ParseShowbackPeriod: %v", err)
		}
		if got.Label != "2026-02" {
			t.Fatalf("Label = %q, want 2026-02", got.Label)
		}
		wantStart := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
		wantEnd := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		if !got.Start.Equal(wantStart) || !got.End.Equal(wantEnd) {
			t.Fatalf("period = [%v, %v), want [%v, %v)", got.Start, got.End, wantStart, wantEnd)
		}
	})

	t.Run("invalid period formats", func(t *testing.T) {
		setShowbackLocation(t, time.UTC)
		for _, period := range []string{"2026-13", "202612", "bad", "2026-00", "2026-1", "2026-12-01"} {
			_, err := ParseShowbackPeriod(period, now)
			if err == nil || err.Error() != "period must be YYYY-MM" {
				t.Errorf("ParseShowbackPeriod(%q) error = %v, want period must be YYYY-MM", period, err)
			}
		}
	})
}

// TestBuildShowbackProjectsAndGroups 覆盖项目/组两张表的聚合、子树、未归属、排序与全量口径。
func TestBuildShowbackProjectsAndGroups(t *testing.T) {
	setShowbackLocation(t, time.UTC)
	store := newFinopsStore(t)
	ctx := context.Background()

	// 组树：g1(父) -> g2(子)；g3 为独立组；g0 无任何成本应被排除。
	seedShowbackGroup(t, store, "g0", 0)
	g1 := seedShowbackGroup(t, store, "g1", 0)
	g2 := seedShowbackGroup(t, store, "g2", g1.ID)
	g3 := seedShowbackGroup(t, store, "g3", 0)

	// 项目与普通用户。
	p1 := seedShowbackUser(t, store, "p1", model.UserTypeProject, 0)
	seedShowbackUser(t, store, "p2", model.UserTypeProject, 0)
	u1 := seedShowbackUser(t, store, "u1", model.UserTypeUser, 0)
	u2 := seedShowbackUser(t, store, "u2", model.UserTypeUser, g2.ID)
	u3 := seedShowbackUser(t, store, "u3", model.UserTypeUser, g3.ID)

	dec := func(day int) time.Time {
		return time.Date(2026, 12, day, 12, 0, 0, 0, time.UTC)
	}
	// p1：4e9 计配额 + 1e9 不计配额（group_id=999 未知组），合计 5e9。
	seedShowbackUsage(t, store, p1, 0, 4_000_000_000, dec(10), true)
	seedShowbackUsage(t, store, p1, 999, 1_000_000_000, dec(11), false)
	// 普通用户：u1 未分组，u2 直属 g2，u3 直属 g3。
	seedShowbackUsage(t, store, u1, 0, 7_000_000_000, dec(12), true)
	seedShowbackUsage(t, store, u2, g2.ID, 3_000_000_000, dec(13), true)
	seedShowbackUsage(t, store, u3, g3.ID, 2_000_000_000, dec(14), true)

	now := time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)
	p, err := ParseShowbackPeriod("2026-12", now)
	if err != nil {
		t.Fatalf("ParseShowbackPeriod: %v", err)
	}

	t.Run("project scope", func(t *testing.T) {
		report, err := BuildShowback(ctx, store, "project", p, now)
		if err != nil {
			t.Fatalf("BuildShowback: %v", err)
		}
		if report.Scope != "project" || report.Period != "2026-12" {
			t.Fatalf("report scope/period = %q/%q", report.Scope, report.Period)
		}
		if report.Currency != "CNY" {
			t.Fatalf("Currency = %q, want CNY", report.Currency)
		}
		if !report.GeneratedAt.Equal(now) {
			t.Fatalf("GeneratedAt = %v, want %v", report.GeneratedAt, now)
		}
		wantStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		wantEnd := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
		if !report.PeriodStart.Equal(wantStart) || !report.PeriodEnd.Equal(wantEnd) {
			t.Fatalf("period = [%v, %v), want [%v, %v)", report.PeriodStart, report.PeriodEnd, wantStart, wantEnd)
		}
		want := []ShowbackProjectRow{
			{ProjectID: p1, ProjectName: "p1", CostNanos: 5_000_000_000},
		}
		if !reflect.DeepEqual(report.Projects, want) {
			t.Fatalf("Projects = %+v, want %+v", report.Projects, want)
		}
		if report.Groups == nil || len(report.Groups) != 0 {
			t.Fatalf("Groups = %+v, want non-nil empty slice", report.Groups)
		}
	})

	t.Run("group scope", func(t *testing.T) {
		report, err := BuildShowback(ctx, store, "group", p, now)
		if err != nil {
			t.Fatalf("BuildShowback: %v", err)
		}
		if report.Scope != "group" || report.Period != "2026-12" {
			t.Fatalf("report scope/period = %q/%q", report.Scope, report.Period)
		}
		want := []ShowbackGroupRow{
			{GroupID: g1.ID, GroupName: "g1", ParentGroupID: 0, DirectCostNanos: 0, SubtreeCostNanos: 3_000_000_000},
			{GroupID: g2.ID, GroupName: "g2", ParentGroupID: g1.ID, DirectCostNanos: 3_000_000_000, SubtreeCostNanos: 3_000_000_000},
			{GroupID: g3.ID, GroupName: "g3", ParentGroupID: 0, DirectCostNanos: 2_000_000_000, SubtreeCostNanos: 2_000_000_000},
			{GroupID: 0, GroupName: "未归属", ParentGroupID: 0, DirectCostNanos: 12_000_000_000, SubtreeCostNanos: 12_000_000_000},
		}
		if !reflect.DeepEqual(report.Groups, want) {
			t.Fatalf("Groups = %+v, want %+v", report.Groups, want)
		}
		if report.Projects == nil || len(report.Projects) != 0 {
			t.Fatalf("Projects = %+v, want non-nil empty slice", report.Projects)
		}
	})
}

// TestBuildShowbackGroupPreorder 覆盖根与同级按 group_id 升序的先序遍历及子树汇总。
func TestBuildShowbackGroupPreorder(t *testing.T) {
	setShowbackLocation(t, time.UTC)
	store := newFinopsStore(t)
	ctx := context.Background()

	otherRoot := seedShowbackGroup(t, store, "other-root", 0)
	root := seedShowbackGroup(t, store, "root", 0)
	child1 := seedShowbackGroup(t, store, "child-1", root.ID)
	child2 := seedShowbackGroup(t, store, "child-2", root.ID)
	u := seedShowbackUser(t, store, "u", model.UserTypeUser, 0)
	at := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	seedShowbackUsage(t, store, u, otherRoot.ID, 4_000_000_000, at, true)
	seedShowbackUsage(t, store, u, root.ID, 1_000_000_000, at, true)
	seedShowbackUsage(t, store, u, child1.ID, 2_000_000_000, at, true)
	seedShowbackUsage(t, store, u, child2.ID, 3_000_000_000, at, true)

	now := time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)
	p, err := ParseShowbackPeriod("2026-12", now)
	if err != nil {
		t.Fatalf("ParseShowbackPeriod: %v", err)
	}
	report, err := BuildShowback(ctx, store, "group", p, now)
	if err != nil {
		t.Fatalf("BuildShowback: %v", err)
	}
	want := []ShowbackGroupRow{
		{GroupID: otherRoot.ID, GroupName: "other-root", ParentGroupID: 0, DirectCostNanos: 4_000_000_000, SubtreeCostNanos: 4_000_000_000},
		{GroupID: root.ID, GroupName: "root", ParentGroupID: 0, DirectCostNanos: 1_000_000_000, SubtreeCostNanos: 6_000_000_000},
		{GroupID: child1.ID, GroupName: "child-1", ParentGroupID: root.ID, DirectCostNanos: 2_000_000_000, SubtreeCostNanos: 2_000_000_000},
		{GroupID: child2.ID, GroupName: "child-2", ParentGroupID: root.ID, DirectCostNanos: 3_000_000_000, SubtreeCostNanos: 3_000_000_000},
	}
	if !reflect.DeepEqual(report.Groups, want) {
		t.Fatalf("Groups = %+v, want %+v", report.Groups, want)
	}
}

// TestBuildShowbackPeriodBoundaries 覆盖 [from, to) 半开区间与账期边界。
func TestBuildShowbackPeriodBoundaries(t *testing.T) {
	setShowbackLocation(t, time.UTC)
	store := newFinopsStore(t)
	ctx := context.Background()
	p1 := seedShowbackUser(t, store, "p1", model.UserTypeProject, 0)
	g1 := seedShowbackGroup(t, store, "g1", 0)
	seedShowbackUsage(t, store, p1, g1.ID, 1_000_000_000,
		time.Date(2026, 11, 30, 23, 59, 59, 0, time.UTC), true)
	seedShowbackUsage(t, store, p1, g1.ID, 2_000_000_000,
		time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), true)
	seedShowbackUsage(t, store, p1, g1.ID, 3_000_000_000,
		time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC), true)
	seedShowbackUsage(t, store, p1, g1.ID, 4_000_000_000,
		time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), true)

	now := time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)
	p, err := ParseShowbackPeriod("2026-12", now)
	if err != nil {
		t.Fatalf("ParseShowbackPeriod: %v", err)
	}
	projectReport, err := BuildShowback(ctx, store, "project", p, now)
	if err != nil {
		t.Fatalf("BuildShowback project: %v", err)
	}
	wantProjects := []ShowbackProjectRow{
		{ProjectID: p1, ProjectName: "p1", CostNanos: 5_000_000_000},
	}
	if !reflect.DeepEqual(projectReport.Projects, wantProjects) {
		t.Fatalf("Projects = %+v, want %+v", projectReport.Projects, wantProjects)
	}
	groupReport, err := BuildShowback(ctx, store, "group", p, now)
	if err != nil {
		t.Fatalf("BuildShowback group: %v", err)
	}
	wantGroups := []ShowbackGroupRow{
		{GroupID: g1.ID, GroupName: "g1", ParentGroupID: 0, DirectCostNanos: 5_000_000_000, SubtreeCostNanos: 5_000_000_000},
	}
	if !reflect.DeepEqual(groupReport.Groups, wantGroups) {
		t.Fatalf("Groups = %+v, want %+v", groupReport.Groups, wantGroups)
	}
}

// TestBuildShowbackEmptyAndInvalidScope 覆盖空结果的非 nil 切片与 scope 校验。
func TestBuildShowbackEmptyAndInvalidScope(t *testing.T) {
	setShowbackLocation(t, time.UTC)
	store := newFinopsStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)
	p, err := ParseShowbackPeriod("2026-12", now)
	if err != nil {
		t.Fatalf("ParseShowbackPeriod: %v", err)
	}
	for _, scope := range []string{"project", "group"} {
		report, err := BuildShowback(ctx, store, scope, p, now)
		if err != nil {
			t.Fatalf("BuildShowback(%s): %v", scope, err)
		}
		if report.Projects == nil || report.Groups == nil {
			t.Fatalf("%s: slices must be non-nil, Projects=%#v Groups=%#v", scope, report.Projects, report.Groups)
		}
		if len(report.Projects) != 0 || len(report.Groups) != 0 {
			t.Fatalf("%s: expected empty rows, got Projects=%#v Groups=%#v", scope, report.Projects, report.Groups)
		}
		if report.Currency != "CNY" {
			t.Fatalf("%s: Currency = %q, want CNY", scope, report.Currency)
		}
	}
	if _, err := BuildShowback(ctx, store, "team", p, now); err == nil || err.Error() != "scope must be project or group" {
		t.Fatalf("invalid scope error = %v, want scope must be project or group", err)
	}
}
