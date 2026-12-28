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

package metrics_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"aigate/internal/metrics"
)

// rulesJSON 把单条规则包成配置对象，便于逐条构造非法用例。
func rulesJSON(rule string) string { return `{"rules":[` + rule + `]}` }

const validRule = `{"name":"r","kind":"error_rate","threshold":0.2,"window":"5m","min_samples":3,"cooldown":"1m"}`

func TestDefaultRules(t *testing.T) {
	want := []metrics.Rule{
		{Name: metrics.KindErrorRate, Kind: metrics.KindErrorRate, Threshold: 0.05, Window: 5 * time.Minute, MinSamples: 20, Cooldown: 10 * time.Minute},
		{Name: metrics.KindLatency, Kind: metrics.KindLatency, Threshold: 10, Window: 5 * time.Minute, MinSamples: 20, Cooldown: 10 * time.Minute},
		{Name: metrics.KindUpstreamFailureRate, Kind: metrics.KindUpstreamFailureRate, Threshold: 0.10, Window: 5 * time.Minute, MinSamples: 20, Cooldown: 10 * time.Minute},
		{Name: metrics.KindSlowRequest, Kind: metrics.KindSlowRequest, Threshold: 30, Cooldown: 5 * time.Minute},
	}
	got := metrics.DefaultRules()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("DefaultRules() = %+v, want %+v", got, want)
	}
	// 每次调用返回独立副本，评估器改动不应污染后续加载。
	got[0].Threshold = 0.9
	if metrics.DefaultRules()[0].Threshold != 0.05 {
		t.Fatal("DefaultRules 返回了共享底层数组")
	}
}

// TestAlertRulesExampleMatchesDefaults 保证可直接照抄的示例文件能加载为 4 条默认规则。
func TestAlertRulesExampleMatchesDefaults(t *testing.T) {
	got, err := metrics.LoadRules("", filepath.Join("..", "..", "docs", "alert-rules.example.json"))
	if err != nil {
		t.Fatalf("加载示例配置失败: %v", err)
	}
	if want := metrics.DefaultRules(); !reflect.DeepEqual(got, want) {
		t.Errorf("示例配置 = %+v, want 默认规则 %+v", got, want)
	}
}

func TestLoadRulesPrecedence(t *testing.T) {
	inline := rulesJSON(`{"name":"inline","kind":"error_rate","threshold":0.2,"window":"5m","cooldown":"1m"}`)
	fileBody := rulesJSON(`{"name":"file","kind":"latency","threshold":7,"window":"5m","cooldown":"2m"}`)
	path := filepath.Join(t.TempDir(), "rules.json")
	if err := os.WriteFile(path, []byte(fileBody), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := metrics.LoadRules(inline, path)
	if err != nil {
		t.Fatalf("LoadRules(inline, file) 失败：%v", err)
	}
	if len(got) != 1 || got[0].Name != "file" || got[0].Kind != metrics.KindLatency || got[0].Window != 5*time.Minute {
		t.Fatalf("文件未优先于内联配置：%+v", got)
	}

	got, err = metrics.LoadRules(inline, "")
	if err != nil {
		t.Fatalf("LoadRules(inline, \"\") 失败：%v", err)
	}
	if len(got) != 1 || got[0].Name != "inline" || got[0].MinSamples != 0 || got[0].Cooldown != time.Minute {
		t.Fatalf("内联配置未被采用：%+v", got)
	}

	got, err = metrics.LoadRules("", "")
	if err != nil {
		t.Fatalf("LoadRules(\"\", \"\") 失败：%v", err)
	}
	if !reflect.DeepEqual(got, metrics.DefaultRules()) {
		t.Fatalf("空配置未返回默认规则：%+v", got)
	}

	got, err = metrics.LoadRules(`{"rules":[]}`, "")
	if err != nil {
		t.Fatalf("显式空规则集失败：%v", err)
	}
	if got == nil || len(got) != 0 {
		t.Fatalf("显式空规则集应返回空切片，得到 %+v", got)
	}

	if _, err := metrics.LoadRules("", filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("文件不存在时应返回 error")
	}
	if _, err := metrics.ParseRules("[]"); err == nil {
		t.Fatal("ParseRules 非 JSON 对象时应返回 error")
	}
	got, err = metrics.ParseRules(rulesJSON(validRule))
	if err != nil || len(got) != 1 || got[0].Threshold != 0.2 || got[0].MinSamples != 3 || got[0].Window != 5*time.Minute {
		t.Fatalf("ParseRules = (%+v, %v)", got, err)
	}
}

// TestLoadRulesRequiresFixedWindow 钉死「窗口只能是 5m」：固定快照无法按规则窗口切片，
// 短窗口被 5m 数据稀释、长窗口无数据可用，都必须在加载期明确拒绝。
func TestLoadRulesRequiresFixedWindow(t *testing.T) {
	got, err := metrics.ParseRules(rulesJSON(`{"name":"ok","kind":"error_rate","threshold":0.1,"window":"5m","cooldown":"1m"}`))
	if err != nil || len(got) != 1 || got[0].Window != 5*time.Minute {
		t.Fatalf("5m 窗口应被接受：(%+v, %v)", got, err)
	}
	for _, short := range []string{"30s", "1m", "299s", "301s", "6m"} {
		inline := rulesJSON(`{"name":"a","kind":"error_rate","threshold":0.1,"window":"` + short + `","cooldown":"1m"}`)
		_, err := metrics.LoadRules(inline, "")
		if err == nil || !strings.Contains(err.Error(), "window must be 5m") {
			t.Errorf("窗口 %s 应拒绝且文案含 \"window must be 5m\"，得到 %v", short, err)
		}
	}
}

func TestLoadRulesRejectsInvalid(t *testing.T) {
	cases := []struct {
		name, inline, keyword string
	}{
		{"负阈值", rulesJSON(`{"name":"a","kind":"error_rate","threshold":-0.1,"window":"5m","cooldown":"1m"}`), "threshold"},
		{"零阈值", rulesJSON(`{"name":"a","kind":"error_rate","threshold":0,"window":"5m","cooldown":"1m"}`), "threshold"},
		{"缺阈值", rulesJSON(`{"name":"a","kind":"error_rate","window":"5m","cooldown":"1m"}`), "threshold"},
		{"零窗口", rulesJSON(`{"name":"a","kind":"error_rate","threshold":0.1,"window":"0s","cooldown":"1m"}`), "window"},
		{"缺窗口", rulesJSON(`{"name":"a","kind":"error_rate","threshold":0.1,"cooldown":"1m"}`), "window"},
		{"短窗口", rulesJSON(`{"name":"a","kind":"error_rate","threshold":0.1,"window":"30s","cooldown":"1m"}`), "window must be 5m"},
		{"超长窗口", rulesJSON(`{"name":"a","kind":"error_rate","threshold":0.1,"window":"6m","cooldown":"1m"}`), "window must be 5m"},
		{"未知 kind", rulesJSON(`{"name":"a","kind":"cpu","threshold":0.1,"window":"5m","cooldown":"1m"}`), "kind"},
		{"重复 name", `{"rules":[` + validRule + `,` + validRule + `]}`, "duplicate"},
		{"空 name", rulesJSON(`{"name":"","kind":"error_rate","threshold":0.1,"window":"5m","cooldown":"1m"}`), "name"},
		{"非法 window duration", rulesJSON(`{"name":"a","kind":"error_rate","threshold":0.1,"window":"5minutes","cooldown":"1m"}`), "window"},
		{"非法 cooldown duration", rulesJSON(`{"name":"a","kind":"error_rate","threshold":0.1,"window":"5m","cooldown":"10"}`), "cooldown"},
		{"缺 cooldown", rulesJSON(`{"name":"a","kind":"error_rate","threshold":0.1,"window":"5m"}`), "cooldown"},
		{"slow_request 带 window", rulesJSON(`{"name":"s","kind":"slow_request","threshold":30,"cooldown":"5m","window":"5m"}`), "window"},
		{"slow_request 带 min_samples", rulesJSON(`{"name":"s","kind":"slow_request","threshold":30,"cooldown":"5m","min_samples":20}`), "min_samples"},
		{"非 JSON 对象", `[]`, "JSON object"},
		{"非法 JSON", `{bad}`, "JSON object"},
		{"rules 非数组", `{"rules":{}}`, "rules"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := metrics.LoadRules(tc.inline, "")
			if err == nil {
				t.Fatalf("非法配置被接受：%+v", got)
			}
			if !strings.Contains(err.Error(), tc.keyword) {
				t.Errorf("错误文案 %q 未包含 %q", err.Error(), tc.keyword)
			}
		})
	}

	// 文件模式下的非法规则同样拒绝启动。
	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte(rulesJSON(`{"name":"a","kind":"unknown","threshold":1,"window":"5m","cooldown":"1m"}`)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := metrics.LoadRules("", path); err == nil {
		t.Fatal("文件中的非法规则被接受")
	}
}
