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

package proxy

// 本文件用同包白盒测试钉住 llm 策略（大模型路由）：
// 描述字段与默认值、配置校验与规范化、读取侧默认值补齐、单候选短路、
// 非 chat 请求回退首个已定价候选、题面组装与截断、choice JSON 容错解析、
// 未知 choice/非法 JSON 不打开熔断、熔断打开跳过调用、调用失败打开熔断、
// Breaker 为 nil 可正常工作。

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"aigate/internal/model"
)

// stubChat 是 ChatCaller 的测试桩：记录最后一次调用参数与累计调用次数，返回预设 content 或 err。
type stubChat struct {
	calls   int
	modelID uint
	system  string
	user    string
	timeout time.Duration
	content string
	err     error
}

func (c *stubChat) RouteChat(
	_ context.Context, _ uint, modelID uint,
	systemPrompt, userPrompt string, timeout time.Duration,
) (string, error) {
	c.calls++
	c.modelID = modelID
	c.system = systemPrompt
	c.user = userPrompt
	c.timeout = timeout
	if c.err != nil {
		return "", c.err
	}
	return c.content, nil
}

// stubBreaker 是 BreakerSource 的测试桩：记录 Allow 结果、Fail 的次数与冷却时长、Succeed 的次数。
type stubBreaker struct {
	allow        bool
	allowCalls   int
	failCalls    int
	failID       uint
	failCooldown time.Duration
	succeedCalls int
}

func (b *stubBreaker) Allow(uint) bool {
	b.allowCalls++
	return b.allow
}

func (b *stubBreaker) Fail(serviceModelID uint, cooldown time.Duration) {
	b.failCalls++
	b.failID = serviceModelID
	b.failCooldown = cooldown
}

func (b *stubBreaker) Succeed(uint) {
	b.succeedCalls++
}

// llmTestInput 是 llm 策略用例的公共 RouteInput：三个候选 a/b/c（id 1/2/3，priority 0/1/2），
// 服务模型 ID=3，最新人类输入 "please refactor"，系统提示 "be brief"。
func llmTestInput() RouteInput {
	return RouteInput{
		ServiceModel: &model.AIModel{ID: 3},
		Candidates: []model.Candidate{
			{ProviderModelID: 1, ModelID: "a", Priority: 0},
			{ProviderModelID: 2, ModelID: "b", Priority: 1},
			{ProviderModelID: 3, ModelID: "c", Priority: 2},
		},
		Request: RequestShape{SystemPrompt: "be brief", LatestAsk: "please refactor"},
		Now:     costNow,
	}
}

// llmTestPrices 让候选 id 1 最便宜、2 中等、3 最贵（与 llmTestInput 候选顺序一致）。
func llmTestPrices() staticPrices {
	return staticPrices{nanos: map[uint]int64{
		1: costCheap, 2: costMid, 3: costPricey,
	}}
}

func TestLLMStrategyDescribe(t *testing.T) {
	d := llmStrategy{}.Describe()
	if d.Name != "llm" || d.Title != "LLM routing" || d.Category != StrategyCategoryAuto {
		t.Fatalf("descriptor = %+v, want name=llm title=LLM routing category=auto", d)
	}
	keys := make([]string, 0, len(d.Fields))
	for _, f := range d.Fields {
		keys = append(keys, f.Key)
	}
	wantKeys := []string{"llm_model_id", "max_candidates", "max_chars", "timeout_ms", "cooldown_seconds"}
	if strings.Join(keys, ",") != strings.Join(wantKeys, ",") {
		t.Fatalf("field keys = %v, want %v", keys, wantKeys)
	}
	var modelField *StrategyConfigField
	for i := range d.Fields {
		if d.Fields[i].Key == "llm_model_id" {
			modelField = &d.Fields[i]
		}
	}
	if modelField == nil {
		t.Fatal("llm_model_id field is missing")
	}
	if modelField.Type != "model" || modelField.ModelMode != "chat" || !modelField.Required || modelField.Title != "LLM model" {
		t.Fatalf("llm_model_id field = %+v, want type=model model_mode=chat required title=LLM model", modelField)
	}
	wantDefaults := map[string]any{
		"max_candidates": 8, "max_chars": 8000, "timeout_ms": 3000, "cooldown_seconds": 30,
	}
	for _, f := range d.Fields {
		want, ok := wantDefaults[f.Key]
		if !ok {
			continue
		}
		if f.Default != want {
			t.Errorf("field %q default = %v, want %v", f.Key, f.Default, want)
		}
		if f.Min == nil || *f.Min != 1 {
			t.Errorf("field %q min = %v, want 1", f.Key, f.Min)
		}
	}
}

func TestLLMValidateConfig(t *testing.T) {
	s := llmStrategy{}

	t.Run("normalizes defaults", func(t *testing.T) {
		got, err := s.ValidateConfig(context.Background(), `{"llm_model_id":5}`)
		if err != nil {
			t.Fatalf("ValidateConfig: %v", err)
		}
		var cfg llmConfig
		if err := json.Unmarshal(got, &cfg); err != nil {
			t.Fatalf("decode normalized config: %v", err)
		}
		want := llmConfig{LLMModelID: 5, MaxCandidates: 8, MaxChars: 8000, TimeoutMs: 3000, CooldownSeconds: 30}
		if cfg != want {
			t.Fatalf("normalized config = %+v, want %+v (raw %s)", cfg, want, got)
		}
		if !strings.Contains(string(got), `"max_candidates":8`) || !strings.Contains(string(got), `"max_chars":8000`) ||
			!strings.Contains(string(got), `"timeout_ms":3000`) || !strings.Contains(string(got), `"cooldown_seconds":30`) {
			t.Fatalf("normalized config = %s, want all default fields written", got)
		}
	})

	t.Run("explicit zero fills defaults", func(t *testing.T) {
		got, err := s.ValidateConfig(context.Background(), `{"llm_model_id":5,"max_candidates":0}`)
		if err != nil {
			t.Fatalf("ValidateConfig: %v", err)
		}
		var cfg llmConfig
		if err := json.Unmarshal(got, &cfg); err != nil {
			t.Fatalf("decode normalized config: %v", err)
		}
		if cfg.MaxCandidates != 8 {
			t.Fatalf("max_candidates = %d, want 8", cfg.MaxCandidates)
		}
	})

	t.Run("rejects invalid configs", func(t *testing.T) {
		cases := []struct {
			name     string
			raw      string
			contains string
		}{
			{"missing llm_model_id", `{}`, "llm_model_id is required"},
			{"empty config", ``, "llm_model_id is required"},
			{"zero llm_model_id", `{"llm_model_id":0}`, "llm_model_id is required"},
			{"unknown field", `{"llm_model_id":5,"bogus":1}`, "unknown field"},
			{"negative max_candidates", `{"llm_model_id":5,"max_candidates":-1}`, "max_candidates must not be negative"},
			{"negative max_chars", `{"llm_model_id":5,"max_chars":-1}`, "max_chars must not be negative"},
			{"negative timeout", `{"llm_model_id":5,"timeout_ms":-1}`, "timeout_ms must not be negative"},
			{"negative cooldown", `{"llm_model_id":5,"cooldown_seconds":-1}`, "cooldown_seconds must not be negative"},
			{"literal null", `null`, "JSON object"},
			{"top-level array", `[]`, ""},
			{"top-level string", `"x"`, ""},
			{"top-level number", `1`, ""},
			{"trailing data", `{"llm_model_id":5} {}`, "unexpected data after JSON object"},
			{"malformed", `{not json`, ""},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, err := s.ValidateConfig(context.Background(), tc.raw)
				if err == nil {
					t.Fatalf("ValidateConfig(%q) = %s, want error", tc.raw, got)
				}
				if !strings.HasPrefix(err.Error(), "invalid config:") {
					t.Fatalf("error = %q, want prefix %q", err.Error(), "invalid config:")
				}
				if tc.contains != "" && !strings.Contains(err.Error(), tc.contains) {
					t.Fatalf("error = %q, want it to contain %q", err.Error(), tc.contains)
				}
			})
		}
	})
}

func TestLLMSelectSingleCandidate(t *testing.T) {
	chat := &stubChat{content: `{"choice":"a"}`}
	br := &stubBreaker{allow: true}
	in := RouteInput{
		Candidates: []model.Candidate{{ProviderModelID: 1, ModelID: "a"}},
		Request:    RequestShape{LatestAsk: "please refactor"},
	}
	res, err := llmStrategy{}.Select(context.Background(), json.RawMessage(`{"llm_model_id":7}`), in,
		StrategyDeps{Prices: llmTestPrices(), Chat: chat, Breaker: br})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if res.ProviderModelID != 1 || res.Cause != "single_candidate" {
		t.Fatalf("result = %+v, want id=1 cause=single_candidate", res)
	}
	if chat.calls != 0 {
		t.Fatalf("chat calls = %d, want 0 for a single candidate", chat.calls)
	}
	if br.allowCalls != 0 || br.failCalls != 0 || br.succeedCalls != 0 {
		t.Fatalf("breaker calls = allow:%d fail:%d succeed:%d, want none", br.allowCalls, br.failCalls, br.succeedCalls)
	}
}

func TestLLMSelectNonChatReturnsFirstPriced(t *testing.T) {
	chat := &stubChat{content: `{"choice":"b"}`}
	br := &stubBreaker{allow: true}
	in := RouteInput{
		Candidates: []model.Candidate{
			{ProviderModelID: 1, ModelID: "a", Priority: 0},
			{ProviderModelID: 2, ModelID: "b", Priority: 1},
		},
		// 嵌入入口：input 不是人类输入，LatestAsk 为空。
		Request: requestShapeForKind(map[string]any{"input": "embed"}, KindEmbedding),
		Now:     costNow,
	}
	res, err := llmStrategy{}.Select(context.Background(), json.RawMessage(`{"llm_model_id":7}`), in,
		StrategyDeps{Prices: llmTestPrices(), Chat: chat, Breaker: br})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if res.ProviderModelID != 1 {
		t.Fatalf("ProviderModelID = %d, want priced[0] = 1", res.ProviderModelID)
	}
	if res.Cause != "non-chat request" {
		t.Fatalf("Cause = %q, want non-chat request", res.Cause)
	}
	if chat.calls != 0 {
		t.Fatalf("chat calls = %d, want 0 for a non-chat request", chat.calls)
	}
}

func TestLLMSelectUsesChatChoice(t *testing.T) {
	chat := &stubChat{content: `{"choice":"b"}`}
	br := &stubBreaker{allow: true}
	in := llmTestInput()
	cfg := json.RawMessage(`{"llm_model_id":7,"max_candidates":2,"timeout_ms":1234}`)
	res, err := llmStrategy{}.Select(context.Background(), cfg, in,
		StrategyDeps{Prices: llmTestPrices(), Chat: chat, Breaker: br})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if res.ProviderModelID != 2 || res.Cause != "llm_route" {
		t.Fatalf("result = %+v, want id=2 cause=llm_route", res)
	}
	if chat.calls != 1 {
		t.Fatalf("chat calls = %d, want 1", chat.calls)
	}
	if chat.modelID != 7 {
		t.Fatalf("chat modelID = %d, want 7", chat.modelID)
	}
	if chat.timeout != 1234*time.Millisecond {
		t.Fatalf("chat timeout = %v, want 1234ms", chat.timeout)
	}
	if !strings.Contains(chat.system, "choice") || !strings.Contains(chat.system, "JSON") {
		t.Fatalf("chat system = %q, want it to mention JSON and choice", chat.system)
	}
	for _, want := range []string{"be brief", "please refactor", "a", "b"} {
		if !strings.Contains(chat.user, want) {
			t.Fatalf("chat user = %q, want it to contain %q", chat.user, want)
		}
	}
	// 第三个候选（c，值 "c"）被 max_candidates 截断：用完整候选行判断，避免误匹配其它文本中的字符 c。
	if strings.Contains(chat.user, "c (") || strings.Contains(chat.user, "- c") {
		t.Fatalf("chat user = %q, want the truncated candidate c to be absent", chat.user)
	}
	if br.succeedCalls != 1 || br.failCalls != 0 {
		t.Fatalf("breaker calls = fail:%d succeed:%d, want succeed once", br.failCalls, br.succeedCalls)
	}
}

func TestLLMSelectFillsDefaultTimeout(t *testing.T) {
	chat := &stubChat{content: `{"choice":"a"}`}
	in := llmTestInput()
	res, err := llmStrategy{}.Select(context.Background(), json.RawMessage(`{"llm_model_id":7}`), in,
		StrategyDeps{Prices: llmTestPrices(), Chat: chat})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if res.ProviderModelID != 1 {
		t.Fatalf("ProviderModelID = %d, want 1", res.ProviderModelID)
	}
	if chat.timeout != 3000*time.Millisecond {
		t.Fatalf("chat timeout = %v, want 3000ms (read-side default must be filled)", chat.timeout)
	}
}

func TestLLMSelectTruncatesPromptByMaxChars(t *testing.T) {
	chat := &stubChat{content: `{"choice":"b"}`}
	in := llmTestInput()
	in.Request = RequestShape{LatestAsk: "prefix-UNIQUE_TAIL_TOKEN"}
	cfg := json.RawMessage(`{"llm_model_id":7,"max_chars":10}`)
	if _, err := (llmStrategy{}).Select(context.Background(), cfg, in,
		StrategyDeps{Prices: llmTestPrices(), Chat: chat}); err != nil {
		t.Fatalf("Select: %v", err)
	}
	if strings.Contains(chat.user, "UNIQUE_TAIL_TOKEN") {
		t.Fatalf("chat user = %q, want the ask to be truncated by max_chars", chat.user)
	}
	if !strings.Contains(chat.user, "prefix") {
		t.Fatalf("chat user = %q, want it to keep the prefix of the ask", chat.user)
	}
	// 截断只作用于请求文本，候选列表仍保留全部候选。
	if !strings.Contains(chat.user, "b") {
		t.Fatalf("chat user = %q, want candidate list to remain", chat.user)
	}
}

func TestLLMSelectParsesFencedChoice(t *testing.T) {
	chat := &stubChat{content: "```json\n{\"choice\":\"b\"}\n```"}
	in := llmTestInput()
	res, err := llmStrategy{}.Select(context.Background(), json.RawMessage(`{"llm_model_id":7}`), in,
		StrategyDeps{Prices: llmTestPrices(), Chat: chat})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if res.ProviderModelID != 2 || res.Cause != "llm_route" {
		t.Fatalf("result = %+v, want id=2 cause=llm_route", res)
	}
}

func TestLLMSelectUnknownChoiceAndInvalidJSON(t *testing.T) {
	for _, content := range []string{`{"choice":"nope"}`, `not json`, `{}`} {
		t.Run(content, func(t *testing.T) {
			chat := &stubChat{content: content}
			br := &stubBreaker{allow: true}
			in := llmTestInput()
			_, err := llmStrategy{}.Select(context.Background(), json.RawMessage(`{"llm_model_id":7}`), in,
				StrategyDeps{Prices: llmTestPrices(), Chat: chat, Breaker: br})
			if err == nil {
				t.Fatalf("Select(content=%q) error = nil, want error", content)
			}
			if chat.calls != 1 {
				t.Fatalf("chat calls = %d, want 1", chat.calls)
			}
			if br.succeedCalls != 1 {
				t.Fatalf("breaker succeed calls = %d, want 1 (call itself succeeded)", br.succeedCalls)
			}
			if br.failCalls != 0 {
				t.Fatalf("breaker fail calls = %d, want 0 (unknown choice must not open the breaker)", br.failCalls)
			}
		})
	}
}

func TestLLMSelectBreakerOpenSkipsChat(t *testing.T) {
	chat := &stubChat{content: `{"choice":"b"}`}
	br := &stubBreaker{allow: false}
	in := llmTestInput()
	_, err := llmStrategy{}.Select(context.Background(), json.RawMessage(`{"llm_model_id":7}`), in,
		StrategyDeps{Prices: llmTestPrices(), Chat: chat, Breaker: br})
	if err == nil {
		t.Fatal("Select with open breaker error = nil, want error")
	}
	if chat.calls != 0 {
		t.Fatalf("chat calls = %d, want 0 when the breaker is open", chat.calls)
	}
	if br.allowCalls != 1 {
		t.Fatalf("breaker allow calls = %d, want 1", br.allowCalls)
	}
}

func TestLLMSelectFailureOpensBreaker(t *testing.T) {
	t.Run("default cooldown", func(t *testing.T) {
		chat := &stubChat{err: errors.New("judge down")}
		br := &stubBreaker{allow: true}
		in := llmTestInput()
		_, err := llmStrategy{}.Select(context.Background(), json.RawMessage(`{"llm_model_id":7}`), in,
			StrategyDeps{Prices: llmTestPrices(), Chat: chat, Breaker: br})
		if err == nil {
			t.Fatal("Select on chat error = nil, want error")
		}
		if br.failCalls != 1 {
			t.Fatalf("breaker fail calls = %d, want 1", br.failCalls)
		}
		if br.failID != 3 || br.failCooldown != 30*time.Second {
			t.Fatalf("breaker fail = (id=%d, cooldown=%v), want (3, 30s)", br.failID, br.failCooldown)
		}
		if br.succeedCalls != 0 {
			t.Fatalf("breaker succeed calls = %d, want 0", br.succeedCalls)
		}
	})

	t.Run("configured cooldown", func(t *testing.T) {
		chat := &stubChat{err: errors.New("judge down")}
		br := &stubBreaker{allow: true}
		in := llmTestInput()
		_, err := llmStrategy{}.Select(context.Background(),
			json.RawMessage(`{"llm_model_id":7,"cooldown_seconds":7}`), in,
			StrategyDeps{Prices: llmTestPrices(), Chat: chat, Breaker: br})
		if err == nil {
			t.Fatal("Select on chat error = nil, want error")
		}
		if br.failID != 3 || br.failCooldown != 7*time.Second {
			t.Fatalf("breaker fail = (id=%d, cooldown=%v), want (3, 7s)", br.failID, br.failCooldown)
		}
	})
}

func TestLLMSelectNilBreakerAllowed(t *testing.T) {
	chat := &stubChat{content: `{"choice":"b"}`}
	in := llmTestInput()
	res, err := llmStrategy{}.Select(context.Background(), json.RawMessage(`{"llm_model_id":7}`), in,
		StrategyDeps{Prices: llmTestPrices(), Chat: chat})
	if err != nil {
		t.Fatalf("Select: %v", err)
	}
	if res.ProviderModelID != 2 || res.Cause != "llm_route" {
		t.Fatalf("result = %+v, want id=2 cause=llm_route", res)
	}
	if chat.calls != 1 {
		t.Fatalf("chat calls = %d, want 1", chat.calls)
	}
}

func TestLLMSelectNilChatReturnsError(t *testing.T) {
	in := llmTestInput()
	_, err := llmStrategy{}.Select(context.Background(), json.RawMessage(`{"llm_model_id":7}`), in,
		StrategyDeps{Prices: llmTestPrices()})
	if err == nil {
		t.Fatal("Select with nil Chat error = nil, want error")
	}
}
