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

package dto

import (
	"context"
	"fmt"
	"time"

	"aigate/internal/model"
)

// QuotaRequest 是提额申请单的对外表示（管理面审批与用户面申请共用同一结构）。
// 名称字段取对应用户行的 username（项目名称同样存于 username）；引用的用户/分组
// 已被删除时名称回退为空串，ID 保留。Status 取读取时按当前业务月派生的状态。
type QuotaRequest struct {
	ID              uint       `json:"id"`
	TargetUserID    uint       `json:"target_user_id"`
	TargetType      string     `json:"target_type"`
	TargetName      string     `json:"target_name"`
	RequesterUserID uint       `json:"requester_user_id"`
	RequesterName   string     `json:"requester_name"`
	Month           string     `json:"month"`
	Unit            string     `json:"unit"`
	Amount          int64      `json:"amount"`
	Reason          string     `json:"reason"`
	Status          string     `json:"status"`
	RoutedGroupID   uint       `json:"routed_group_id"`
	RoutedGroupName string     `json:"routed_group_name"`
	ApproverUserID  uint       `json:"approver_user_id"`
	ApproverName    string     `json:"approver_name"`
	ApproverNote    string     `json:"approver_note"`
	CreatedAt       time.Time  `json:"created_at"`
	DecidedAt       *time.Time `json:"decided_at"`
}

// BuildQuotaRequest 组装单条提额申请单的对外表示；currentMonth 为当前业务月键（YYYY-MM），
// 用于把跨月的 pending 派生为 expired。名称查询失败（非 not-found）返回错误。
func BuildQuotaRequest(
	ctx context.Context,
	store *model.Store,
	req *model.QuotaRequest,
	currentMonth string,
) (QuotaRequest, error) {
	return buildQuotaRequest(ctx, newQuotaRequestLookups(store), req, currentMonth)
}

// BuildQuotaRequests 批量组装提额申请单对外表示；空输入返回非 nil 空切片。
// 同一批次内复用名称查询结果，避免按条重复读取用户与分组。
func BuildQuotaRequests(
	ctx context.Context,
	store *model.Store,
	reqs []model.QuotaRequest,
	currentMonth string,
) ([]QuotaRequest, error) {
	out := make([]QuotaRequest, 0, len(reqs))
	lookups := newQuotaRequestLookups(store)
	for i := range reqs {
		row, err := buildQuotaRequest(ctx, lookups, &reqs[i], currentMonth)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, nil
}

// quotaRequestUser 是名称查找缓存的用户视图：username 与目标类型（user / project）。
type quotaRequestUser struct {
	name string
	typ  string
}

// quotaRequestLookups 缓存组装名称字段所需的用户与分组查询；查询不到（已删除）记为空值。
type quotaRequestLookups struct {
	store  *model.Store
	users  map[uint]quotaRequestUser
	groups map[uint]string
}

// newQuotaRequestLookups 创建一次组装过程使用的名称查找缓存。
func newQuotaRequestLookups(store *model.Store) *quotaRequestLookups {
	return &quotaRequestLookups{
		store:  store,
		users:  map[uint]quotaRequestUser{},
		groups: map[uint]string{},
	}
}

// user 取用户行的 username 与 type；id 为 0 或用户已删除时返回空值，其它 DB 错误返回。
func (l *quotaRequestLookups) user(ctx context.Context, id uint) (quotaRequestUser, error) {
	if id == 0 {
		return quotaRequestUser{}, nil
	}
	if cached, ok := l.users[id]; ok {
		return cached, nil
	}
	u, err := l.store.GetUserByID(ctx, id)
	if err != nil {
		if model.IsNotFound(err) {
			l.users[id] = quotaRequestUser{}
			return quotaRequestUser{}, nil
		}
		return quotaRequestUser{}, fmt.Errorf("get user %d: %w", id, err)
	}
	out := quotaRequestUser{name: u.Username, typ: u.Type}
	l.users[id] = out
	return out, nil
}

// groupName 取分组名称；id 为 0 或分组已删除时返回空串，其它 DB 错误返回。
func (l *quotaRequestLookups) groupName(ctx context.Context, id uint) (string, error) {
	if id == 0 {
		return "", nil
	}
	if cached, ok := l.groups[id]; ok {
		return cached, nil
	}
	g, err := l.store.GetGroup(ctx, id)
	if err != nil {
		if model.IsNotFound(err) {
			l.groups[id] = ""
			return "", nil
		}
		return "", fmt.Errorf("get group %d: %w", id, err)
	}
	l.groups[id] = g.Name
	return g.Name, nil
}

// buildQuotaRequest 按共享的名称查找缓存组装单条申请单对外表示。
func buildQuotaRequest(
	ctx context.Context,
	lookups *quotaRequestLookups,
	req *model.QuotaRequest,
	currentMonth string,
) (QuotaRequest, error) {
	target, err := lookups.user(ctx, req.TargetUserID)
	if err != nil {
		return QuotaRequest{}, err
	}
	requester, err := lookups.user(ctx, req.RequesterUserID)
	if err != nil {
		return QuotaRequest{}, err
	}
	approver, err := lookups.user(ctx, req.ApproverUserID)
	if err != nil {
		return QuotaRequest{}, err
	}
	routedGroupName, err := lookups.groupName(ctx, req.RoutedGroupID)
	if err != nil {
		return QuotaRequest{}, err
	}
	return QuotaRequest{
		ID:              req.ID,
		TargetUserID:    req.TargetUserID,
		TargetType:      target.typ,
		TargetName:      target.name,
		RequesterUserID: req.RequesterUserID,
		RequesterName:   requester.name,
		Month:           req.Month,
		Unit:            req.Unit,
		Amount:          req.Amount,
		Reason:          req.Reason,
		Status:          req.EffectiveStatus(currentMonth),
		RoutedGroupID:   req.RoutedGroupID,
		RoutedGroupName: routedGroupName,
		ApproverUserID:  req.ApproverUserID,
		ApproverName:    approver.name,
		ApproverNote:    req.ApproverNote,
		CreatedAt:       req.CreatedAt,
		DecidedAt:       req.DecidedAt,
	}, nil
}
