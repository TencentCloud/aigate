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

// 本文件是预置模式库的行为测试：14 条保留模式的命中区间用例裁剪自数据源
// d0db042c6dd 的完整语料期望值（convert.py 生成），其余为通用契约测试。

import (
	"os"
	"strings"
	"testing"
)

// presetCases 是 15 条预置模式的命中/不命中语料，spans 为 UTF-8 字节偏移、左闭右开。
var presetCases = []struct {
	name, category, text string
	spans                [][2]int
}{
	{"amex", "Payment Card Patterns", "card 3782 822463 10005", [][2]int{{5, 22}}},
	{"amex", "Payment Card Patterns", "card 3782 8224 10005", nil},
	{"au_abn", "PII Patterns", "ABN 12 345 678 901", [][2]int{{4, 18}}},
	{"au_abn", "PII Patterns", "ABN 12345", nil},
	{"au_medicare", "PII Patterns", "Medicare 1234 56789 1", [][2]int{{9, 21}}},
	{"au_medicare", "PII Patterns", "Medicare 1234", nil},
	{"au_tfn", "PII Patterns", "TFN 123456789", [][2]int{{4, 13}}},
	{"au_tfn", "PII Patterns", "TFN number 123456789", [][2]int{{11, 20}}},
	{"au_tfn", "PII Patterns", "TFN １２３４５６７８", [][2]int{{4, 28}}},
	{"au_tfn", "PII Patterns", "TFN 1 234567890", nil},
	{"au_tfn", "PII Patterns", "TFN ① 123456789", nil},
	{"au_tfn", "PII Patterns", "TFN ² 123456789", nil},
	{"au_tfn", "PII Patterns", "TFN １ 234567890", nil},
	{"au_tfn", "PII Patterns", "TFN ٣ 123456789", nil},
	{"au_tfn", "PII Patterns", "TFN: please refer to reference number 123456789", nil},
	{"au_tfn", "PII Patterns", "order 123456789", nil},
	{"aws_access_key", "Credential Patterns", "key AKIAIOSFODNN7EXAMPLE here", [][2]int{{4, 24}}},
	{"aws_access_key", "Credential Patterns", "key akiaiosfodnn7example here", [][2]int{{4, 24}}},
	{"aws_access_key", "Credential Patterns", "key AKIASHORTVALUE here", nil},
	{"aws_secret_key", "Credential Patterns", "secret wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY here", [][2]int{{7, 47}}},
	{"aws_secret_key", "Credential Patterns", "secret shortvalue here", nil},
	{"credit_card", "Payment Card Patterns", "cards 4111111111111111 and 378282246310005", [][2]int{{6, 22}, {27, 42}}},
	{"credit_card", "Payment Card Patterns", "card 1234 5678 9012 3456", nil},
	{"discover", "Payment Card Patterns", "card 6011-1111-1111-1117", [][2]int{{5, 24}}},
	{"discover", "Payment Card Patterns", "card 6011-1111-1111", nil},
	{"generic_api_key", "Credential Patterns", "APIKEY: abcdefghijklmnopqrstuvwxyz", [][2]int{{0, 34}}},
	{"generic_api_key", "Credential Patterns", "api_key=short", nil},
	{"generic_api_key", "Credential Patterns", "API KEY: abcdefghijklmnopqrstuvwxyz", nil},
	{"sk_api_key", "Credential Patterns", "key sk-abcdefghijklmnop_0123456789-xyz here", [][2]int{{4, 38}}},
	{"sk_api_key", "Credential Patterns", "key sk-abcdefghijklmno here", nil},
	{"github_token", "Credential Patterns", "token ghp_16C7e42F292c6912E7710c838347Ae178B4a here", [][2]int{{6, 46}}},
	{"github_token", "Credential Patterns", "token ghp_16C7e42F292c6912E7710c838347Ae178B here", nil},
	{"iban", "Payment Card Patterns", "IBAN DE89370400440532013000", [][2]int{{5, 27}}},
	{"iban", "Payment Card Patterns", "IBAN DE89", nil},
	{"mastercard", "Payment Card Patterns", "card 5500-0000-0000-0004", [][2]int{{5, 24}}},
	{"mastercard", "Payment Card Patterns", "card 1234 5678 9012 3456", nil},
	{"slack_token", "Credential Patterns", "token xoxb-1234567890-1234567890-aaaaaaaaaaaaaaaaaaaaaaaa here", [][2]int{{6, 57}}},
	{"slack_token", "Credential Patterns", "token xoxb-short here", nil},
	{"visa", "Payment Card Patterns", "card 4111 1111 1111 1111", [][2]int{{5, 24}}},
	{"visa", "Payment Card Patterns", "card 4111-1111-1111-1111", [][2]int{{5, 24}}},
	{"visa", "Payment Card Patterns", "café4111111111111111", nil},
	{"visa", "Payment Card Patterns", "card 4111 1111 1111 (too short)", nil},
}

// TestPresetMatchesExpectations 逐条比对保留模式的命中区间与分类元数据。
func TestPresetMatchesExpectations(t *testing.T) {
	covered := map[string]bool{}
	hits := map[string]int{}
	misses := map[string]int{}
	for _, c := range presetCases {
		covered[c.name] = true
		m, ok := Lookup(c.name)
		if !ok {
			t.Errorf("预置 %q 不存在", c.name)
			continue
		}
		if m.Name() != c.name {
			t.Errorf("Lookup(%q).Name() = %q", c.name, m.Name())
		}
		if m.Category() != c.category {
			t.Errorf("%s: Category() = %q, want %q", c.name, m.Category(), c.category)
		}
		got := m.FindAll(c.text)
		matched := len(got) == len(c.spans)
		if matched {
			for i := range got {
				if got[i].Start != c.spans[i][0] || got[i].End != c.spans[i][1] {
					matched = false
					break
				}
			}
		}
		if !matched {
			t.Errorf("%s: FindAll(%q) = %v, want %v", c.name, c.text, got, c.spans)
		}
		if len(c.spans) > 0 {
			hits[c.name]++
		} else {
			misses[c.name]++
		}
	}
	for _, name := range Names() {
		if !covered[name] {
			t.Errorf("预置 %q 没有出现在语料里", name)
		}
		if hits[name] == 0 || misses[name] == 0 {
			t.Errorf("预置 %q 缺少命中(%d)或不命中(%d)样例", name, hits[name], misses[name])
		}
	}
}

// TestPresetSpanContract 断言 FindAll 的返回契约：字节偏移、按起点升序、互不重叠、不越界、每次新切片。
func TestPresetSpanContract(t *testing.T) {
	text := "SSN: 123-45-6789, card 4111 1111 1111 1111, mail a@b.co, then 123-45-6789 again"
	for _, name := range Names() {
		m, _ := Lookup(name)
		first := m.FindAll(text)
		second := m.FindAll(text)
		if len(first) != len(second) {
			t.Fatalf("%s: 两次调用结果长度不同", name)
		}
		for i := range first {
			if first[i] != second[i] {
				t.Fatalf("%s: 两次调用结果不同: %v vs %v", name, first, second)
			}
		}
		// 返回值不得与内部缓冲共享：改写调用方拿到的切片后再次调用必须不变。
		if len(second) > 0 {
			original := second[0]
			second[0] = Span{Start: -1, End: -1}
			third := m.FindAll(text)
			if len(third) != len(first) || third[0] != first[0] {
				t.Fatalf("%s: FindAll 复用了内部切片", name)
			}
			_ = original
		}

		prevEnd := -1
		for _, sp := range first {
			if sp.Start < 0 || sp.End > len(text) || sp.Start >= sp.End {
				t.Fatalf("%s: 非法区间 %v (len=%d)", name, sp, len(text))
			}
			if sp.Start < prevEnd {
				t.Fatalf("%s: 区间未按起点排序或重叠: %v", name, first)
			}
			prevEnd = sp.End
		}
	}
}

// TestContextualPatternRejectsBareHit 覆盖唯一的上下文型模式 au_tfn：
// 模式本身命中（任意 8-9 位数字），但上下文关键词缺失或太远时必须不命中。
func TestContextualPatternRejectsBareHit(t *testing.T) {
	m, ok := Lookup("au_tfn")
	if !ok {
		t.Fatal("预置 au_tfn 不存在")
	}
	if got := m.FindAll("TFN 123456789"); len(got) == 0 {
		t.Errorf("TFN 123456789: got %v, want 命中", got)
	}
	if got := m.FindAll("order 123456789"); len(got) != 0 {
		t.Errorf("order 123456789: got %v, want 不命中", got)
	}
}

// TestContextRejectsGapWithDigits 覆盖 _gap_text_allowed 的三条分支：
// 间隔为空/无数字且词数 <= 1 通过；间隔含数字否决；间隔词数 > 1 否决。
func TestContextRejectsGapWithDigits(t *testing.T) {
	m, ok := Lookup("au_tfn")
	if !ok {
		t.Fatal("预置 au_tfn 不存在")
	}
	// 关键词与值相邻（间隔仅空白）→ 通过。
	if got := m.FindAll("TFN 123456789"); len(got) != 1 {
		t.Errorf("TFN 123456789: got %v, want 命中", got)
	}
	// 间隔一个词 → 通过（len(words) == 1）。
	if got := m.FindAll("TFN number 123456789"); len(got) != 1 {
		t.Errorf("TFN number 123456789: got %v, want 命中", got)
	}
	// 间隔含数字 → 否决。
	if got := m.FindAll("TFN 1 234567890"); len(got) != 0 {
		t.Errorf("TFN 1 234567890: got %v, want 不命中（间隔含数字）", got)
	}
	// 间隔词数 > 1 → 否决。
	if got := m.FindAll("TFN: please refer to reference number 123456789"); len(got) != 0 {
		t.Errorf("间隔太远: got %v, want 不命中", got)
	}
}

// TestLookupAndNames 断言按名字解析与排序后的名字列表。
func TestLookupAndNames(t *testing.T) {
	names := Names()
	if len(names) != 15 {
		t.Fatalf("Names() = %d, want 15", len(names))
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			t.Fatalf("Names() 未按字典序排序: %q >= %q", names[i-1], names[i])
		}
	}
	for _, name := range names {
		m, ok := Lookup(name)
		if !ok {
			t.Errorf("Lookup(%q) = false, want true", name)
		}
		if m.Name() != name {
			t.Errorf("Lookup(%q).Name() = %q", name, m.Name())
		}
	}
	if _, ok := Lookup("no_such_preset"); ok {
		t.Error("Lookup(no_such_preset) = true, want false")
	}
	names[0] = "mutated"
	if Names()[0] == "mutated" {
		t.Error("Names() 返回了内部切片，调用方可改写")
	}
}

// TestConcurrentFindAll 断言 FindAll 可被多请求并发调用（-race 下运行）。
func TestConcurrentFindAll(t *testing.T) {
	text := "SSN 123-45-6789 and card 4111111111111111 and mail a@b.co"
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 50; j++ {
				for _, name := range Names() {
					m, _ := Lookup(name)
					_ = m.FindAll(text)
				}
			}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}
}

// TestFindFromLongInputNoStackOverflow 回归 P1：findFrom 曾按字节递归推进候选起点，
// Go 没有尾调用优化，长数字串会让调用栈持续加深直至进程崩溃；改为循环后必须稳定返回。
func TestFindFromLongInputNoStackOverflow(t *testing.T) {
	// 16 MiB 连续数字：旧实现递归深度可达千万级，必然触发栈溢出致命错误。
	text := strings.Repeat("1", 16<<20)
	// au_abn 是纯数字边界模式，aws_secret_key 是连续单词字符模式；
	// 两者都会在去掉 \b 后命中首个起点，又因边界不成立而逐位回退。
	for _, name := range []string{"au_abn", "aws_secret_key"} {
		m, ok := Lookup(name)
		if !ok {
			t.Fatalf("预置 %q 不存在", name)
		}
		if got := m.FindAll(text); len(got) != 0 {
			t.Errorf("%s: 连续数字长串不应命中，got %v", name, got[:min(len(got), 3)])
		}
	}
}

// TestFindFromLongInputBoundarySemantics 回归：长输入下边界成功/失败语义保持不变。
func TestFindFromLongInputBoundarySemantics(t *testing.T) {
	m, ok := Lookup("visa")
	if !ok {
		t.Fatal("预置 visa 不存在")
	}
	const card = "4111111111111111"
	const prefix = 1 << 20
	// 前缀数字与卡号紧邻，起点前缀边界不成立 → 不命中。
	if got := m.FindAll(strings.Repeat("1", prefix) + card); len(got) != 0 {
		t.Errorf("缺前缀边界不应命中，got %v", got)
	}
	// 长数字前缀后隔一个空格，边界成立 → 命中且偏移正确。
	got := m.FindAll(strings.Repeat("1", prefix) + " " + card)
	if len(got) != 1 || got[0] != (Span{Start: prefix + 1, End: prefix + 1 + len(card)}) {
		t.Errorf("长数字前缀后应命中 [%d,%d)，got %v", prefix+1, prefix+1+len(card), got)
	}
}

// TestProvenanceFiles 断言归属件齐全（LICENSE 全文、README 来源、NOTICE 段落）。
func TestProvenanceFiles(t *testing.T) {
	license, err := os.ReadFile("data/LICENSE.third-party-data")
	if err != nil {
		t.Fatalf("缺少 data/LICENSE.third-party-data: %v", err)
	}
	for _, want := range []string{"MIT License", "Copyright (c) 2023 Berri AI"} {
		if !strings.Contains(string(license), want) {
			t.Errorf("LICENSE.third-party-data 缺少 %q", want)
		}
	}
	readme, err := os.ReadFile("data/README.md")
	if err != nil {
		t.Fatalf("缺少 data/README.md: %v", err)
	}
	for _, want := range []string{"d0db042c6dd", "15 条模式", "8 个分类", "3 个模板"} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("README.md 缺少 %q", want)
		}
	}
	notice, err := os.ReadFile("../../../NOTICE")
	if err == nil {
		if !strings.Contains(string(notice), "licensed under the MIT License") {
			t.Error("NOTICE 缺少 MIT 归属段落")
		}
	}
}

// TestClassTranslation 覆盖 Python 类转义到 RE2 的编译期替换。
func TestClassTranslation(t *testing.T) {
	cases := []struct {
		pattern string
		text    string
		want    bool
	}{
		{`\d`, "٣", true},          // Arabic-Indic digit
		{`\d{2}`, "９９", true},      // fullwidth digits
		{`[\dXx]`, "٣", true},      // 字符类内部的 \d
		{`\s`, "\u00a0", true},     // no-break space
		{`[\s.-]`, "\u00a0", true}, // 字符类内部的 \s
		{`\w`, "é", true},
		{`\w`, "-", false},
		{`[^\d]`, "5", false},
		{`a\.b`, "a.b", true}, // 普通转义不受影响
	}
	for _, c := range cases {
		got := newBoundaryPattern("test", c.pattern).fullMatch(c.text)
		if got != c.want {
			t.Errorf("pattern %q on %q = %v, want %v", c.pattern, c.text, got, c.want)
		}
	}
}

// TestBranchBoundaryInvariants 断言边界重放的前提：15 条模式的  只出现在分支首/尾。
// 这条不变式在 newBoundaryPattern 里 panic 校验，这里正向确认全部模式都能构造成功。
func TestBranchBoundaryInvariants(t *testing.T) {
	for _, name := range Names() {
		if _, ok := Lookup(name); !ok {
			t.Fatalf("预置 %q 无法构造", name)
		}
	}
}

// TestMatcherMetadata 钉住 /kinds 与 /presets 需要的两个导出元数据：
// description 与 patterns.json 逐字一致，Contextual() 恰好覆盖 1 条上下文型。
func TestMatcherMetadata(t *testing.T) {
	entries, err := loadPatterns()
	if err != nil {
		t.Fatalf("loadPatterns: %v", err)
	}
	byName := make(map[string]patternEntry, len(entries))
	for _, e := range entries {
		byName[e.Name] = e
	}
	contextual := 0
	declared := 0
	for _, name := range Names() {
		m, ok := Lookup(name)
		if !ok {
			t.Fatalf("Lookup(%q) 失败", name)
		}
		want, ok := byName[name]
		if !ok {
			t.Fatalf("预置 %q 不在 patterns.json 里", name)
		}
		if m.Description() != want.Description {
			t.Errorf("%s: Description() = %q, want %q", name, m.Description(), want.Description)
		}
		if want.KeywordPattern != "" {
			declared++
		}
		if m.Contextual() {
			contextual++
		}
		if m.Contextual() != (want.KeywordPattern != "") {
			t.Errorf("%s: Contextual() = %v, keyword_pattern 存在 = %v",
				name, m.Contextual(), want.KeywordPattern != "")
		}
	}
	if len(Names()) != 15 || declared != 1 || contextual != 1 {
		t.Fatalf("元数据覆盖：共 %d 条、数据声明上下文型 %d 条、Contextual()=true %d 条，want 15/1/1",
			len(Names()), declared, contextual)
	}
}
