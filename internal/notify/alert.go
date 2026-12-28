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

package notify

import (
	"context"
	"fmt"

	"aigate/internal/event"
	"aigate/internal/model"
)

// NotifyAlert 把阈值告警事件转成站内通知并投递给管理员；未知事件类型直接忽略并返回 nil。
func (s *Service) NotifyAlert(ctx context.Context, eventType string, data map[string]any) error {
	item, ok := alertItem(eventType, data)
	if !ok {
		return nil
	}
	return s.Send(ctx, item, Target{Roles: []string{model.RoleAdmin}})
}

// alertItem 按事件类型组装告警通知内容，只读 data；未知事件类型返回 ok=false。
func alertItem(eventType string, data map[string]any) (Item, bool) {
	switch eventType {
	case event.TypeAlertTriggered:
		if item, ok := costAlertItem(eventType, alertString(data, "kind"), data); ok {
			return item, true
		}
		rule := alertString(data, "rule")
		kind := alertString(data, "kind")
		window := alertString(data, "window")
		modelDisplay := alertString(data, "model")
		if modelDisplay == "" {
			modelDisplay = "全部模型"
		}
		value := alertFloat(data, "value")
		threshold := alertFloat(data, "threshold")
		return Item{
			Type:  eventType,
			Title: fmt.Sprintf("告警触发：%s", rule),
			Body: fmt.Sprintf("规则 %s（%s）命中：当前值 %s，阈值 %s，窗口 %s，模型：%s",
				rule, kind, formatAlertValue(kind, value), formatAlertValue(kind, threshold), window, modelDisplay),
		}, true
	case event.TypeAlertResolved:
		if item, ok := costAlertItem(eventType, alertString(data, "kind"), data); ok {
			return item, true
		}
		rule := alertString(data, "rule")
		kind := alertString(data, "kind")
		window := alertString(data, "window")
		triggeredAt := alertString(data, "triggered_at")
		return Item{
			Type:  eventType,
			Title: fmt.Sprintf("告警恢复：%s", rule),
			Body:  fmt.Sprintf("规则 %s（%s）已恢复；触发时间：%s，窗口：%s", rule, kind, triggeredAt, window),
		}, true
	default:
		return Item{}, false
	}
}

// costAlertItem 为成本燃烧率与成本突增告警组装通知内容；非成本 kind 返回 ok=false 交回旧文案分支。
func costAlertItem(eventType, kind string, data map[string]any) (Item, bool) {
	label := scopeLabel(alertString(data, "scope_type"))
	scopeName := alertString(data, "scope_name")
	rule := alertString(data, "rule")
	currency := alertString(data, "currency")
	triggeredAt := alertString(data, "triggered_at")
	switch kind {
	case "cost_burn_rate":
		window := alertString(data, "window")
		windowStart := alertString(data, "window_start")
		windowEnd := alertString(data, "window_end")
		if eventType == event.TypeAlertResolved {
			return Item{
				Type:  eventType,
				Title: fmt.Sprintf("成本燃烧率告警恢复：%s %s", label, scopeName),
				Body: fmt.Sprintf("%s %s 的规则 %s 已恢复；触发时间：%s，窗口：%s %s ~ %s",
					label, scopeName, rule, triggeredAt, window, windowStart, windowEnd),
			}, true
		}
		return Item{
			Type:  eventType,
			Title: fmt.Sprintf("成本燃烧率告警：%s %s", label, scopeName),
			Body: fmt.Sprintf("规则 %s：预计期末花费 %s，阈值 %s（%g%% 预算），当前已花 %s，窗口 %s %s ~ %s",
				rule,
				formatCostAmount(alertFloat(data, "value"), currency),
				formatCostAmount(alertFloat(data, "threshold"), currency),
				alertFloat(data, "threshold_percent"),
				formatCostAmount(alertFloat(data, "spent"), currency),
				window, windowStart, windowEnd),
		}, true
	case "cost_spike":
		metricDate := alertString(data, "metric_date")
		if eventType == event.TypeAlertResolved {
			return Item{
				Type:  eventType,
				Title: fmt.Sprintf("成本突增告警恢复：%s %s", label, scopeName),
				Body: fmt.Sprintf("%s %s 的规则 %s 已恢复；触发时间：%s，日期：%s",
					label, scopeName, rule, triggeredAt, metricDate),
			}, true
		}
		return Item{
			Type:  eventType,
			Title: fmt.Sprintf("成本突增告警：%s %s", label, scopeName),
			Body: fmt.Sprintf("规则 %s：日期 %s 花费 %s，基线（前 7 天日均）%s，倍率 %g，最小金额 %s",
				rule, metricDate,
				formatCostAmount(alertFloat(data, "value"), currency),
				formatCostAmount(alertFloat(data, "baseline"), currency),
				alertFloat(data, "multiplier"),
				appendCostCurrency(fmt.Sprintf("%g", alertFloat(data, "min_amount")), currency)),
		}, true
	default:
		return Item{}, false
	}
}

// scopeLabel 把成本告警的作用域类型映射为展示文案；未知类型原样返回。
func scopeLabel(scopeType string) string {
	switch scopeType {
	case "group":
		return "分组"
	case "project":
		return "项目"
	default:
		return scopeType
	}
}

// appendCostCurrency 在金额后追加币种；币种为空时只返回金额。
func appendCostCurrency(amount, currency string) string {
	if currency == "" {
		return amount
	}
	return amount + " " + currency
}

// formatCostAmount 把成本金额格式化为两位小数并附带币种；币种为空时只保留金额。
func formatCostAmount(v float64, currency string) string {
	return appendCostCurrency(fmt.Sprintf("%.2f", v), currency)
}

// alertString 读取字符串字段；缺字段或类型不符返回空串。
func alertString(data map[string]any, key string) string {
	v, _ := data[key].(string)
	return v
}

// alertFloat 读取数值字段；缺字段或类型不符返回 0。
// JSON 解码得到 float64，进程内载荷可能直接是 int/int64，故一并兼容。
func alertFloat(data map[string]any, key string) float64 {
	switch v := data[key].(type) {
	case float64:
		return v
	case int:
		return float64(v)
	case int64:
		return float64(v)
	default:
		return 0
	}
}

// formatAlertValue 按规则类型格式化实测值/阈值：比例类转百分比，延迟类带秒，其余用 %g。
func formatAlertValue(kind string, v float64) string {
	switch kind {
	case "error_rate", "upstream_failure_rate":
		return fmt.Sprintf("%.2f%%", v*100)
	case "latency", "slow_request":
		return fmt.Sprintf("%.2f 秒", v)
	default:
		return fmt.Sprintf("%g", v)
	}
}
