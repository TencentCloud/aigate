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
	"errors"
	"fmt"
	"time"
)

// InsertUsageLogIdempotent 以 UsageID 为幂等键写入用量账本：
// 首次写入返回 (true,nil)；命中已有 UsageID 的唯一键冲突返回 (false,nil) 且不覆盖原行；
// UsageID 缺失/空串或其它数据库错误返回 error。重复写入不报错，事务内可安全继续后续写入。
func (s *Store) InsertUsageLogIdempotent(ctx context.Context, entry *LLMUsageLog) (bool, error) {
	if entry.UsageID == nil || *entry.UsageID == "" {
		return false, errors.New("insert usage log idempotent: usage_id must not be empty")
	}
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	if err := s.db.WithContext(ctx).Create(entry).Error; err != nil {
		if IsDuplicated(err) {
			return false, nil
		}
		return false, fmt.Errorf("insert usage log idempotent: %w", err)
	}
	return true, nil
}

// InsertUsageOutbox 写入一条 outbox 行；唯一键冲突包装后返回，调用方用 IsDuplicated 判定。
func (s *Store) InsertUsageOutbox(ctx context.Context, row *UsageOutbox) error {
	if err := s.db.WithContext(ctx).Create(row).Error; err != nil {
		return fmt.Errorf("insert usage outbox: %w", err)
	}
	return nil
}
