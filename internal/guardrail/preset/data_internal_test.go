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

package preset

// 本文件是预置数据的一次性完整性校验：全部计数取自预置数据的实测值
// （见 docs/plans/2026-12-14-guardrail-design.md §内置护栏规格 0 与 §前置调研结论 19），
// 用来在数据被打包或转换出错时立刻失败，而不是等到运行期少匹配几条模式。

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// mustPatterns 读取嵌入的 patterns.json，失败即终止用例。
func mustPatterns(t *testing.T) []patternEntry {
	t.Helper()
	entries, err := loadPatterns()
	if err != nil {
		t.Fatalf("加载 patterns.json 失败: %v", err)
	}
	return entries
}

// mustTemplates 读取嵌入的 policy_templates.json，失败即终止用例。
func mustTemplates(t *testing.T) templateFile {
	t.Helper()
	tmpl, err := loadTemplates()
	if err != nil {
		t.Fatalf("加载 policy_templates.json 失败: %v", err)
	}
	return tmpl
}

// mustCategoryNames 读取分类数据集的分类名。
func mustCategoryNames(t *testing.T) []string {
	t.Helper()
	categories, err := loadCategoryNames()
	if err != nil {
		t.Fatalf("读取分类数据集失败: %v", err)
	}
	return categories
}

// TestEmbeddedPatternCounts 断言 15 条预置模式（14 条保留 + 本仓库新增 sk_api_key）的分布。
func TestEmbeddedPatternCounts(t *testing.T) {
	patterns := mustPatterns(t)
	if len(patterns) != 15 {
		t.Fatalf("patterns = %d, want 15", len(patterns))
	}

	var keywordPatterns, allowWordNumbersKey, withAction, withHoldback int
	for _, p := range patterns {
		if p.KeywordPattern != "" {
			keywordPatterns++
		}
		if p.AllowWordNumbers != nil {
			allowWordNumbersKey++
			if *p.AllowWordNumbers {
				t.Errorf("%s: 保留的模式里没有 allow_word_numbers=true 的条目", p.Name)
			}
		}
		if p.Action != "" {
			withAction++
		}
		if p.HoldbackChars > 0 {
			withHoldback++
		}
	}

	// au_tfn 是唯一带 keyword_pattern 的上下文型模式；allow_word_numbers 键与之同批出现。
	if keywordPatterns != 1 {
		t.Errorf("keyword_pattern = %d, want 1", keywordPatterns)
	}
	if allowWordNumbersKey != 1 {
		t.Errorf("allow_word_numbers 键出现 = %d, want 1", allowWordNumbersKey)
	}
	for _, p := range patterns {
		if (p.AllowWordNumbers != nil) != (p.KeywordPattern != "") {
			t.Errorf("%s: allow_word_numbers 键出现=%v 与 keyword_pattern 存在=%v 不一致",
				p.Name, p.AllowWordNumbers != nil, p.KeywordPattern != "")
		}
	}
	// 15 条都没有模式级 action 与 streaming_holdback_chars。
	if withAction != 0 {
		t.Errorf("patterns with action = %d, want 0", withAction)
	}
	if withHoldback != 0 {
		t.Errorf("patterns with streaming_holdback_chars = %d, want 0", withHoldback)
	}

	// 纯正则 = 15 - 1（上下文型）= 14；裁剪后不再有 RE2 不兼容的断言型模式。
	pure := 0
	for _, p := range patterns {
		if p.KeywordPattern != "" {
			continue
		}
		pure++
	}
	if pure != 14 {
		t.Errorf("pure regex patterns = %d, want 14", pure)
	}
}

// TestPatternMetadataComplete 断言每条模式都有名字、正则、分类与描述（UI 与审计都依赖它们）。
func TestPatternMetadataComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range mustPatterns(t) {
		if p.Name == "" || p.Pattern == "" || p.Category == "" || p.DisplayName == "" || p.Description == "" {
			t.Errorf("模式元数据不完整: %+v", p)
		}
		if seen[p.Name] {
			t.Errorf("预置名重复: %q", p.Name)
		}
		seen[p.Name] = true
	}
}

// TestEmbeddedTemplateCounts 断言 3 个模板、15 条定义与裁剪后的分布。
func TestEmbeddedTemplateCounts(t *testing.T) {
	templates := mustTemplates(t)
	if len(templates) != 3 {
		t.Fatalf("templates = %d, want 3", len(templates))
	}

	var (
		definitions        int
		contentFilter      int
		preCall            int
		prebuiltRefs       = map[string]bool{}
		customRegexes      int
		blockedWordsBlocks int
		redactionFormats   int
		categoryRefs       []categoryRef
	)
	for _, tmpl := range templates {
		if tmpl.ID == "" || tmpl.Title == "" {
			t.Errorf("模板元数据不完整: %+v", tmpl)
		}
		for _, def := range tmpl.GuardrailDefinitions {
			definitions++
			if def.GuardrailParams.Guardrail != "content_filter" {
				t.Errorf("未知 guardrail 类型: %q", def.GuardrailParams.Guardrail)
			} else {
				contentFilter++
			}
			if def.GuardrailParams.Mode != "pre_call" {
				t.Errorf("未知 mode: %q", def.GuardrailParams.Mode)
			} else {
				preCall++
			}
			for _, ref := range def.GuardrailParams.Patterns {
				switch ref.PatternType {
				case "prebuilt":
					prebuiltRefs[ref.PatternName] = true
				case "regex":
					customRegexes++
				default:
					t.Errorf("未知 pattern_type: %q", ref.PatternType)
				}
			}
			if def.GuardrailParams.BlockedWords != nil {
				blockedWordsBlocks++
			}
			if def.GuardrailParams.PatternRedactionFormat != "" {
				redactionFormats++
			}
			categoryRefs = append(categoryRefs, def.GuardrailParams.Categories...)
		}
	}

	if definitions != 15 {
		t.Errorf("guardrailDefinitions = %d, want 15", definitions)
	}
	if contentFilter != 15 {
		t.Errorf("content_filter 定义 = %d, want 15", contentFilter)
	}
	if preCall != 15 {
		t.Errorf("pre_call 定义 = %d, want 15", preCall)
	}
	if len(prebuiltRefs) != 15 {
		t.Errorf("被模板引用的 prebuilt 名 = %d, want 15", len(prebuiltRefs))
	}
	if customRegexes != 0 || blockedWordsBlocks != 0 {
		t.Errorf("自定义 regex = %d、blocked_words = %d, want 0 + 0", customRegexes, blockedWordsBlocks)
	}
	if redactionFormats != 3 {
		t.Errorf("pattern_redaction_format 出现 = %d, want 3", redactionFormats)
	}
	if len(categoryRefs) != 12 {
		t.Errorf("categories 引用 = %d, want 12", len(categoryRefs))
	}

	// 保留的模板只按分类名引用，不带 category_file。
	for _, ref := range categoryRefs {
		if ref.CategoryFile != "" {
			t.Errorf("分类 %q 带了未预期的 category_file: %q", ref.Category, ref.CategoryFile)
		}
	}

	// 15 个 prebuilt 名必须全部存在于 patterns.json，且恰好构成全部预置模式。
	known := map[string]bool{}
	for _, p := range mustPatterns(t) {
		known[p.Name] = true
	}
	for name := range prebuiltRefs {
		if !known[name] {
			t.Errorf("模板引用了不存在的 prebuilt 名: %q", name)
		}
	}
	if len(known) != len(prebuiltRefs) {
		t.Errorf("patterns.json 有 %d 条模式，模板只引用了 %d 条", len(known), len(prebuiltRefs))
	}
}

// TestEmbeddedCategoryDataCounts 断言 8 个分类文件与 8 个被引用分类名全部可解析。
func TestEmbeddedCategoryDataCounts(t *testing.T) {
	categories := mustCategoryNames(t)
	if len(categories) != 8 {
		t.Errorf("categories = %d, want 8", len(categories))
	}

	// 分类名由文件名反推，必须是纯净的标识符，避免运行时再做大小写或分隔符映射。
	identifier := regexp.MustCompile(`^[a-z0-9_]+$`)
	for _, name := range categories {
		if !identifier.MatchString(name) {
			t.Errorf("分类文件名不是合法标识符: %q", name)
		}
	}

	// 8 个被模板引用的分类名必须全部解析到数据文件，且与文件集合一致。
	referenced := map[string]bool{}
	for _, tmpl := range mustTemplates(t) {
		for _, def := range tmpl.GuardrailDefinitions {
			for _, ref := range def.GuardrailParams.Categories {
				referenced[ref.Category] = true
				if ref.CategoryFile != "" {
					// 归一化后不应再出现上游路径或 YAML 扩展名。
					if strings.Contains(ref.CategoryFile, "/content_filter_data/") || strings.HasSuffix(ref.CategoryFile, ".yaml") {
						t.Errorf("分类 %q 的 category_file 未归一化: %q", ref.Category, ref.CategoryFile)
					}
				}
				if _, ok := resolveCategoryFile(ref); !ok {
					t.Errorf("分类 %q 无法解析到数据文件 (category_file=%q)", ref.Category, ref.CategoryFile)
				}
			}
		}
	}
	if len(referenced) != 8 {
		t.Errorf("被模板引用的分类名 = %d, want 8", len(referenced))
	}
	for _, name := range categories {
		if !referenced[name] {
			t.Errorf("分类文件 %q 没有被任何模板引用", name)
		}
	}
}

// embeddedDataPathOK 判断一个嵌入路径是否属于允许的数据集。
// 抽成纯函数是为了可测：testdata/ 与许可/说明文件本来就不在 embed 里，若把判定直接写进
// WalkDir 回调，那些排除分支永远走不到、也就无法验证（审查 M1 指出的不可达断言）。
func embeddedDataPathOK(p string) error {
	if !strings.HasSuffix(p, ".json") {
		return fmt.Errorf("意外的嵌入文件（应为 JSON）: %q", p)
	}
	// 注意嵌入 FS 内的路径带 data/ 前缀，因此这里必须匹配 data/testdata/。
	if strings.HasPrefix(p, dataDir+"/testdata/") {
		return fmt.Errorf("测试数据被打进 embed: %q", p)
	}
	return nil
}

// TestEmbeddedSetExcludesNonDataFiles 断言 go:embed 的精确模式没有把脚本、许可与测试数据带进二进制。
func TestEmbeddedSetExcludesNonDataFiles(t *testing.T) {
	found := map[string]bool{}
	for _, root := range []fs.FS{presetData, categoryData} {
		err := fs.WalkDir(root, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			found[p] = true
			if err := embeddedDataPathOK(p); err != nil {
				t.Error(err)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("遍历嵌入数据失败: %v", err)
		}
	}

	// 逐项断言：应当被嵌入的都在，且已知的非数据文件都不在。
	for _, want := range []string{
		"data/patterns.json", "data/policy_templates.json", "data/policy_templates_zh.json",
	} {
		if !found[want] {
			t.Errorf("嵌入数据缺少 %q", want)
		}
	}
	for _, unwanted := range []string{
		"data/LICENSE.third-party-data", "data/README.md",
	} {
		if found[unwanted] {
			t.Errorf("非数据文件被打进 embed: %q", unwanted)
		}
	}
	if want := 3 + 8; len(found) != want {
		t.Errorf("嵌入文件数 = %d, want %d", len(found), want)
	}
}

// TestPolicyTemplatesLocalized 断言中文覆盖可按 zh-CN 读取，其他语言明确返回“无覆盖”。
func TestPolicyTemplatesLocalized(t *testing.T) {
	raw, ok, err := PolicyTemplatesLocalized("zh-CN")
	if err != nil || !ok {
		t.Fatalf("PolicyTemplatesLocalized(zh-CN) = ok:%v err:%v", ok, err)
	}
	var items []map[string]any
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatalf("解析中文覆盖文件失败: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("中文覆盖条目 = %d, want 3", len(items))
	}
	if _, ok, err := PolicyTemplatesLocalized("en"); err != nil || ok {
		t.Fatalf("PolicyTemplatesLocalized(en) = ok:%v err:%v, want 无覆盖", ok, err)
	}
}

// TestEmbeddedDataPathPredicate 验证排除判据本身（那些分支在真实 embed 集合里走不到）。
func TestEmbeddedDataPathPredicate(t *testing.T) {
	for _, p := range []string{
		"data/patterns.json",
		"data/policy_templates.json",
		"data/policy_templates_zh.json",
		"data/categories/harm_toxic_abuse.json",
		"data/categories/harmful_self_harm.json",
	} {
		if err := embeddedDataPathOK(p); err != nil {
			t.Errorf("%q 应被接受，却报错: %v", p, err)
		}
	}
	for _, p := range []string{
		"data/LICENSE.third-party-data",
		"data/README.md",
		"data/testdata/some.json",
		"data/categories/notes.txt",
	} {
		if err := embeddedDataPathOK(p); err == nil {
			t.Errorf("%q 应被拒绝，却通过了", p)
		}
	}
}
