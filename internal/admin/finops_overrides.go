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

package admin

// 分组/项目级成本突增阈值覆盖的请求解析、合并、权限与审计辅助。
// 覆盖语义：请求未带字段 = 保持原值；显式 null = 清除覆盖（回退继承全局设置）；数值 = 写入覆盖。
// 作用域写入仅系统管理员可执行，非管理员带任一覆盖字段的更新请求一律 403。

import (
	"bytes"
	"encoding/json"
	"errors"

	"aigate/internal/model"
)

// finopsOverridePatch 描述本次更新请求中成本突增覆盖字段的变更意图。
type finopsOverridePatch struct {
	SetMultiplier bool
	Multiplier    *float64
	SetMinAmount  bool
	MinAmount     *int64
}

// hasFinOpsOverrideFields 报告更新请求是否包含任一成本突增覆盖字段（显式 null 也视为包含）。
func hasFinOpsOverrideFields(multRaw, minRaw json.RawMessage) bool {
	return len(bytes.TrimSpace(multRaw)) > 0 || len(bytes.TrimSpace(minRaw)) > 0
}

// parseFinOpsOverridePatch 解析成本突增覆盖字段：
// 未传（nil 或空白）表示不修改；"null" 表示清除；数值按全局设置同一文案校验取值范围。
// min_amount 必须为 JSON 整数，小数与非数字均返回整数文案。
func parseFinOpsOverridePatch(multRaw, minRaw json.RawMessage) (finopsOverridePatch, error) {
	var p finopsOverridePatch
	if raw := bytes.TrimSpace(multRaw); len(raw) > 0 {
		p.SetMultiplier = true
		if !bytes.Equal(raw, []byte("null")) {
			var v float64
			if err := json.Unmarshal(raw, &v); err != nil {
				return finopsOverridePatch{}, errors.New("cost_spike_multiplier must be a number")
			}
			if v < 1 || v > 1000 {
				return finopsOverridePatch{}, errors.New("cost_spike_multiplier must be between 1 and 1000")
			}
			p.Multiplier = &v
		}
	}
	if raw := bytes.TrimSpace(minRaw); len(raw) > 0 {
		p.SetMinAmount = true
		if !bytes.Equal(raw, []byte("null")) {
			var v int64
			if err := json.Unmarshal(raw, &v); err != nil {
				return finopsOverridePatch{}, errors.New("cost_spike_min_amount must be an integer")
			}
			if v < 0 {
				return finopsOverridePatch{}, errors.New("cost_spike_min_amount must not be negative")
			}
			p.MinAmount = &v
		}
	}
	return p, nil
}

// applyFinOpsOverridePatch 合并本次补丁与既有覆盖：未设置的字段保留 existing 对应值，
// 显式清除（Set=true 且指针为 nil）则置为 nil。
func applyFinOpsOverridePatch(existing *model.FinOpsAlertOverride, p finopsOverridePatch) (mult *float64, min *int64) {
	if existing != nil {
		mult = existing.SpikeMultiplier
		min = existing.SpikeMinAmount
	}
	if p.SetMultiplier {
		mult = p.Multiplier
	}
	if p.SetMinAmount {
		min = p.MinAmount
	}
	return mult, min
}

// finopsOverrideAuditChanges 按字段名输出覆盖值的前后差异；两侧相等（含均为 nil）时不记录。
func finopsOverrideAuditChanges(multBefore *float64, minBefore *int64, multAfter *float64, minAfter *int64) []auditChange {
	changes := make([]auditChange, 0, 2)
	if !sameFloatValue(multBefore, multAfter) {
		changes = append(changes, auditChange{
			Field:  "cost_spike_multiplier",
			Before: auditFloatValue(multBefore),
			After:  auditFloatValue(multAfter),
		})
	}
	if !sameInt64Value(minBefore, minAfter) {
		changes = append(changes, auditChange{
			Field:  "cost_spike_min_amount",
			Before: auditInt64Value(minBefore),
			After:  auditInt64Value(minAfter),
		})
	}
	return changes
}

// overrideMultiplier 取出覆盖行的倍率；无覆盖行（nil）返回 nil。
func overrideMultiplier(ov *model.FinOpsAlertOverride) *float64 {
	if ov == nil {
		return nil
	}
	return ov.SpikeMultiplier
}

// overrideMinAmount 取出覆盖行的最小金额；无覆盖行（nil）返回 nil。
func overrideMinAmount(ov *model.FinOpsAlertOverride) *int64 {
	if ov == nil {
		return nil
	}
	return ov.SpikeMinAmount
}

// overrideFor 从列表索引中取出指定对象的覆盖行；不存在时返回 nil（表示完全继承全局）。
func overrideFor(overrides map[uint]model.FinOpsAlertOverride, id uint) *model.FinOpsAlertOverride {
	ov, ok := overrides[id]
	if !ok {
		return nil
	}
	return &ov
}

// newFinOpsOverrideView 组装更新后的覆盖视图（仅用于响应与审计，不写库）。
func newFinOpsOverrideView(scopeType string, scopeID uint, mult *float64, min *int64) *model.FinOpsAlertOverride {
	return &model.FinOpsAlertOverride{
		ScopeType:       scopeType,
		ScopeID:         scopeID,
		SpikeMultiplier: mult,
		SpikeMinAmount:  min,
	}
}

// sameFloatValue 按值比较两个可空 float64。
func sameFloatValue(a, b *float64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// sameInt64Value 按值比较两个可空 int64。
func sameInt64Value(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// auditFloatValue 把可空 float64 转为审计值（nil 保留为 null）。
func auditFloatValue(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

// auditInt64Value 把可空 int64 转为审计值（nil 保留为 null）。
func auditInt64Value(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}
