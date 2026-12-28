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

// Package providercatalog 提供编译进二进制的内置供应商与模型目录。
//
// 职责与边界：只读、无状态的目录数据，供管理面只读接口与 CLI 消费；不访问数据库、
// 不发起外部请求。快照文件由 scripts/generate_provider_catalog.py 生成后嵌入。
package providercatalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sync"
)

// Catalog 是内置目录的顶层结构：版本号 + 供应商列表。
type Catalog struct {
	Version   string     `json:"version"`
	Providers []Provider `json:"providers"`
}

// Provider 描述一个内置供应商：元数据、默认协议与模型清单。
type Provider struct {
	Key        string   `json:"key"`
	Name       string   `json:"name"`
	DefaultURL string   `json:"default_url"`
	Protocols  []string `json:"protocols"`
	Models     []Model  `json:"models"`
}

// Model 描述一个内置模型：能力元数据与可选的参考价格。
type Model struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Protocols       []string `json:"protocols"`
	ContextWindow   int      `json:"context_window"`
	MaxOutputTokens int      `json:"max_output_tokens"`
	SupportsImage   bool     `json:"supports_image"`
	EffortLevels    []string `json:"effort_levels"`
	Pricing         *Pricing `json:"pricing,omitempty"`
}

// Pricing 是每百万 token 的参考价格（USD 或 CNY 十进制字符串，缺失字段为空串）。
//
// 四个基础字段表示平时价（无峰谷时为常规价，有峰谷时为波谷/空闲价，有上下文分档时为首档价）。
// Rates 保存峰时价与上下文分档覆盖，其中 period 为 "peak" 的费率对应 PeakHours 描述的高峰时段；
// period 为空串的费率表示按 context_min_tokens 生效的普通分档。缺失字段为空串表示没有参考价。
// 有 peak 费率时必须同时存在 PeakHours，反之亦然。
type Pricing struct {
	Currency             string        `json:"currency"`
	InputPerMillion      string        `json:"input_per_million"`
	OutputPerMillion     string        `json:"output_per_million"`
	CacheReadPerMillion  string        `json:"cache_read_per_million"`
	CacheWritePerMillion string        `json:"cache_write_per_million"`
	PeakHours            *PeakHours    `json:"peak_hours,omitempty"`
	Rates                []PricingRate `json:"rates,omitempty"`
}

// PeakHours 是参考价中的峰谷时段配置，结构与价目快照的 peak_hours 一致。
type PeakHours struct {
	Timezone string       `json:"timezone"`
	Windows  []PeakWindow `json:"windows"`
}

// PeakWindow 是一个高峰时段窗口：workdays=true 时按工作日判定，否则按 days 中的星期（0=周日）。
type PeakWindow struct {
	Days     []int  `json:"days,omitempty"`
	Workdays bool   `json:"workdays,omitempty"`
	Start    string `json:"start"`
	End      string `json:"end"`
}

// PricingRate 是一行扩展参考费率：按组件、时段与上下文最小 token 档位覆盖基础价。
// Component 为 input/output/cache_read/cache_write，period 为 "" 或 "peak"。
type PricingRate struct {
	Component        string `json:"component"`
	Period           string `json:"period"`
	ContextMinTokens int64  `json:"context_min_tokens"`
	AmountPerMillion string `json:"amount_per_million"`
}

//go:embed data/providers.json
var raw []byte

// load 只解析一次嵌入快照；解析失败直接 panic（目录损坏属于构建缺陷，不应带病运行）。
var load = sync.OnceValue(func() *Catalog {
	var catalog Catalog
	if err := json.Unmarshal(raw, &catalog); err != nil {
		panic(fmt.Sprintf("providercatalog: 解析嵌入目录失败: %v", err))
	}
	return &catalog
})

// Get 返回嵌入的内置目录。返回的指针与内容在进程内共享只读，调用方不得修改。
func Get() *Catalog {
	return load()
}
