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

package agentcontext

import (
	"log/slog"
	"sort"
	"strings"
)

const (
	availableSkillsOpen  = "<available_skills>"
	availableSkillsClose = "</available_skills>"
	skillContentOpenTag  = "<skill_content"
	skillContentClose    = "</skill_content>"
)

// skillMarkupScan 记录一次 skill 标记扫描的结果：
// changed 表示是否发生删除；removedSkillContent 表示是否删除了完整的
// <skill_content> 块；malformed 表示遇到且原样保留的无法解析标记数量。
type skillMarkupScan struct {
	text                string
	changed             bool
	removedSkillContent bool
	malformed           int
}

// stripSkillMarkup 删除文本中指向禁用 skill 的目录条目与 <skill_content> 块。
// 只识别 <available_skills> 目录块中的 `- \`name\`: 描述` 行、<skill>...<name>name</name>...</skill>
// 元素，以及完整的 <skill_content name="name">...</skill_content> 块；未闭合或不完整的标记原样保留，
// 并在扫描结束时记录一条告警。
func stripSkillMarkup(text string, disabled map[string]struct{}) (string, bool) {
	scan := scanSkillMarkup(text, disabled)
	warnMalformedSkillMarkup(scan.malformed)
	return scan.text, scan.changed
}

// stripSkillMarkupDetailed 与 stripSkillMarkup 相同，额外报告是否删除了禁用的
// <skill_content> 内容块；工具结果据此整体裁剪调用与结果。
func stripSkillMarkupDetailed(text string, disabled map[string]struct{}) (string, bool, bool) {
	scan := scanSkillMarkup(text, disabled)
	warnMalformedSkillMarkup(scan.malformed)
	return scan.text, scan.changed, scan.removedSkillContent
}

// warnMalformedSkillMarkup 每次扫描最多记录一条告警，避免大量畸形标记刷屏。
func warnMalformedSkillMarkup(count int) {
	if count > 0 {
		slog.Warn("无法解析的 skill 标记保持原样", "count", count)
	}
}

// scanSkillMarkup 单趟扫描文本；对每个未闭合的开启标记只向前检查到下一个 '<'，
// 避免重复畸形标记输入下的二次方扫描。
func scanSkillMarkup(text string, disabled map[string]struct{}) skillMarkupScan {
	if text == "" || len(disabled) == 0 || !strings.Contains(text, "<") {
		return skillMarkupScan{text: text}
	}
	var out strings.Builder
	out.Grow(len(text))
	changed := false
	removedSkillContent := false
	malformed := 0
	for i := 0; i < len(text); {
		rel := strings.IndexByte(text[i:], '<')
		if rel < 0 {
			out.WriteString(text[i:])
			break
		}
		tagStart := i + rel
		rest := text[tagStart:]
		if strings.HasPrefix(rest, availableSkillsOpen) {
			endRel := strings.Index(rest[len(availableSkillsOpen):], availableSkillsClose)
			if endRel < 0 {
				malformed++
				out.WriteString(text[i:])
				break
			}
			innerStart := len(availableSkillsOpen)
			innerEnd := innerStart + endRel
			stripped, entryChanged, entryMalformed := scanAvailableSkillEntries(rest[innerStart:innerEnd], disabled)
			malformed += entryMalformed
			if entryChanged {
				changed = true
			}
			out.WriteString(text[i:tagStart])
			out.WriteString(availableSkillsOpen)
			out.WriteString(stripped)
			out.WriteString(availableSkillsClose)
			i = tagStart + innerEnd + len(availableSkillsClose)
			continue
		}
		if hasSkillContentOpenPrefix(rest) {
			attrs := rest[len(skillContentOpenTag):]
			nextOpen := strings.IndexByte(attrs, '<')
			tagEnd := -1
			if nextOpen >= 0 {
				tagEnd = strings.IndexByte(attrs[:nextOpen], '>')
				if tagEnd < 0 {
					malformed++
					next := tagStart + len(skillContentOpenTag) + nextOpen
					out.WriteString(text[i:next])
					i = next
					continue
				}
			} else {
				tagEnd = strings.IndexByte(attrs, '>')
				if tagEnd < 0 {
					malformed++
					out.WriteString(text[i:])
					break
				}
			}
			name, ok := attrValue(attrs[:tagEnd], "name")
			if !ok || name == "" {
				malformed++
				out.WriteString(text[i : tagStart+1])
				i = tagStart + 1
				continue
			}
			afterOpen := tagStart + len(skillContentOpenTag) + tagEnd + 1
			closeRel := strings.Index(text[afterOpen:], skillContentClose)
			if closeRel < 0 {
				malformed++
				out.WriteString(text[i:])
				break
			}
			blockEnd := afterOpen + closeRel + len(skillContentClose)
			if _, drop := disabled[name]; drop {
				lineStart, lineEnd := expandLineRange(text, tagStart, blockEnd)
				if lineStart < i {
					lineStart = i
				}
				out.WriteString(text[i:lineStart])
				i = lineEnd
				changed = true
				removedSkillContent = true
				continue
			}
			out.WriteString(text[i:blockEnd])
			i = blockEnd
			continue
		}
		out.WriteString(text[i : tagStart+1])
		i = tagStart + 1
	}
	return skillMarkupScan{text: out.String(), changed: changed, removedSkillContent: removedSkillContent, malformed: malformed}
}

// hasSkillContentOpenPrefix 判断 rest 是否以 <skill_content 开头且后接标签边界字符。
func hasSkillContentOpenPrefix(rest string) bool {
	if !strings.HasPrefix(rest, skillContentOpenTag) || len(rest) == len(skillContentOpenTag) {
		return false
	}
	return skillTagBoundary(rest[len(skillContentOpenTag)])
}

// skillTagBoundary 报告字节是否可作为 <skill> / <skill_content> 标签名后的边界。
func skillTagBoundary(b byte) bool {
	switch b {
	case '>', ' ', '\t', '\n', '\r':
		return true
	}
	return false
}

// scanAvailableSkillEntries 删除 <available_skills> 目录块中命中禁用名的条目。
// 无法闭合的 <skill> 开启标记只扫描到下一个 '<' 或块结尾，保持线性复杂度。
func scanAvailableSkillEntries(content string, disabled map[string]struct{}) (string, bool, int) {
	if content == "" || len(disabled) == 0 {
		return content, false, 0
	}
	type removal struct{ start, end int }
	var removals []removal
	malformed := 0
	for i := 0; i < len(content); {
		rel := strings.Index(content[i:], "<skill")
		if rel < 0 {
			break
		}
		start := i + rel
		afterName := content[start+len("<skill"):]
		if len(afterName) == 0 || !skillTagBoundary(afterName[0]) {
			i = start + len("<skill")
			continue
		}
		nextOpen := strings.IndexByte(afterName, '<')
		tagEnd := -1
		if nextOpen >= 0 {
			tagEnd = strings.IndexByte(afterName[:nextOpen], '>')
			if tagEnd < 0 {
				malformed++
				i = start + len("<skill") + nextOpen
				continue
			}
		} else {
			tagEnd = strings.IndexByte(afterName, '>')
			if tagEnd < 0 {
				malformed++
				break
			}
		}
		innerStart := start + len("<skill") + tagEnd + 1
		closeRel := strings.Index(content[innerStart:], "</skill>")
		if closeRel < 0 {
			malformed++
			break
		}
		end := innerStart + closeRel + len("</skill>")
		if name, ok := skillElementName(content[innerStart : innerStart+closeRel]); ok {
			if _, drop := disabled[name]; drop {
				lineStart, lineEnd := expandLineRange(content, start, end)
				removals = append(removals, removal{lineStart, lineEnd})
			}
		}
		i = end
	}
	for lineStart := 0; lineStart <= len(content); {
		lineEndRel := strings.IndexByte(content[lineStart:], '\n')
		lineEnd := len(content)
		if lineEndRel >= 0 {
			lineEnd = lineStart + lineEndRel
		}
		if name, ok := skillListEntryName(content[lineStart:lineEnd]); ok {
			if _, drop := disabled[name]; drop {
				delEnd := lineEnd
				if delEnd < len(content) {
					delEnd++
				}
				removals = append(removals, removal{lineStart, delEnd})
			}
		}
		if lineEndRel < 0 {
			break
		}
		lineStart = lineEnd + 1
	}
	if len(removals) == 0 {
		return content, false, malformed
	}
	sort.Slice(removals, func(i, j int) bool { return removals[i].start < removals[j].start })
	var out strings.Builder
	out.Grow(len(content))
	last := 0
	for _, r := range removals {
		if r.start < last {
			if r.end > last {
				last = r.end
			}
			continue
		}
		out.WriteString(content[last:r.start])
		last = r.end
	}
	out.WriteString(content[last:])
	return out.String(), true, malformed
}

// attrValue 从标签属性串中提取指定属性的值，支持单双引号与无引号写法。
func attrValue(attrs, key string) (string, bool) {
	for _, field := range strings.Fields(attrs) {
		value, ok := strings.CutPrefix(field, key+"=")
		if !ok {
			continue
		}
		if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
			value = value[1 : len(value)-1]
		}
		return value, true
	}
	return "", false
}

// skillElementName 从 <skill> 元素内容中解析 <name>name</name>。
func skillElementName(content string) (string, bool) {
	start := strings.Index(content, "<name>")
	if start < 0 {
		return "", false
	}
	rest := content[start+len("<name>"):]
	end := strings.Index(rest, "</name>")
	if end < 0 {
		return "", false
	}
	name := strings.TrimSpace(rest[:end])
	if name == "" {
		return "", false
	}
	return name, true
}

// skillListEntryName 解析目录条目行 `- \`name\`: 描述` 中的 name。
func skillListEntryName(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if len(trimmed) < 2 || trimmed[0] != '-' {
		return "", false
	}
	rest := strings.TrimSpace(trimmed[1:])
	if !strings.HasPrefix(rest, "`") {
		return "", false
	}
	rest = rest[1:]
	end := strings.IndexByte(rest, '`')
	if end <= 0 {
		return "", false
	}
	if !strings.HasPrefix(strings.TrimSpace(rest[end+1:]), ":") {
		return "", false
	}
	return rest[:end], true
}

// expandLineRange 在条目独占整行时把删除范围扩展到整行，避免留下空白行。
// 前后扫描都在遇到非空白字符时停止，保证多条标记连续出现时仍是线性复杂度。
func expandLineRange(content string, start, end int) (int, int) {
	lineStart := start
	i := start - 1
	for ; i >= 0; i-- {
		if content[i] == '\n' {
			lineStart = i + 1
			break
		}
		if !isLineSpace(content[i]) {
			break
		}
	}
	if i < 0 {
		lineStart = 0
	}

	lineEnd := end
	i = end
	for ; i < len(content); i++ {
		if content[i] == '\n' {
			lineEnd = i + 1
			break
		}
		if !isLineSpace(content[i]) {
			break
		}
	}
	if i >= len(content) {
		lineEnd = len(content)
	}
	return lineStart, lineEnd
}

func isLineSpace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r'
}
