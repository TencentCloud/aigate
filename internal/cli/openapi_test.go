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

package cli_test

import (
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	"aigate/internal/version"
)

// openapiOp 是 docs/openapi.yaml 里的一个端点操作：方法 + 路径模板。
type openapiOp struct {
	method string
	path   string
}

// openapiAdminOpRe 抽取 openapi 路径块下的方法行（4 空格缩进）。
var (
	openapiPathRe = regexp.MustCompile(`^  (/\S+):\s*$`)
	openapiOpRe   = regexp.MustCompile(`^    (get|post|put|delete|patch):\s*$`)
)

// parseOpenAPIConsoleOps 读取 docs/openapi.yaml，返回 CLI 应覆盖的控制面操作：
// 管理面 /admin/*、用户面 /api/user/*，以及 /healthz、/version、/metrics。数据面 /v1/* 与
// 数据面 MCP 入口（/mcp*）不封装为 aigatectl 命令。
func parseOpenAPIConsoleOps(t *testing.T) []openapiOp {
	t.Helper()
	data, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatalf("读 docs/openapi.yaml 失败: %v", err)
	}
	var ops []openapiOp
	cur := ""
	for _, line := range strings.Split(string(data), "\n") {
		if m := openapiPathRe.FindStringSubmatch(line); m != nil {
			cur = m[1]
			continue
		}
		m := openapiOpRe.FindStringSubmatch(line)
		if m == nil || cur == "" {
			continue
		}
		if !strings.HasPrefix(cur, "/admin/") && !strings.HasPrefix(cur, "/api/user/") &&
			cur != "/healthz" && cur != "/version" && cur != "/metrics" {
			continue
		}
		ops = append(ops, openapiOp{method: strings.ToUpper(m[1]), path: cur})
	}
	if len(ops) == 0 {
		t.Fatal("docs/openapi.yaml 未解析出任何控制面操作，格式可能已变")
	}
	return ops
}

// opKey 把一次真实请求归一成 (method, 路径模板)：把路径段中的值替换回
// openapi 占位符（{date} / {id} / {target_id} / {price_id}），以便与 openapi 模板比较。
// 段位置上的固定字面量（strategies、kinds、templates 等）保持原样。
func opKey(method, path string) openapiOp {
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if seg == "" {
			continue
		}
		// 纯数字段一律视为 {id}；日历日期的 {date} 保留；模板路径里的字符串 id
		// （/admin/guardrails/templates/<template>/instantiate）同样归一为 {id}。
		if isDigits(seg) {
			segs[i] = "{id}"
		} else if isDate(seg) {
			segs[i] = "{date}"
		} else if i >= 2 && segs[i-1] == "templates" {
			segs[i] = "{id}"
		}
	}
	return openapiOp{method: method, path: strings.Join(segs, "/")}
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isDate(s string) bool {
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return false
	}
	return isDigits(s[:4]) && isDigits(s[5:7]) && isDigits(s[8:])
}

// normalizeTemplate 把 openapi 路径模板里的占位符统一归一：数字占位符名
// （{id}、{target_id}、{price_id}）统一成 {id}，日期占位符 {date} 保持。
func normalizeTemplate(path string) openapiOp {
	segs := strings.Split(path, "/")
	for i, seg := range segs {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") && seg != "{date}" {
			segs[i] = "{id}"
		}
	}
	return openapiOp{path: strings.Join(segs, "/")}
}

// registryOps 返回 CLI 注册表中的命令对应的归一化 (method, 路径模板) 集合：经
// httptest 记录真实请求得到，避免只查文档而放过实现漏注册。每条命令按 docs 表格
// 的展开规则补 --id / --sub-id / --data。
func registryOps(t *testing.T, rows []docsCommandRow) map[openapiOp]string {
	t.Helper()
	got := map[openapiOp]string{}
	for _, row := range rows {
		args := docsArgs(row)
		srv, ch := newRecordingServer(t, http.StatusOK, []byte(`{"ok":true}`))
		result := runCLI(t, append([]string{"--url", srv.URL}, args...)...)
		if result.code != 0 {
			t.Fatalf("命令 %q 退出码 = %d (stderr=%q)", row.command, result.code, result.stderr)
		}
		rec := recvRecorded(t, ch)
		got[opKey(rec.method, rec.path)] = row.command
	}
	return got
}

// docsArgs 按文档命令与路径模板构造一次真实调用参数：占位符 {date}/{template}
// 用固定字符串，{id}/{target_id}/{price_id} 用正整数值，写方法带空 JSON 请求体。
func docsArgs(row docsCommandRow) []string {
	args := append([]string{}, strings.Fields(row.command)...)
	id, sub := "7", "9"
	switch {
	case strings.Contains(row.path, "{date}"):
		args = append(args, "--id", "2026-10-01")
	case strings.Contains(row.path, "/templates/{id}/"):
		args = append(args, "--id", "baseline-pii-protection")
	case strings.Contains(row.path, "{id}"):
		args = append(args, "--id", id)
	}
	if strings.Contains(row.path, "{target_id}") || strings.Contains(row.path, "{price_id}") ||
		strings.Contains(row.path, "{user_id}") {
		args = append(args, "--sub-id", sub)
	}
	if row.method == http.MethodPost || row.method == http.MethodPut {
		args = append(args, "--data", `{}`)
	}
	return args
}

// TestOpenAPICoverage 是 CLI 与 openapi 的单一事实源断言：docs/openapi.yaml 的
// 每个控制面操作（管理面 + 用户面 + healthz + version + metrics）都必须有且仅有一条命令
// 以相同的 HTTP 方法与路径发出；文档表格声明的命令集合也必须与之一致。
func TestOpenAPICoverage(t *testing.T) {
	ops := parseOpenAPIConsoleOps(t)
	rows := parseDocsCommands(t)
	registry := registryOps(t, rows)

	byOp := map[openapiOp]string{}
	for _, op := range ops {
		norm := normalizeTemplate(op.path)
		byOp[openapiOp{method: op.method, path: norm.path}] = ""
	}
	var missing, unexpected []string
	for op, cmd := range registry {
		if _, ok := byOp[op]; ok {
			byOp[op] = cmd
			continue
		}
		unexpected = append(unexpected, cmd+" -> "+op.method+" "+op.path)
	}
	for op, cmd := range byOp {
		if cmd == "" {
			missing = append(missing, op.method+" "+op.path)
		}
	}
	sort.Strings(missing)
	sort.Strings(unexpected)
	if len(missing) > 0 {
		t.Errorf("openapi 控制面端点缺少 aigatectl 命令（%d 条）:\n  %s", len(missing), strings.Join(missing, "\n  "))
	}
	if len(unexpected) > 0 {
		t.Errorf("aigatectl 命令指向了 openapi 之外的控制面端点（%d 条）:\n  %s", len(unexpected), strings.Join(unexpected, "\n  "))
	}
}

// TestOpenAPIImageContract 是生图契约的轻量断言：`/v1/images/generations` 的
// 数据面 path 块存在、每一处协议枚举都含全部 9 种协议（含 `openai-images`）、
// `/v1/models` 的 `mode` 枚举含 `image`，且 `info.version` 与网关版本号一致。
// 只按缩进解析 YAML 片段（不引入解析依赖），断言的是枚举集合本身而不是某一行号。
func TestOpenAPIImageContract(t *testing.T) {
	data, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatalf("读 docs/openapi.yaml 失败: %v", err)
	}
	content := string(data)

	// ① 数据面 path 块存在（缩进 2 空格，同 /v1/embeddings 等数据面路径）。
	if !strings.Contains(content, "\n  /v1/images/generations:\n") {
		t.Error("docs/openapi.yaml 缺少数据面 path 块 /v1/images/generations")
	}

	// ② 协议枚举（`protocol_types:` 的 items enum、discover 的单值 `model_type:`）
	// 都含全部 9 种协议。现有 6 处 protocol_types + 1 处 model_type。
	lines := strings.Split(content, "\n")
	checkProtocolEnums(t, lines, protocolEnumCount{protocolTypes: 6, modelTypes: 1})

	// ③ /v1/models 的 mode 枚举必须含 image。
	modeEnum := ""
	for _, line := range lines {
		if !strings.HasPrefix(line, "                enum: [chat, embedding, decisions") {
			continue
		}
		modeEnum = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "enum:"))
		break
	}
	if modeEnum == "" {
		t.Fatal("docs/openapi.yaml 未找到 mode 枚举（enum: [chat, embedding, decisions…]）")
	}
	if !yamlEnumContains(modeEnum, "image") {
		t.Errorf("mode 枚举缺少 image: %q", modeEnum)
	}

	// ④ info.version 与网关版本号同步。
	if !strings.Contains(content, "\n  version: "+version.Version+"\n") {
		t.Errorf("docs/openapi.yaml 的 info.version 未与 version.Version=%q 同步", version.Version)
	}
}

// TestOpenAPIRerankContract 钉住重排契约：/v1/rerank 数据面 path 存在、
// 所有协议枚举含 cohere-rerank、所有内部模型 mode 枚举含 rerank，而
// /admin/provider-models/discover 的“上游声明 mode”枚举保持不变。
func TestOpenAPIRerankContract(t *testing.T) {
	data, err := os.ReadFile("../../docs/openapi.yaml")
	if err != nil {
		t.Fatalf("读 docs/openapi.yaml 失败: %v", err)
	}
	content := string(data)

	if !strings.Contains(content, "\n  /v1/rerank:\n") {
		t.Error("docs/openapi.yaml 缺少数据面 path 块 /v1/rerank")
	}

	lines := strings.Split(content, "\n")
	checkProtocolEnums(t, lines, protocolEnumCount{protocolTypes: 6, modelTypes: 1})

	// 四处 mode 枚举：/v1/models、上游模型响应、服务模型响应必须含 rerank；
	// 发现接口的“上游声明 mode”必须仍只有 chat/embedding/decisions。
	withRerank := 0
	withoutRerank := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "enum: [chat, embedding, decisions") {
			continue
		}
		if yamlEnumContains(trimmed, "rerank") {
			withRerank++
		} else {
			withoutRerank++
		}
	}
	if withRerank != 3 || withoutRerank != 1 {
		t.Fatalf("mode 枚举 rerank 统计 = 含 %d / 不含 %d, 期望 含 3 / 不含 1（发现接口保持原枚举）", withRerank, withoutRerank)
	}

	if !strings.Contains(content, "\n  version: "+version.Version+"\n") {
		t.Errorf("docs/openapi.yaml 的 info.version 未与 version.Version=%q 同步", version.Version)
	}
}

// allProtocolValues 是 openapi 协议枚举必须包含的全部 9 种取值。
var allProtocolValues = []string{
	"openai-completions", "anthropic-messages", "openai-responses",
	"openai-decisions", "systemone", "gemini-generate-content",
	"openai-embeddings", "openai-images", "cohere-rerank",
}

// protocolEnumCount 统计 openapi 中各类协议字段枚举的数量。
type protocolEnumCount struct {
	protocolTypes int // protocol_types: 列表字段的 items enum
	modelTypes    int // discover 请求的单值 model_type: enum
	scalarTypes   int // 仍带 enum 的单值 protocol_type:（down 行无枚举，不计）
}

// checkProtocolEnums 按缩进解析每处协议枚举，并断言其包含全部 9 种协议取值。
func checkProtocolEnums(t *testing.T, lines []string, want protocolEnumCount) {
	t.Helper()
	var got protocolEnumCount
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch trimmed {
		case "protocol_types:", "model_type:", "protocol_type:":
		default:
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		enum := nextEnumLine(lines, i, indent)
		if enum == "" {
			// down 行的 protocol_type 恒为空串、没有 enum；只对带枚举的协议字段断言。
			if trimmed == "protocol_type:" {
				continue
			}
			t.Errorf("第 %d 行 %s 之后未找到 enum 行", i+1, trimmed)
			continue
		}
		switch trimmed {
		case "protocol_types:":
			got.protocolTypes++
		case "model_type:":
			got.modelTypes++
		default:
			got.scalarTypes++
		}
		for _, v := range allProtocolValues {
			if !yamlEnumContains(enum, v) {
				t.Errorf("第 %d 行 %s 枚举缺少 %s: %q", i+1, trimmed, v, enum)
			}
		}
	}
	if got != want {
		t.Fatalf("docs/openapi.yaml 解析出 protocol_types=%d、model_type=%d、protocol_type=%d 处协议枚举, 期望 %d、%d、%d",
			got.protocolTypes, got.modelTypes, got.scalarTypes,
			want.protocolTypes, want.modelTypes, want.scalarTypes)
	}
}

// nextEnumLine 从 lines[i+1] 起找到该属性块（缩进大于 indent）内的 enum 行，返回其取值部分；
// 遇到同级或更浅的行说明该属性块已结束。
func nextEnumLine(lines []string, i, indent int) string {
	for j := i + 1; j < len(lines); j++ {
		line := lines[j]
		if line == "" || !strings.HasPrefix(line, " ") {
			return ""
		}
		if strings.HasPrefix(strings.TrimSpace(line), "enum:") {
			return strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "enum:"))
		}
		if len(line)-len(strings.TrimLeft(line, " ")) <= indent {
			return ""
		}
	}
	return ""
}

// yamlEnumContains 判断 YAML flow 枚举（`[a, b, c]`）是否含指定取值。
func yamlEnumContains(enum, value string) bool {
	trimmed := strings.TrimSpace(enum)
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	for _, item := range strings.Split(trimmed, ",") {
		if strings.TrimSpace(item) == value {
			return true
		}
	}
	return false
}
