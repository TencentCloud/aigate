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

import (
	"context"
	"fmt"
	"time"
)

// 提额申请单状态。存储值为 pending / approved / rejected / withdrawn；
// expired 是读取时按当前业务月派生的状态，不落库。
const (
	QuotaRequestStatusPending   = "pending"
	QuotaRequestStatusApproved  = "approved"
	QuotaRequestStatusRejected  = "rejected"
	QuotaRequestStatusWithdrawn = "withdrawn"
	QuotaRequestStatusExpired   = "expired"
)

// QuotaRequest 月度额度追加申请单：为某个目标（用户或项目）在本业务月追加临时额度。
// 审批通过只改变申请单状态、不修改目标的配额规则，追加金额由配额解析在当月叠加。
// PendingKey 在 pending 时等于 Month、决定后置 NULL，配合唯一索引保证同目标同月至多一张待审批。
type QuotaRequest struct {
	ID              uint      `gorm:"primaryKey"`
	TargetUserID    uint      `gorm:"not null;index:idx_quota_requests_target_month,priority:1;uniqueIndex:uk_quota_requests_pending,priority:1"`
	RequesterUserID uint      `gorm:"not null"`
	Month           string    `gorm:"size:7;not null;index:idx_quota_requests_target_month,priority:2"`
	Unit            string    `gorm:"size:16;not null"`
	Amount          int64     `gorm:"not null"`
	Reason          string    `gorm:"size:500;not null"`
	Status          string    `gorm:"size:16;not null;default:'pending'"`
	PendingKey      *string   `gorm:"size:7;uniqueIndex:uk_quota_requests_pending,priority:2"`
	RoutedGroupID   uint      `gorm:"not null;default:0;index:idx_quota_requests_routed_group"`
	ApproverUserID  uint      `gorm:"not null;default:0"`
	ApproverNote    string    `gorm:"size:500;not null;default:''"`
	CreatedAt       time.Time `gorm:"not null"`
	UpdatedAt       time.Time `gorm:"not null"`
	DecidedAt       *time.Time
}

// TableName 显式指定表名（与 sql/init.sql 一致）。
func (QuotaRequest) TableName() string { return "quota_requests" }

// EffectiveStatus 返回申请单对当前业务月的派生状态：pending 且申请月份早于当前业务月时为
// expired（读取时派生、不落库），其他状态（含已决定的申请单）原样返回。
func (q *QuotaRequest) EffectiveStatus(currentMonth string) string {
	if q.Status == QuotaRequestStatusPending && q.Month < currentMonth {
		return QuotaRequestStatusExpired
	}
	return q.Status
}

// CreateQuotaRequest 创建提额申请单。同目标同月已有 pending 时命中唯一键冲突，
// 返回的错误可由 IsDuplicated 判定（调用方映射 409）。
func (s *Store) CreateQuotaRequest(ctx context.Context, req *QuotaRequest) error {
	if err := s.db.WithContext(ctx).Create(req).Error; err != nil {
		return fmt.Errorf("create quota request: %w", err)
	}
	return nil
}

// GetQuotaRequestByID 按 ID 查询提额申请单。
func (s *Store) GetQuotaRequestByID(ctx context.Context, id uint) (*QuotaRequest, error) {
	var req QuotaRequest
	if err := s.db.WithContext(ctx).First(&req, id).Error; err != nil {
		return nil, err
	}
	return &req, nil
}

// ListQuotaRequestsByTarget 列出某个目标的全部提额申请单（最新在前）。
func (s *Store) ListQuotaRequestsByTarget(ctx context.Context, targetUserID uint) ([]QuotaRequest, error) {
	reqs := []QuotaRequest{}
	if err := s.db.WithContext(ctx).
		Where("target_user_id = ?", targetUserID).
		Order("created_at DESC, id DESC").
		Find(&reqs).Error; err != nil {
		return nil, fmt.Errorf("list quota requests by target: %w", err)
	}
	return reqs, nil
}

// ListAllQuotaRequests 列出全部提额申请单（最新在前），供系统管理员查看。
func (s *Store) ListAllQuotaRequests(ctx context.Context) ([]QuotaRequest, error) {
	reqs := []QuotaRequest{}
	if err := s.db.WithContext(ctx).
		Order("created_at DESC, id DESC").
		Find(&reqs).Error; err != nil {
		return nil, fmt.Errorf("list all quota requests: %w", err)
	}
	return reqs, nil
}

// ListQuotaRequestsByRoutedGroups 列出路由到指定分组集合的提额申请单（最新在前）。
// 空 groupIDs 直接返回空切片（避免生成空的 IN 条件）。
func (s *Store) ListQuotaRequestsByRoutedGroups(ctx context.Context, groupIDs []uint) ([]QuotaRequest, error) {
	if len(groupIDs) == 0 {
		return []QuotaRequest{}, nil
	}
	reqs := []QuotaRequest{}
	if err := s.db.WithContext(ctx).
		Where("routed_group_id IN ?", groupIDs).
		Order("created_at DESC, id DESC").
		Find(&reqs).Error; err != nil {
		return nil, fmt.Errorf("list quota requests by routed groups: %w", err)
	}
	return reqs, nil
}

// SumApprovedQuotaRequestAmount 汇总目标在指定业务月、指定单位下所有已通过申请的追加金额
// （仅统计 status=approved；pending/rejected/withdrawn/expired 不计入）。
func (s *Store) SumApprovedQuotaRequestAmount(ctx context.Context, targetUserID uint, month, unit string) (int64, error) {
	var total int64
	if err := s.db.WithContext(ctx).Model(&QuotaRequest{}).
		Where("target_user_id = ? AND month = ? AND unit = ? AND status = ?",
			targetUserID, month, unit, QuotaRequestStatusApproved).
		Select("COALESCE(SUM(amount), 0)").
		Scan(&total).Error; err != nil {
		return 0, fmt.Errorf("sum approved quota requests: %w", err)
	}
	return total, nil
}

// decideQuotaRequest 把 pending 申请单条件更新为已决定状态（approved / rejected）：
// 仅当当前状态仍为 pending 时生效，写入审批人、备注与决定时间，并置空 pending_key
// 释放「同目标同月唯一待审批」。返回是否有行受影响；0 行表示已被其他请求抢先决定。
func (s *Store) decideQuotaRequest(ctx context.Context, id, approverID uint, status, note string, decidedAt time.Time) (bool, error) {
	res := s.db.WithContext(ctx).Model(&QuotaRequest{}).
		Where("id = ? AND status = ?", id, QuotaRequestStatusPending).
		Updates(map[string]any{
			"status":           status,
			"approver_user_id": approverID,
			"approver_note":    note,
			"decided_at":       decidedAt,
			"pending_key":      nil,
			"updated_at":       decidedAt,
		})
	if res.Error != nil {
		return false, fmt.Errorf("decide quota request: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

// ApproveQuotaRequest 同意 pending 申请单（全额）。返回 false 表示申请单已不是 pending。
func (s *Store) ApproveQuotaRequest(ctx context.Context, id, approverID uint, note string, decidedAt time.Time) (bool, error) {
	ok, err := s.decideQuotaRequest(ctx, id, approverID, QuotaRequestStatusApproved, note, decidedAt)
	if err != nil {
		return false, fmt.Errorf("approve quota request: %w", err)
	}
	return ok, nil
}

// RejectQuotaRequest 拒绝 pending 申请单。返回 false 表示申请单已不是 pending。
func (s *Store) RejectQuotaRequest(ctx context.Context, id, approverID uint, note string, decidedAt time.Time) (bool, error) {
	ok, err := s.decideQuotaRequest(ctx, id, approverID, QuotaRequestStatusRejected, note, decidedAt)
	if err != nil {
		return false, fmt.Errorf("reject quota request: %w", err)
	}
	return ok, nil
}

// WithdrawQuotaRequest 撤回 pending 申请单：写 status=withdrawn 并置空 pending_key，
// 不写审批人与决定时间。返回 false 表示申请单已不是 pending。
func (s *Store) WithdrawQuotaRequest(ctx context.Context, id uint) (bool, error) {
	res := s.db.WithContext(ctx).Model(&QuotaRequest{}).
		Where("id = ? AND status = ?", id, QuotaRequestStatusPending).
		Updates(map[string]any{
			"status":      QuotaRequestStatusWithdrawn,
			"pending_key": nil,
			"updated_at":  time.Now(),
		})
	if res.Error != nil {
		return false, fmt.Errorf("withdraw quota request: %w", res.Error)
	}
	return res.RowsAffected > 0, nil
}

// QuotaRequestApproverGroup 返回目标分组链（叶→根）上最近一个绑定了「可用 group_admin」的分组 ID，
// 作为该申请单的默认审批人分组；返回 0 表示没有可用分组（仅系统管理员审批）。
// 可用 = 用户存在、已启用、当前 role == group_admin、且不是申请人本人。
func (s *Store) QuotaRequestApproverGroup(ctx context.Context, targetGroupID, requesterID uint) (uint, error) {
	if targetGroupID == 0 {
		return 0, nil
	}
	tree, err := s.LoadGroupTree(ctx)
	if err != nil {
		return 0, err
	}
	chain := tree.ChainFromRoot(targetGroupID)
	// ChainFromRoot 返回根→叶，这里按叶→根由近及远查找。
	for i := len(chain) - 1; i >= 0; i-- {
		adminIDs, err := s.ListGroupAdminUserIDs(ctx, chain[i].ID)
		if err != nil {
			return 0, err
		}
		for _, adminID := range adminIDs {
			if adminID == requesterID {
				continue
			}
			user, err := s.GetUserByID(ctx, adminID)
			if err != nil {
				if IsNotFound(err) {
					continue
				}
				return 0, err
			}
			if user.Enabled && user.Role == RoleGroupAdmin {
				return chain[i].ID, nil
			}
		}
	}
	return 0, nil
}
