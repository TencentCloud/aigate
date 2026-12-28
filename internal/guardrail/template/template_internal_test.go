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

// Package template 的同包白盒测试：直接驱动字段映射、占位符替换、词表构造、
// 两次 LLM 调用与单事务回滚；不经过管理面 HTTP 层。
package template

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode"

	"aigate/internal/guardrail"
	"aigate/internal/guardrail/preset"
	"aigate/internal/model"
	"aigate/internal/protocol"
	"aigate/internal/provider"
)

const testBrand = "Acme Airlines"

// ---------------------------------------------------------------------------
// 夹具
// ---------------------------------------------------------------------------

func newTemplateStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "template.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

// enrichmentUpstream 记录两次调用的请求体，按 call 返回 message.content。
type enrichmentUpstream struct {
	mu            sync.Mutex
	bodies        []map[string]any
	reply         func(call int) (int, string)
	rejectUnknown bool
	server        *httptest.Server
}

func (u *enrichmentUpstream) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	u.mu.Lock()
	u.bodies = append(u.bodies, body)
	call, reply, rejectUnknown := len(u.bodies), u.reply, u.rejectUnknown
	u.mu.Unlock()

	// 严格上游：只接受 OpenAI 兼容的标准字段，未知参数一律 400。
	if rejectUnknown {
		for key := range body {
			switch key {
			case "model", "messages", "temperature":
			default:
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"unsupported parameter ` + key + `"}}`))
				return
			}
		}
	}
	status, content := http.StatusOK, ""
	if reply != nil {
		status, content = reply(call)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	raw, _ := json.Marshal(map[string]any{
		"id": "chatcmpl-enrich", "object": "chat.completion", "model": "enrich-model",
		"choices": []any{map[string]any{
			"index": 0, "message": map[string]any{"role": "assistant", "content": content},
			"finish_reason": "stop",
		}},
	})
	_, _ = w.Write(raw)
}

func (u *enrichmentUpstream) setReply(reply func(int) (int, string)) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reply = reply
}

func (u *enrichmentUpstream) setStrict(strict bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.rejectUnknown = strict
}

func (u *enrichmentUpstream) callBodies() []map[string]any {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]map[string]any(nil), u.bodies...)
}

// successfulEnrichmentReply 是两次调用的标准回复：2 个竞品 + 每个 2 个变体。
func successfulEnrichmentReply(call int) (int, string) {
	if call == 1 {
		return http.StatusOK, "Alpha Airways\nBetaAir\n- Gamma Airlines\n"
	}
	return http.StatusOK, "Alpha Airways: Alpha Air, Alfa Airways\n" +
		"BetaAir: Beta Air, B-Air\n" +
		"Gamma Airlines: G Airlines, Gamma Air"
}

func newEnrichmentFixture(t *testing.T) (*model.Store, uint, *enrichmentUpstream) {
	t.Helper()
	provider.SetAllowPrivateUpstreams(true)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })

	u := &enrichmentUpstream{reply: successfulEnrichmentReply}
	u.server = httptest.NewServer(u)
	t.Cleanup(u.server.Close)

	store := newTemplateStore(t)
	m := &model.AIModel{
		Provider: "test-provider", ModelID: "enrich-model", ModelName: "enrich-model",
		URL:       u.server.URL + "/v1",
		ModelType: model.AIModelKindUp, Protocols: []string{protocol.TypeOpenAICompletions},
		BillingMode: model.BillingModePerToken, Enabled: true,
	}
	if err := store.CreateProviderModel(context.Background(), m); err != nil {
		t.Fatalf("create enrichment model: %v", err)
	}
	return store, m.ID, u
}

func mustTemplate(t *testing.T, id string) policyTemplate {
	t.Helper()
	templates, err := load()
	if err != nil {
		t.Fatalf("load templates: %v", err)
	}
	for _, tmpl := range templates {
		if tmpl.ID == id {
			return tmpl
		}
	}
	t.Fatalf("template %q not found", id)
	return policyTemplate{}
}

// stubLists 提供一份不经 LLM 的三套词表，用于纯字段映射用例。
func stubLists() *wordLists {
	return buildWordLists([]string{"Alpha Airways", "BetaAir"}, map[string][]string{
		"Alpha Airways": {"Alpha Air"}, "BetaAir": {"Beta Air"},
	}, testBrand)
}

func mustKeywordKind(t *testing.T, store *model.Store) guardrail.Kind {
	t.Helper()
	impl, err := guardrail.Open(keywordKind, &guardrail.Deps{Store: store})
	if err != nil {
		t.Fatalf("Open(keyword): %v", err)
	}
	return impl
}

func configOf(t *testing.T, raw json.RawMessage) keywordConfig {
	t.Helper()
	var cfg keywordConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("decode mapped config: %v", err)
	}
	return cfg
}

func guardrailCount(t *testing.T, store *model.Store) int {
	t.Helper()
	rows, err := store.ListGuardrails(context.Background())
	if err != nil {
		t.Fatalf("list guardrails: %v", err)
	}
	return len(rows)
}

// ---------------------------------------------------------------------------
// Step 1: 3 个模板的字段映射
// ---------------------------------------------------------------------------

// TestTemplateFieldMapping 遍历全部 3 个模板、15 条定义，逐键钉死映射口径。
func TestTemplateFieldMapping(t *testing.T) {
	templates, err := load()
	if err != nil {
		t.Fatalf("load templates: %v", err)
	}
	if len(templates) != 3 {
		t.Fatalf("templates = %d, want 3", len(templates))
	}
	store := newTemplateStore(t)
	impl := mustKeywordKind(t, store)
	values := map[string]string{"brand_name": testBrand}

	var (
		definitions, contentFilters, mcpSecurity       int
		preCall, postCall                              int
		patternKeys, prebuiltRefs, regexRefs           int
		redactionFormats, withPatternNamePlaceholder   int
		blockedWordsKeys, placeholderWords, arrayWords int
		categoryKeys, categoryRefs, categoryFiles      int
		defaultOnKeys, onViolationKeys                 int
		wordsRules, patternsRules, categoriesRules     int
	)
	prebuiltNames := make(map[string]bool)

	for _, tmpl := range templates {
		var lists *wordLists
		if tmpl.LLMEnrichment != nil {
			lists = stubLists()
		}
		for i := range tmpl.GuardrailDefinitions {
			d := &tmpl.GuardrailDefinitions[i]
			lp := d.GuardrailParams
			definitions++
			if lp.Mode == "pre_call" {
				preCall++
			} else if lp.Mode == "post_call" {
				postCall++
			}
			if lp.Guardrail == mcpSecurityKind {
				mcpSecurity++
				if lp.DefaultOn != nil {
					defaultOnKeys++
				}
				if lp.OnViolation != "" {
					onViolationKeys++
				}
				continue
			}
			if lp.Guardrail != contentFilterKind {
				t.Fatalf("%s/%s: unexpected guardrail %q", tmpl.ID, d.GuardrailName, lp.Guardrail)
			}
			contentFilters++
			if len(lp.Patterns) > 0 {
				patternKeys++
			}
			for _, p := range lp.Patterns {
				if p.PatternType == prebuiltType {
					prebuiltRefs++
					prebuiltNames[p.PatternName] = true
					if _, ok := preset.Lookup(p.PatternName); !ok {
						t.Errorf("%s/%s: preset %q missing", tmpl.ID, d.GuardrailName, p.PatternName)
					}
				} else if p.PatternType == regexType {
					regexRefs++
				}
			}
			if lp.PatternRedactionFormat != "" {
				redactionFormats++
				if strings.Contains(lp.PatternRedactionFormat, "{pattern_name}") {
					withPatternNamePlaceholder++
				}
			}
			if len(lp.BlockedWords) > 0 {
				blockedWordsKeys++
				var placeholder string
				if json.Unmarshal(lp.BlockedWords, &placeholder) == nil {
					placeholderWords++
				} else {
					arrayWords++
				}
			}
			if len(lp.Categories) > 0 {
				categoryKeys++
			}
			for _, c := range lp.Categories {
				categoryRefs++
				if c.CategoryFile != "" {
					categoryFiles++
				}
			}

			cfgRaw, hooks, err := buildConfig(d, values, lists)
			if err != nil {
				t.Fatalf("%s/%s: buildConfig: %v", tmpl.ID, d.GuardrailName, err)
			}
			if cfg := configOf(t, cfgRaw); len(cfg.Words)+len(cfg.Patterns) > 0 {
				if err := impl.Validate(cfgRaw); err != nil {
					t.Fatalf("%s/%s: keyword.Validate: %v\n%s", tmpl.ID, d.GuardrailName, err, cfgRaw)
				}
			}
			if strings.Contains(string(cfgRaw), "{{") {
				t.Errorf("%s/%s: unresolved placeholder in config: %s", tmpl.ID, d.GuardrailName, cfgRaw)
			}
			if len(hooks) != 1 || hooks[0] != lp.Mode {
				t.Errorf("%s/%s: hooks = %v, want [%s]", tmpl.ID, d.GuardrailName, hooks, lp.Mode)
			}
			cfg := configOf(t, cfgRaw)
			if cfg.MaskTag != lp.PatternRedactionFormat {
				t.Errorf("%s/%s: mask_tag = %q, want %q", tmpl.ID, d.GuardrailName, cfg.MaskTag, lp.PatternRedactionFormat)
			}
			if len(cfg.Patterns) != len(lp.Patterns) {
				t.Errorf("%s/%s: patterns = %d, want %d", tmpl.ID, d.GuardrailName, len(cfg.Patterns), len(lp.Patterns))
			}
			if len(cfg.Categories) != len(lp.Categories) {
				t.Errorf("%s/%s: categories = %d, want %d", tmpl.ID, d.GuardrailName, len(cfg.Categories), len(lp.Categories))
			}
			for j, p := range cfg.Patterns {
				if p.Action != strings.ToLower(lp.Patterns[j].Action) {
					t.Errorf("%s/%s: pattern[%d].action = %q", tmpl.ID, d.GuardrailName, j, p.Action)
				}
				if lp.Patterns[j].PatternType == prebuiltType && p.Preset != lp.Patterns[j].PatternName {
					t.Errorf("%s/%s: preset = %q, want %q", tmpl.ID, d.GuardrailName, p.Preset, lp.Patterns[j].PatternName)
				}
				if lp.Patterns[j].PatternType == regexType && (p.Regex != lp.Patterns[j].Pattern || p.Name != lp.Patterns[j].Name) {
					t.Errorf("%s/%s: regex mapping wrong: %+v", tmpl.ID, d.GuardrailName, p)
				}
			}
			for j, c := range cfg.Categories {
				var got categoryRef
				if err := json.Unmarshal(c, &got); err != nil {
					t.Fatalf("%s/%s: decode category: %v", tmpl.ID, d.GuardrailName, err)
				}
				want := lp.Categories[j]
				if got.Category != want.Category || got.Enabled != want.Enabled ||
					got.Action != strings.ToLower(want.Action) || got.SeverityThreshold != want.SeverityThreshold ||
					got.CategoryFile != want.CategoryFile {
					t.Errorf("%s/%s: category mapping = %+v, want %+v", tmpl.ID, d.GuardrailName, got, want)
				}
			}
			wordsRules += len(cfg.Words)
			patternsRules += len(cfg.Patterns)
			categoriesRules += len(cfg.Categories)
		}
	}

	checks := []struct {
		name string
		got  int
		want int
	}{
		{"definitions", definitions, 15}, {"content filters", contentFilters, 15},
		{"mcp_security", mcpSecurity, 0}, {"pre_call modes", preCall, 15},
		{"post_call modes", postCall, 0}, {"patterns keys", patternKeys, 3},
		{"prebuilt refs", prebuiltRefs, 15}, {"regex refs", regexRefs, 0},
		{"distinct prebuilt names", len(prebuiltNames), 15},
		{"pattern_redaction_format", redactionFormats, 3},
		{"{pattern_name} formats", withPatternNamePlaceholder, 3},
		{"blocked_words keys", blockedWordsKeys, 0}, {"blocked_words placeholders", placeholderWords, 0},
		{"blocked_words arrays", arrayWords, 0}, {"categories keys", categoryKeys, 12},
		{"category refs", categoryRefs, 12}, {"category_file refs", categoryFiles, 0},
		{"default_on", defaultOnKeys, 0}, {"on_violation", onViolationKeys, 0},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %d, want %d", c.name, c.got, c.want)
		}
	}
	if wordsRules != 0 || patternsRules != 15 || categoriesRules != 12 {
		t.Errorf("mapped rules: words=%d patterns=%d categories=%d, want 0/15/12", wordsRules, patternsRules, categoriesRules)
	}
}

// TestTemplateFieldMappingKeys 对每种 guardrail_params 键给出至少一条具体用例。
func TestTemplateFieldMappingKeys(t *testing.T) {
	store := newTemplateStore(t)
	values := map[string]string{"brand_name": testBrand}
	cases := []struct {
		key, templateID, definition string
		check                       func(*testing.T, *definition, keywordConfig, []string)
	}{
		{"guardrail", "baseline-pii-protection", "au-pii-tax-identifiers",
			func(t *testing.T, d *definition, _ keywordConfig, _ []string) {
				if d.GuardrailParams.Guardrail != contentFilterKind {
					t.Errorf("guardrail = %q", d.GuardrailParams.Guardrail)
				}
			}},
		{"mode", "baseline-pii-protection", "credentials-api-keys",
			func(t *testing.T, _ *definition, _ keywordConfig, hooks []string) {
				if len(hooks) != 1 || hooks[0] != "pre_call" {
					t.Errorf("hooks = %v", hooks)
				}
			}},
		{"patterns/prebuilt", "baseline-pii-protection", "au-pii-tax-identifiers",
			func(t *testing.T, _ *definition, cfg keywordConfig, _ []string) {
				if len(cfg.Patterns) != 3 || cfg.Patterns[0].Preset != "au_tfn" || cfg.Patterns[0].Action != "mask" {
					t.Errorf("patterns = %+v", cfg.Patterns)
				}
			}},
		{"patterns/prebuilt-credentials", "baseline-pii-protection", "credentials-api-keys",
			func(t *testing.T, _ *definition, cfg keywordConfig, _ []string) {
				if len(cfg.Patterns) != 6 {
					t.Fatalf("patterns = %+v, want 6 patterns", cfg.Patterns)
				}
				last := cfg.Patterns[len(cfg.Patterns)-1]
				if last.Preset != "sk_api_key" || last.Action != "block" {
					t.Errorf("last credential pattern = %+v, want sk_api_key/block", last)
				}
			}},
		{"pattern_redaction_format", "baseline-pii-protection", "au-pii-tax-identifiers",
			func(t *testing.T, _ *definition, cfg keywordConfig, _ []string) {
				if cfg.MaskTag != "[{pattern_name}_REDACTED]" {
					t.Errorf("mask_tag = %q", cfg.MaskTag)
				}
			}},
		{"categories", "nsfw-content-filter-basic", "nsfw-content-filter-english-only",
			func(t *testing.T, _ *definition, cfg keywordConfig, _ []string) {
				if len(cfg.Categories) == 0 {
					t.Errorf("categories empty")
				}
			}},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			tmpl := mustTemplate(t, tc.templateID)
			var lists *wordLists
			if tmpl.LLMEnrichment != nil {
				lists = stubLists()
			}
			var d *definition
			for i := range tmpl.GuardrailDefinitions {
				if tmpl.GuardrailDefinitions[i].GuardrailName == tc.definition {
					d = &tmpl.GuardrailDefinitions[i]
					break
				}
			}
			if d == nil {
				t.Fatalf("definition %q not found in %q", tc.definition, tc.templateID)
			}
			cfgRaw, hooks, err := buildConfig(d, values, lists)
			if err != nil {
				t.Fatalf("buildConfig: %v", err)
			}
			if cfg := configOf(t, cfgRaw); len(cfg.Words)+len(cfg.Patterns) > 0 {
				if err := mustKeywordKind(t, store).Validate(cfgRaw); err != nil {
					t.Fatalf("Validate: %v", err)
				}
			}
			tc.check(t, d, configOf(t, cfgRaw), hooks)
		})
	}

}

func TestListSummaries(t *testing.T) {
	items := List("")
	if len(items) != 3 {
		t.Fatalf("List() = %d, want 3", len(items))
	}
	var unavailable, parameterized int
	for _, it := range items {
		if !it.Available {
			unavailable++
			if it.ID != "mcp-security-unregistered-server-block" {
				t.Errorf("unavailable template = %q", it.ID)
			}
		}
		if it.RequiresParameters {
			parameterized++
			if len(it.Parameters) != 1 || it.Parameters[0].Name != "brand_name" || !it.Parameters[0].Required {
				t.Errorf("%s parameters = %+v", it.ID, it.Parameters)
			}
		}
		if it.DefinitionCount == 0 || it.Title == "" {
			t.Errorf("summary incomplete: %+v", it)
		}
	}
	if unavailable != 0 || parameterized != 0 {
		t.Errorf("unavailable = %d, parameterized = %d", unavailable, parameterized)
	}
}

func containsHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

func TestListLocalized(t *testing.T) {
	en := List("")
	zh := List("zh-CN")
	if len(en) != 3 || len(zh) != 3 {
		t.Fatalf("List lengths: en=%d zh=%d, want 3", len(en), len(zh))
	}
	enByID := map[string]TemplateSummary{}
	for _, it := range en {
		enByID[it.ID] = it
	}
	for _, it := range zh {
		base, ok := enByID[it.ID]
		if !ok {
			t.Fatalf("中文列表出现未知模板 %q", it.ID)
		}
		if !containsHan(it.Title) || !containsHan(it.Description) || !containsHan(it.Complexity) {
			t.Errorf("%s 中文字段缺失: %+v", it.ID, it)
		}
		if len(it.Tags) != len(base.Tags) {
			t.Errorf("%s tags = %d, want %d", it.ID, len(it.Tags), len(base.Tags))
		}
		for _, tag := range it.Tags {
			if !containsHan(tag) {
				t.Errorf("%s 标签未翻译: %q", it.ID, tag)
			}
		}
		if it.RequiresParameters {
			if len(it.Parameters) != 1 || it.Parameters[0].Name != "brand_name" {
				t.Errorf("%s parameters = %+v", it.ID, it.Parameters)
			}
			if !containsHan(it.Parameters[0].Label) || !containsHan(it.Parameters[0].Placeholder) {
				t.Errorf("%s 参数文案未翻译: %+v", it.ID, it.Parameters[0])
			}
		}
	}
	// 中文覆盖不能污染英文缓存。
	if after := List(""); !reflect.DeepEqual(after, en) {
		t.Error(`List("") changed after List("zh-CN")`)
	}
}

func TestListLanguageFallback(t *testing.T) {
	en := List("")
	for _, lang := range []string{"en", "fr", "zh"} {
		if got := List(lang); !reflect.DeepEqual(got, en) {
			t.Errorf("List(%q) 应回退英文", lang)
		}
	}
}

func TestSummarizeFallsBackToEnglish(t *testing.T) {
	templates, err := load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	base := templates[0]
	// 只给标题译文：其余字段应保留英文。
	got := summarize(base, templateTranslation{Title: "中文标题"})
	if got.Title != "中文标题" {
		t.Errorf("Title = %q", got.Title)
	}
	if got.Description != base.Description || got.Complexity != base.Complexity ||
		!reflect.DeepEqual(got.Tags, base.Tags) {
		t.Errorf("非译文字段被覆盖: %+v", got)
	}
}

func TestTemplateTranslationIDs(t *testing.T) {
	templates, err := load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	trs, err := loadTranslations("zh-CN")
	if err != nil {
		t.Fatalf("loadTranslations: %v", err)
	}
	if len(trs) != len(templates) {
		t.Fatalf("中文覆盖条目 = %d, want %d", len(trs), len(templates))
	}
	for _, tm := range templates {
		if _, ok := trs[tm.ID]; !ok {
			t.Errorf("中文覆盖缺少模板 %q", tm.ID)
		}
	}
}

func TestLoadTranslationsDoesNotCacheUnsupportedLanguages(t *testing.T) {
	langs := []string{"fr", "zh", "unknown-a", "unknown-b"}
	for _, lang := range langs {
		trs, err := loadTranslations(lang)
		if err != nil {
			t.Fatalf("loadTranslations(%q): %v", lang, err)
		}
		if len(trs) != 0 {
			t.Fatalf("loadTranslations(%q) = %v, want empty", lang, trs)
		}
	}
	translationsMu.Lock()
	defer translationsMu.Unlock()
	for _, lang := range langs {
		if _, ok := translations[lang]; ok {
			t.Errorf("不支持的 lang %q 被写入翻译缓存", lang)
		}
	}
}
func TestNameConflictSkipped(t *testing.T) {
	store := newTemplateStore(t)
	tmpl := mustTemplate(t, "baseline-pii-protection")
	conflict := tmpl.GuardrailDefinitions[0].GuardrailName
	original := &model.Guardrail{
		Name: conflict, Kind: "keyword", Enabled: true, EventHooks: `["pre_call"]`,
		Action: "block", FailureMode: "fail_closed", StreamMode: "observe", TimeoutMS: 5000,
		Config: `{"words":[{"value":"existing","action":"block"}]}`,
	}
	if err := store.CreateGuardrail(context.Background(), original); err != nil {
		t.Fatalf("seed conflict: %v", err)
	}
	result, err := Instantiate(context.Background(), store, tmpl.ID, nil, 0, "")
	if err != nil {
		t.Fatalf("Instantiate: %v", err)
	}
	if len(result.Created) != 2 || len(result.Skipped) != 1 || result.Skipped[0].Name != conflict ||
		!strings.Contains(result.Skipped[0].Reason, "already exists") {
		t.Fatalf("result = %+v", result)
	}
	got, err := store.GetGuardrailByName(context.Background(), conflict)
	if err != nil {
		t.Fatalf("GetGuardrailByName: %v", err)
	}
	if got.Config != original.Config || !got.Enabled {
		t.Errorf("existing guardrail was overwritten: %+v", got)
	}
	if n := guardrailCount(t, store); n != 3 {
		t.Errorf("guardrails = %d, want 3", n)
	}
}

func TestInstantiatedDisabledAndUnbound(t *testing.T) {
	store := newTemplateStore(t)
	result, err := Instantiate(context.Background(), store, "baseline-pii-protection", nil, 0, "x-")
	if err != nil {
		t.Fatalf("Instantiate: %v", err)
	}
	if len(result.Created) != 3 || len(result.Skipped) != 0 {
		t.Fatalf("result = %+v", result)
	}
	rows, err := store.ListGuardrails(context.Background())
	if err != nil {
		t.Fatalf("ListGuardrails: %v", err)
	}
	for _, row := range rows {
		if row.Enabled {
			t.Errorf("%s enabled = true", row.Name)
		}
		if !strings.HasPrefix(row.Name, "x-") {
			t.Errorf("name_prefix lost: %q", row.Name)
		}
		if row.Kind != "keyword" || row.FailureMode != "fail_closed" {
			t.Errorf("%s kind/failure_mode = %q/%q", row.Name, row.Kind, row.FailureMode)
		}
		bindings, err := store.ListGuardrailBindings(context.Background(), row.ID)
		if err != nil {
			t.Fatalf("ListGuardrailBindings: %v", err)
		}
		if len(bindings) != 0 {
			t.Errorf("%s has %d bindings", row.Name, len(bindings))
		}
	}
	all, err := store.ListAllGuardrailBindings(context.Background())
	if err != nil || len(all) != 0 {
		t.Errorf("all bindings = %d, err = %v", len(all), err)
	}
}

// TestTransactionRollback 在事务中制造唯一键冲突，断言此前插入的行也未落库。
func TestTransactionRollback(t *testing.T) {
	store := newTemplateStore(t)
	tmpl := mustTemplate(t, "baseline-pii-protection")
	create := func(ctx context.Context, rows []model.Guardrail) error {
		// 追加一条与批次首行撞名的记录：批次内已插入若干行后才会触发冲突。
		dup := rows[0]
		dup.ID = 0
		return store.CreateGuardrails(ctx, append(rows, dup))
	}
	_, err := instantiate(context.Background(), store, &tmpl, nil, 0, "", create)
	if err == nil || !errors.Is(err, ErrInstantiate) {
		t.Fatalf("err = %v, want ErrInstantiate", err)
	}
	if n := guardrailCount(t, store); n != 0 {
		t.Errorf("guardrails after rollback = %d, want 0", n)
	}
}
func promptOf(t *testing.T, body map[string]any) string {
	t.Helper()
	rows, ok := body["messages"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("messages = %v", body["messages"])
	}
	row, ok := rows[0].(map[string]any)
	if !ok {
		t.Fatalf("message = %v", rows[0])
	}
	content, _ := row["content"].(string)
	return content
}
func containsWord(words []wordRule, value string) bool {
	for _, w := range words {
		if w.Value == value {
			return true
		}
	}
	return false
}
func realScaleEnrichmentReply(call int) (int, string) {
	const n = 30
	var b strings.Builder
	if call == 1 {
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "Rival %d Airlines\n", i)
		}
		return http.StatusOK, b.String()
	}
	for i := 0; i < n; i++ {
		fmt.Fprintf(&b, "Rival %d Airlines: Rival%d Air, Rvl %d, R-%d Airways, Rival%d Airline\n",
			i, i, i, i, i)
	}
	return http.StatusOK, b.String()
}
func TestPureCategoryDefinitionsAreValidated(t *testing.T) {
	store := newTemplateStore(t)
	impl := mustKeywordKind(t, store)
	tmpl := mustTemplate(t, "nsfw-content-filter-basic")
	// mustTemplate 返回的是内嵌数据的浅拷贝，篡改分类名前先复制切片，避免污染全局模板。
	defs := append([]definition(nil), tmpl.GuardrailDefinitions...)
	for i := range defs {
		defs[i].GuardrailParams.Categories = append([]categoryRef(nil), defs[i].GuardrailParams.Categories...)
	}
	tmpl.GuardrailDefinitions = defs
	pure := 0
	for i := range tmpl.GuardrailDefinitions {
		d := &tmpl.GuardrailDefinitions[i]
		lp := d.GuardrailParams
		if lp.Guardrail != contentFilterKind || len(lp.Categories) == 0 ||
			len(lp.Patterns) != 0 || len(lp.BlockedWords) != 0 {
			continue
		}
		pure++
		cfg, _, err := buildConfig(d, nil, nil)
		if err != nil {
			t.Fatalf("%s buildConfig: %v", d.GuardrailName, err)
		}
		if err := impl.Validate(cfg); err != nil {
			t.Errorf("纯分类定义 %s 现在应通过 Validate，实得: %v", d.GuardrailName, err)
		}
	}
	if pure == 0 {
		t.Fatal("夹具里没有纯分类定义")
	}

	// 把一条纯分类定义改成非法分类名：跳过 Validate 会让它整串落库。
	for i := range tmpl.GuardrailDefinitions {
		d := &tmpl.GuardrailDefinitions[i]
		if len(d.GuardrailParams.Categories) > 0 {
			d.GuardrailParams.Categories[0].Category = "not_an_embedded_category"
			d.GuardrailParams.Categories[0].CategoryFile = ""
			break
		}
	}
	_, err := instantiate(context.Background(), store, &tmpl, nil, 0, "", store.CreateGuardrails)
	if !errors.Is(err, ErrInstantiate) {
		t.Fatalf("非法纯分类配置应在实例化期被拒绝，实得: %v", err)
	}
	if n := guardrailCount(t, store); n != 0 {
		t.Errorf("非法配置落库 %d 行，want 0", n)
	}
}

// TestUnknownTemplate 钉死未知 id 的错误分类。
func TestUnknownTemplate(t *testing.T) {
	store := newTemplateStore(t)
	if _, err := Instantiate(context.Background(), store, "no-such-template", nil, 0, ""); !errors.Is(err, ErrUnknownTemplate) {
		t.Errorf("err = %v, want ErrUnknownTemplate", err)
	}
}

// TestCompetitorNameCap 钉死 MAX_COMPETITOR_NAMES=100（不是 prompt 文案里的 30）。
func TestCompetitorNameCap(t *testing.T) {
	lines := make([]string, 0, 130)
	for i := 0; i < 130; i++ {
		lines = append(lines, fmt.Sprintf("%d. Competitor %d", i+1, i))
	}
	got := parseDiscovery(strings.Join(lines, "\n"))
	if len(got) != maxCompetitorNames || maxCompetitorNames != 100 {
		t.Errorf("discovered %d names, want 100", len(got))
	}
}

// TestCategoryReferencesResolve 钉死 8 个不同分类都能解析。
func TestCategoryReferencesResolve(t *testing.T) {
	templates, err := load()
	if err != nil {
		t.Fatalf("load templates: %v", err)
	}
	seen := make(map[string]bool)
	for _, tmpl := range templates {
		for _, d := range tmpl.GuardrailDefinitions {
			for _, c := range d.GuardrailParams.Categories {
				key := c.Category
				if c.CategoryFile != "" {
					key = c.CategoryFile
				}
				if seen[key] {
					continue
				}
				seen[key] = true
				words, err := preset.CategoryWords(key)
				if err != nil || len(words) == 0 {
					t.Errorf("category %q: %d words, err = %v", key, len(words), err)
				}
			}
		}
	}
	if len(seen) != 8 {
		t.Errorf("distinct categories = %d, want 8", len(seen))
	}
}

// TestAllTemplatesInstantiate 逐个实例化 3 个模板，钉死「每条定义都有映射用例」。
func TestAllTemplatesInstantiate(t *testing.T) {
	templates, err := load()
	if err != nil {
		t.Fatalf("load templates: %v", err)
	}
	for _, tmpl := range templates {
		t.Run(tmpl.ID, func(t *testing.T) {
			var store *model.Store
			var modelID uint
			if tmpl.LLMEnrichment != nil {
				store, modelID, _ = newEnrichmentFixture(t)
			} else {
				store = newTemplateStore(t)
			}
			params := map[string]string{}
			if tmpl.LLMEnrichment != nil {
				params["brand_name"] = testBrand
			}
			result, err := Instantiate(context.Background(), store, tmpl.ID, params, modelID, tmpl.ID+"-")
			if err != nil {
				t.Fatalf("Instantiate: %v", err)
			}
			wantCreated, wantSkipped := 0, 0
			for _, d := range tmpl.GuardrailDefinitions {
				if d.GuardrailParams.Guardrail == contentFilterKind {
					wantCreated++
				} else {
					wantSkipped++
				}
			}
			if len(result.Created) != wantCreated || len(result.Skipped) != wantSkipped {
				t.Fatalf("created=%d skipped=%d, want %d/%d", len(result.Created), len(result.Skipped), wantCreated, wantSkipped)
			}
			rows, err := store.ListGuardrails(context.Background())
			if err != nil {
				t.Fatalf("ListGuardrails: %v", err)
			}
			for _, row := range rows {
				if row.Enabled || row.Kind != keywordKind || row.FailureMode != "fail_closed" {
					t.Errorf("%s: enabled=%v kind=%q failure_mode=%q", row.Name, row.Enabled, row.Kind, row.FailureMode)
				}
				if strings.Contains(row.Config, "{{") {
					t.Errorf("%s: unresolved placeholder", row.Name)
				}
				var hooks []string
				if err := json.Unmarshal([]byte(row.EventHooks), &hooks); err != nil || len(hooks) == 0 {
					t.Errorf("%s: event_hooks=%q err=%v", row.Name, row.EventHooks, err)
				}
			}
			all, err := store.ListAllGuardrailBindings(context.Background())
			if err != nil || len(all) != 0 {
				t.Errorf("all bindings=%d err=%v", len(all), err)
			}
		})
	}
}
