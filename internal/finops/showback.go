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
	"errors"
	"fmt"
	"regexp"
	"sort"
	"time"

	"aigate/internal/model"
)

const (
	showbackScopeProject     = "project"
	showbackScopeGroup       = "group"
	showbackUnknownGroupName = "未归属"
	showbackPeriodLayout     = "2006-01"
)

var (
	showbackPeriodPattern = regexp.MustCompile(`^\d{4}-(0[1-9]|1[0-2])$`)
	errShowbackScope      = errors.New("scope must be project or group")
	errShowbackPeriod     = errors.New("period must be YYYY-MM")
)

// ShowbackPeriod 描述一个 showback 账期：业务时区自然月窗口（转 UTC 后存储）。
type ShowbackPeriod struct {
	Label string
	Start time.Time
	End   time.Time
}

// ShowbackProjectRow 是项目维度 showback 行。
type ShowbackProjectRow struct {
	ProjectID   uint
	ProjectName string
	CostNanos   int64
}

// ShowbackGroupRow 是分组维度 showback 行：直属成本与含后代子树的汇总成本。
type ShowbackGroupRow struct {
	GroupID          uint
	GroupName        string
	ParentGroupID    uint
	DirectCostNanos  int64
	SubtreeCostNanos int64
}

// ShowbackReport 是月度 showback 报告：按 scope 填充 Projects 或 Groups，两者始终非 nil。
type ShowbackReport struct {
	Scope       string
	Period      string
	PeriodStart time.Time
	PeriodEnd   time.Time
	GeneratedAt time.Time
	Currency    string
	Projects    []ShowbackProjectRow
	Groups      []ShowbackGroupRow
}

// ParseShowbackPeriod 解析账期参数：空串取 now 所在业务月，否则必须为 YYYY-MM；
// 返回的 Start/End 为业务时区该自然月 [Start, End) 转换到 UTC 的时刻。
func ParseShowbackPeriod(period string, now time.Time) (ShowbackPeriod, error) {
	loc := model.BusinessLocation()
	var year int
	var month time.Month
	if period == "" {
		y, m, _ := now.In(loc).Date()
		year, month = y, m
	} else {
		if !showbackPeriodPattern.MatchString(period) {
			return ShowbackPeriod{}, errShowbackPeriod
		}
		parsed, err := time.Parse(showbackPeriodLayout, period)
		if err != nil {
			return ShowbackPeriod{}, errShowbackPeriod
		}
		year, month = parsed.Year(), parsed.Month()
	}
	start := time.Date(year, month, 1, 0, 0, 0, 0, loc)
	end := time.Date(year, month+1, 1, 0, 0, 0, 0, loc)
	return ShowbackPeriod{
		Label: fmt.Sprintf("%04d-%02d", year, int(month)),
		Start: start.UTC(),
		End:   end.UTC(),
	}, nil
}

// BuildShowback 按 scope 构建指定账期的 showback 报告：
// project 输出成本非零的当前项目（按 project_id 升序）；group 输出先序组树中含直属或子树
// 成本的非零活跃分组，并把 0/未知分组成本汇总为最后的「未归属」行（仅非零时）。
func BuildShowback(
	ctx context.Context,
	store *model.Store,
	scope string,
	period ShowbackPeriod,
	now time.Time,
) (*ShowbackReport, error) {
	if scope != showbackScopeProject && scope != showbackScopeGroup {
		return nil, errShowbackScope
	}
	settings, err := store.GetSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("get settings: %w", err)
	}
	report := &ShowbackReport{
		Scope:       scope,
		Period:      period.Label,
		PeriodStart: period.Start,
		PeriodEnd:   period.End,
		GeneratedAt: now,
		Currency:    settings.PlatformCurrency,
		Projects:    make([]ShowbackProjectRow, 0),
		Groups:      make([]ShowbackGroupRow, 0),
	}
	switch scope {
	case showbackScopeProject:
		projects, err := store.ListUsersByType(ctx, model.UserTypeProject)
		if err != nil {
			return nil, fmt.Errorf("list projects: %w", err)
		}
		costs, err := store.AggregateUsageCostByUser(ctx, period.Start, period.End, false)
		if err != nil {
			return nil, fmt.Errorf("aggregate usage cost by user: %w", err)
		}
		sort.Slice(projects, func(i, j int) bool { return projects[i].ID < projects[j].ID })
		for i := range projects {
			cost := costs[projects[i].ID]
			if cost == 0 {
				continue
			}
			report.Projects = append(report.Projects, ShowbackProjectRow{
				ProjectID:   projects[i].ID,
				ProjectName: projects[i].Username,
				CostNanos:   cost,
			})
		}
	case showbackScopeGroup:
		groups, err := store.ListGroups(ctx)
		if err != nil {
			return nil, fmt.Errorf("list groups: %w", err)
		}
		costs, err := store.AggregateUsageCostByGroup(ctx, period.Start, period.End, false)
		if err != nil {
			return nil, fmt.Errorf("aggregate usage cost by group: %w", err)
		}
		report.Groups = buildShowbackGroupRows(groups, costs)
	}
	return report, nil
}

// buildShowbackGroupRows 生成分组维度行：先序输出（根与同级按 group_id 升序，悬空父按根，
// 环兜底为根），最后在未归属成本非零时追加 group_id=0 的汇总行。
func buildShowbackGroupRows(groups []model.Group, costs map[uint]int64) []ShowbackGroupRow {
	rows := make([]ShowbackGroupRow, 0)
	active := make(map[uint]model.Group, len(groups))
	for i := range groups {
		active[groups[i].ID] = groups[i]
	}

	children := make(map[uint][]uint, len(groups))
	roots := make([]uint, 0)
	for i := range groups {
		g := groups[i]
		if g.ParentGroupID != 0 {
			if _, ok := active[g.ParentGroupID]; ok {
				children[g.ParentGroupID] = append(children[g.ParentGroupID], g.ID)
				continue
			}
		}
		roots = append(roots, g.ID)
	}
	for parentID := range children {
		ids := children[parentID]
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i] < roots[j] })

	ordered := make([]uint, 0, len(groups))
	visited := make(map[uint]struct{}, len(groups))
	var walk func(id uint)
	walk = func(id uint) {
		if _, seen := visited[id]; seen {
			return
		}
		visited[id] = struct{}{}
		ordered = append(ordered, id)
		for _, childID := range children[id] {
			walk(childID)
		}
	}
	for _, rootID := range roots {
		walk(rootID)
	}
	if len(ordered) < len(groups) {
		// 数据异常成环时兜底：未访问的活跃组按 ID 升序补为根，避免漏行或死循环。
		rest := make([]uint, 0, len(groups)-len(ordered))
		for i := range groups {
			if _, ok := visited[groups[i].ID]; !ok {
				rest = append(rest, groups[i].ID)
			}
		}
		sort.Slice(rest, func(i, j int) bool { return rest[i] < rest[j] })
		for _, id := range rest {
			walk(id)
		}
	}

	var unknown int64
	for id, cost := range costs {
		if id == 0 {
			unknown += cost
			continue
		}
		if _, ok := active[id]; !ok {
			unknown += cost
		}
	}

	tree := model.NewGroupTree(groups)
	for _, id := range ordered {
		g := active[id]
		direct := costs[id]
		var subtree int64
		for _, subID := range tree.SubtreeIDs(id) {
			subtree += costs[subID]
		}
		if direct == 0 && subtree == 0 {
			continue
		}
		rows = append(rows, ShowbackGroupRow{
			GroupID:          g.ID,
			GroupName:        g.Name,
			ParentGroupID:    g.ParentGroupID,
			DirectCostNanos:  direct,
			SubtreeCostNanos: subtree,
		})
	}
	if unknown != 0 {
		rows = append(rows, ShowbackGroupRow{
			GroupID:          0,
			GroupName:        showbackUnknownGroupName,
			ParentGroupID:    0,
			DirectCostNanos:  unknown,
			SubtreeCostNanos: unknown,
		})
	}
	return rows
}
