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

package providercatalog_test

import (
	"regexp"
	"strings"
	"testing"

	"aigate/internal/model"
	"aigate/internal/providercatalog"
)

func TestEmbeddedCatalogIsStructurallyValid(t *testing.T) {
	c := providercatalog.Get()
	if c.Version == "" || len(c.Providers) == 0 {
		t.Fatalf("catalog has no version or providers: %+v", c)
	}
	keys := map[string]bool{}
	priceRe := regexp.MustCompile(`^\d+(\.\d{1,9})?$`)
	cnyProviders := map[string]bool{
		"deepseek": true, "moonshot": true, "dashscope": true, "zai": true,
		"volcengine": true, "tencent": true, "minimax": true,
	}
	components := map[string]bool{"input": true, "output": true, "cache_read": true, "cache_write": true}
	for _, p := range c.Providers {
		if p.Key == "" || p.Name == "" || !strings.HasPrefix(p.DefaultURL, "https://") {
			t.Errorf("provider %+v has empty key/name or non-https url", p)
		}
		if keys[p.Key] {
			t.Errorf("duplicate provider key %q", p.Key)
		}
		keys[p.Key] = true
		if len(p.Protocols) == 0 || len(p.Models) == 0 {
			t.Errorf("provider %q has no protocols or models", p.Key)
		}
		seen := map[string]bool{}
		for _, m := range p.Models {
			if m.ID == "" || seen[m.ID] {
				t.Errorf("provider %q has empty or duplicate model id %q", p.Key, m.ID)
			}
			seen[m.ID] = true
			if len(m.Protocols) == 0 {
				t.Errorf("model %s/%s has no protocols", p.Key, m.ID)
			}
			if _, err := model.NormalizeProtocols(m.Protocols); err != nil {
				t.Errorf("model %s/%s has invalid protocols: %v", p.Key, m.ID, err)
			}
			if m.ContextWindow < 0 || m.MaxOutputTokens < 0 {
				t.Errorf("model %s/%s has negative token limits", p.Key, m.ID)
			}
			if m.Pricing == nil {
				continue
			}
			wantCurrency := "USD"
			if cnyProviders[p.Key] {
				wantCurrency = "CNY"
			}
			if m.Pricing.Currency != wantCurrency {
				t.Errorf("model %s/%s currency = %q, want %s", p.Key, m.ID, m.Pricing.Currency, wantCurrency)
			}
			for name, v := range map[string]string{
				"input": m.Pricing.InputPerMillion, "output": m.Pricing.OutputPerMillion,
				"cache_read": m.Pricing.CacheReadPerMillion, "cache_write": m.Pricing.CacheWritePerMillion,
			} {
				if v != "" && !priceRe.MatchString(v) {
					t.Errorf("model %s/%s price %s = %q not a plain decimal", p.Key, m.ID, name, v)
				}
			}
			hasPeak := false
			for _, r := range m.Pricing.Rates {
				if !components[r.Component] {
					t.Errorf("model %s/%s rate has invalid component %q", p.Key, m.ID, r.Component)
				}
				if r.Period != "" && r.Period != "peak" {
					t.Errorf("model %s/%s rate has invalid period %q", p.Key, m.ID, r.Period)
				}
				if r.ContextMinTokens < 0 {
					t.Errorf("model %s/%s rate has negative context threshold %d", p.Key, m.ID, r.ContextMinTokens)
				}
				if !priceRe.MatchString(r.AmountPerMillion) {
					t.Errorf("model %s/%s rate amount = %q not a plain decimal", p.Key, m.ID, r.AmountPerMillion)
				}
				if r.Period == "peak" {
					hasPeak = true
				}
			}
			if hasPeak != (m.Pricing.PeakHours != nil) {
				t.Errorf("model %s/%s peak rate and peak_hours must appear together", p.Key, m.ID)
			}
			if m.Pricing.PeakHours != nil {
				if m.Pricing.PeakHours.Timezone == "" || len(m.Pricing.PeakHours.Windows) == 0 {
					t.Errorf("model %s/%s peak_hours has empty timezone or windows", p.Key, m.ID)
				}
				for _, w := range m.Pricing.PeakHours.Windows {
					if w.Start == "" || w.End == "" {
						t.Errorf("model %s/%s peak window has empty clock: %+v", p.Key, m.ID, w)
					}
				}
			}
		}
	}
	want := []string{"openai", "anthropic", "gemini", "deepseek", "moonshot", "dashscope", "zai",
		"volcengine", "tencent", "minimax", "xai", "mistral", "cohere", "groq", "together_ai",
		"fireworks_ai", "openrouter"}
	for _, key := range want {
		if !keys[key] {
			t.Errorf("catalog missing provider %q", key)
		}
	}
}

func TestEmbeddedCatalogNormalizesModelIDs(t *testing.T) {
	namespaced := map[string]bool{"groq": true, "together_ai": true, "fireworks_ai": true, "openrouter": true}
	for _, p := range providercatalog.Get().Providers {
		for _, m := range p.Models {
			if strings.HasPrefix(m.ID, p.Key+"/") {
				t.Errorf("model id %q still has provider prefix %q", m.ID, p.Key)
			}
			if strings.Contains(m.ID, "/") && !namespaced[p.Key] {
				t.Errorf("provider %q model id %q contains a path segment", p.Key, m.ID)
			}
		}
	}
}

func mustPricing(t *testing.T, provider, modelID string) *providercatalog.Pricing {
	t.Helper()
	for _, p := range providercatalog.Get().Providers {
		if p.Key != provider {
			continue
		}
		for _, m := range p.Models {
			if m.ID != modelID {
				continue
			}
			if m.Pricing == nil {
				t.Fatalf("model %s/%s has no pricing", provider, modelID)
			}
			return m.Pricing
		}
	}
	t.Fatalf("model %s/%s not found", provider, modelID)
	return nil
}

func mustRate(t *testing.T, pricing *providercatalog.Pricing, component, period string, context int64) string {
	t.Helper()
	for _, r := range pricing.Rates {
		if r.Component == component && r.Period == period && r.ContextMinTokens == context {
			return r.AmountPerMillion
		}
	}
	t.Fatalf("rate %s/%q@%d not found in %+v", component, period, context, pricing.Rates)
	return ""
}

func TestEmbeddedCatalogKeyModels(t *testing.T) {
	ds := mustPricing(t, "deepseek", "deepseek-flash")
	if ds.Currency != "CNY" || ds.InputPerMillion != "1" || ds.OutputPerMillion != "4" ||
		ds.CacheReadPerMillion != "0.02" || ds.CacheWritePerMillion != "" {
		t.Fatalf("deepseek-flash base pricing = %+v", ds)
	}
	if mustRate(t, ds, "input", "peak", 0) != "2" || mustRate(t, ds, "output", "peak", 0) != "8" ||
		mustRate(t, ds, "cache_read", "peak", 0) != "0.04" {
		t.Fatalf("deepseek-flash peak rates = %+v", ds.Rates)
	}
	if ds.PeakHours == nil || ds.PeakHours.Timezone != "Asia/Shanghai" || len(ds.PeakHours.Windows) != 2 {
		t.Fatalf("deepseek-flash peak_hours = %+v", ds.PeakHours)
	}
	for _, w := range ds.PeakHours.Windows {
		if !w.Workdays {
			t.Fatalf("deepseek-flash peak window should be workdays: %+v", w)
		}
	}

	qwen := mustPricing(t, "dashscope", "qwen3.7-plus")
	if qwen.Currency != "CNY" || qwen.InputPerMillion != "2" || qwen.OutputPerMillion != "8" ||
		qwen.CacheReadPerMillion != "0.4" || qwen.CacheWritePerMillion != "2.5" {
		t.Fatalf("qwen3.7-plus base pricing = %+v", qwen)
	}
	if mustRate(t, qwen, "input", "", 256000) != "6" || mustRate(t, qwen, "output", "", 256000) != "24" ||
		mustRate(t, qwen, "cache_read", "", 256000) != "1.2" || mustRate(t, qwen, "cache_write", "", 256000) != "7.5" {
		t.Fatalf("qwen3.7-plus tier rates = %+v", qwen.Rates)
	}
	if qwen.PeakHours != nil {
		t.Fatalf("qwen3.7-plus should not have peak_hours: %+v", qwen.PeakHours)
	}

	// 官方只给出显式缓存命中价时，cache_read 取该价，避免把缓存读取留成 0。
	explicit := mustPricing(t, "dashscope", "qwen3.6-plus")
	if explicit.CacheReadPerMillion != "0.2" || explicit.CacheWritePerMillion != "2.5" {
		t.Fatalf("qwen3.6-plus cache pricing = %+v", explicit)
	}

	openai := mustPricing(t, "openai", "gpt-5.4")
	if openai.Currency != "USD" || openai.InputPerMillion != "2.5" || openai.OutputPerMillion != "15" {
		t.Fatalf("gpt-5.4 base pricing = %+v", openai)
	}
	if mustRate(t, openai, "input", "", 272000) != "5" || mustRate(t, openai, "output", "", 272000) != "22.5" ||
		mustRate(t, openai, "cache_read", "", 272000) != "0.5" {
		t.Fatalf("gpt-5.4 tier rates = %+v", openai.Rates)
	}

	zai := mustPricing(t, "zai", "glm-5.1")
	if zai.Currency != "CNY" || zai.InputPerMillion != "6" || zai.OutputPerMillion != "24" ||
		zai.CacheReadPerMillion != "1.3" || zai.CacheWritePerMillion != "0" ||
		mustRate(t, zai, "input", "", 32000) != "8" || mustRate(t, zai, "output", "", 32000) != "28" ||
		mustRate(t, zai, "cache_read", "", 32000) != "2" {
		t.Fatalf("glm-5.1 pricing = %+v", zai)
	}

	tencent := mustPricing(t, "tencent", "deepseek-v4-pro-0813")
	if tencent.InputPerMillion != "4.5" || tencent.OutputPerMillion != "13.5" ||
		mustRate(t, tencent, "input", "peak", 0) != "9" || mustRate(t, tencent, "output", "peak", 0) != "27" {
		t.Fatalf("tencent deepseek-v4-pro-0813 pricing = %+v", tencent)
	}
	if tencent.PeakHours == nil || len(tencent.PeakHours.Windows) != 2 {
		t.Fatalf("tencent deepseek-v4-pro-0813 peak_hours = %+v", tencent.PeakHours)
	}
	for _, w := range tencent.PeakHours.Windows {
		if w.Workdays || len(w.Days) != 5 || w.Days[0] != 1 || w.Days[4] != 5 {
			t.Fatalf("tencent peak window should be Monday-Friday: %+v", w)
		}
	}
}
