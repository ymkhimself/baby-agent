package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/shared"
)

// EditTool 提供容错的文件片段替换。
//
// 原版 edit 的失败原因主要有三个：
//  1. Windows 文件是 CRLF，而 LLM 在 JSON 里写的 \n 是 LF，字符串自然对不上；
//  2. LLM 从 read 结果里"手抄"长片段时，会改掉空格、标点、换行数量；
//  3. 报错只说 "matched 0 times"，模型看不到真实内容，只能瞎猜重试。
//
// 这里做四件事：
//  1. 比对前把 CRLF / LF 统一；
//  2. 宽松匹配容忍行尾空格和连续空行的差异（但不允许改字）；
//  3. 失败时把最接近的原文片段回给模型，让它照抄；
//  4. 多处匹配时支持 occurrence 指定第几处，并报出行号。
type EditTool struct{}

func NewEditTool() *EditTool {
	return &EditTool{}
}

type EditToolParam struct {
	Path       string `json:"path"`
	Before     string `json:"before"`
	After      string `json:"after"`
	Occurrence int    `json:"occurrence,omitempty"` // 1-based；0 表示必须唯一匹配
}

func (t *EditTool) ToolName() string {
	return AgentToolEdit
}

func (t *EditTool) Info() openai.ChatCompletionToolUnionParam {
	return openai.ChatCompletionFunctionTool(shared.FunctionDefinitionParam{
		Name: string(AgentToolEdit),
		Description: openai.String(
			"Replace a snippet in a file. " +
				"You MUST copy 'before' VERBATIM from a previous 'read' result: " +
				"do not rephrase, do not change spaces or punctuation. " +
				"Use a SHORT snippet (1-5 lines) plus a little unique context, not a whole section. " +
				"CRLF/LF, trailing spaces and blank-line counts are normalized automatically, " +
				"but any other character difference will fail and the tool will show you the real text."),
		Parameters: openai.FunctionParameters{
			"type": "object",
			"properties": map[string]any{
				"path": map[string]any{
					"type":        "string",
					"description": "the file path to edit",
				},
				"before": map[string]any{
					"type":        "string",
					"description": "a verbatim, unique snippet copied from the read output; do not paraphrase it",
				},
				"after": map[string]any{
					"type":        "string",
					"description": "the replacement text; use an empty string to delete the snippet",
				},
				"occurrence": map[string]any{
					"type":        "integer",
					"description": "which match to replace (1-based); omit it when the snippet is unique",
				},
			},
			"required": []string{"path", "before", "after"},
		},
	})
}

// span 表示规范化后的一个字符对应原文中的字节范围。
// 用范围而不是单个下标，是为了让 "\r\n" 两个字节映射到同一个 "\n"。
type span struct {
	start int
	end   int
}

// normalizeWithMap 把文本转成便于比对的 LF 形式，同时丢弃行尾空格、
// 折叠连续空行，并记录每个规范化字符对应的原始字节范围。
func normalizeWithMap(s string) (string, []span) {
	var b strings.Builder
	spans := make([]span, 0, len(s))
	var pending []byte // 暂存未知是否为行尾的空格/制表符
	pendingStart := 0

	flushPending := func() {
		for k, ch := range pending {
			b.WriteByte(ch)
			spans = append(spans, span{pendingStart + k, pendingStart + k + 1})
		}
		pending = nil
	}

	for i := 0; i < len(s); {
		c := s[i]
		switch {
		case c == ' ' || c == '\t':
			if len(pending) == 0 {
				pendingStart = i
			}
			pending = append(pending, c)
			i++

		case c == '\r' || c == '\n':
			pending = nil // 行尾空格不参与比对
			rs, re := i, i+1
			if c == '\r' && i+1 < len(s) && s[i+1] == '\n' {
				re = i + 2 // CRLF 作为一个换行
			}
			// 连续空行折叠成一个换行，并让该字符的 span 覆盖所有换行字节
			if len(spans) > 0 {
				last := &spans[len(spans)-1]
				if last.end > 0 && s[last.end-1] == '\n' {
					last.end = re
					i = re
					continue
				}
			}
			b.WriteByte('\n')
			spans = append(spans, span{rs, re})
			i = re

		default:
			flushPending()
			b.WriteByte(c)
			spans = append(spans, span{i, i + 1})
			i++
		}
	}
	flushPending()
	return b.String(), spans
}

// normalizeLF 只统一换行符，不改其他任何字符。
func normalizeLF(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func lineAt(content string, idx int) int {
	return strings.Count(content[:idx], "\n") + 1
}

// similarity 用最长公共子序列衡量两行文本有多像，用来在抄错字时定位候选行。
func similarity(a, b string) float64 {
	if a == "" || b == "" {
		return 0
	}
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			if a[i-1] == b[j-1] {
				cur[j] = prev[j-1] + 1
			} else {
				cur[j] = max(prev[j], cur[j-1])
			}
		}
		prev, cur = cur, prev
		clear(cur)
	}
	return float64(prev[len(b)]) / float64(max(len(a), len(b)))
}

// buildSuggestion 在匹配失败时给出最像的原文片段，让模型下一轮照抄。
func buildSuggestion(content, needle string) string {
	lines := strings.Split(content, "\n")
	first := strings.TrimSpace(strings.Split(needle, "\n")[0])
	if first == "" && len(needle) > 0 {
		first = needle[:min(len(needle), 24)]
	}
	best, bestScore := -1, 0.0
	for i, line := range lines {
		if score := similarity(first, strings.TrimSpace(line)); score > bestScore {
			best, bestScore = i, score
		}
	}
	if best < 0 || bestScore < 0.35 {
		return ""
	}
	lo := max(0, best-1)
	hi := min(len(lines), best+3)
	return fmt.Sprintf("closest match at line %d:\n%s", best+1, strings.Join(lines[lo:hi], "\n"))
}

func (t *EditTool) Execute(ctx context.Context, argumentsInJSON string) (string, error) {
	p := EditToolParam{}
	if err := json.Unmarshal([]byte(argumentsInJSON), &p); err != nil {
		return "", err
	}
	if p.Path == "" {
		return "", fmt.Errorf("path must not be empty")
	}
	if p.Before == "" {
		return "", fmt.Errorf("before must not be empty")
	}
	if p.Occurrence < 0 {
		return "", fmt.Errorf("occurrence must be >= 0")
	}

	raw, err := os.ReadFile(p.Path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(p.Path)
	if err != nil {
		return "", err
	}

	content, spans := normalizeWithMap(string(raw))
	needle, _ := normalizeWithMap(p.Before)
	if needle == "" {
		return "", fmt.Errorf("before contains no usable characters")
	}

	count := strings.Count(content, needle)
	if count == 0 {
		return "", fmt.Errorf(
			"before did not match, even after normalizing CRLF/trailing spaces/blank lines. "+
				"Copy the snippet verbatim from the read output. %s",
			buildSuggestion(content, needle))
	}

	which := 1
	if p.Occurrence > 0 {
		which = p.Occurrence
	}
	if count > 1 && p.Occurrence == 0 {
		positions := make([]string, 0, min(count, 5))
		offset := 0
		for i := 0; i < count; i++ {
			idx := strings.Index(content[offset:], needle)
			if idx < 0 {
				break
			}
			idx += offset
			positions = append(positions, fmt.Sprintf("line %d", lineAt(content, idx)))
			offset = idx + len(needle)
		}
		return "", fmt.Errorf(
			"before matched %d times (%s); add more surrounding context or set occurrence to pick one",
			count, strings.Join(positions, ", "))
	}
	if which > count {
		return "", fmt.Errorf("occurrence=%d out of range, only %d match(es)", which, count)
	}

	offset := 0
	idx := -1
	for i := 0; i < which; i++ {
		idx = strings.Index(content[offset:], needle)
		if idx < 0 {
			return "", fmt.Errorf("internal error: match %d disappeared", i+1)
		}
		idx += offset
		offset = idx + len(needle)
	}
	start := spans[idx].start
	end := spans[idx+len(needle)-1].end

	// 插入的文本跟随原文件行尾风格；原文件其余字节一个都不动。
	replacement := normalizeLF(p.After)
	if strings.Count(string(raw), "\r\n") > strings.Count(string(raw), "\n")/2 {
		replacement = strings.ReplaceAll(replacement, "\n", "\r\n")
	}
	newContent := string(raw)[:start] + replacement + string(raw)[end:]

	backupPath := p.Path + ".bak"
	if err := os.WriteFile(backupPath, raw, info.Mode().Perm()); err != nil {
		return "", err
	}
	if err := os.WriteFile(p.Path, []byte(newContent), info.Mode().Perm()); err != nil {
		_ = os.Rename(backupPath, p.Path)
		return "", err
	}
	if err := os.Remove(backupPath); err != nil {
		return "", err
	}
	return fmt.Sprintf("edited %s at line %d", p.Path, lineAt(content, idx)), nil
}
