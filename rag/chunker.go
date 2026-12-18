package rag

import (
	"strings"
)

type ChunkerService interface {
	Chunk(documentID, content string) []Chunk
}

// NewChunker 创建 Chunker 的工厂函数
// 默认返回按行切分的实现
func NewChunker(chunkerType string, maxLines, maxChars int) ChunkerService {
	switch chunkerType {
	case ChunkerTypeParagraph:
		return NewParagraphChunker(maxLines)
	case ChunkerTypeLine, "":
		return NewLineChunker(maxLines, maxChars)
	default:
		return NewLineChunker(maxLines, maxChars)
	}
}

// ParagraphChunker 按段落切分的实现
type ParagraphChunker struct {
	maxParagraphs int
}

// NewParagraphChunker 创建按段落切分的 Chunker
func NewParagraphChunker(maxParagraphs int) *ParagraphChunker {
	if maxParagraphs <= 0 {
		maxParagraphs = 5
	}
	return &ParagraphChunker{
		maxParagraphs: maxParagraphs,
	}
}

// Chunk 实现 ChunkerService 接口。
//
// 段落之间以空行分隔；每 maxParagraphs 个段落组成一个块。
// StartPos/EndPos 使用 1-based 行号，便于在搜索结果里定位原文。
func (c *ParagraphChunker) Chunk(documentID, content string) []Chunk {
	lines := strings.Split(content, "\n")

	var chunks []Chunk
	var buf []string
	startLine := 1
	paragraphs := 0
	prevBlank := true

	flush := func(endLine int) {
		if len(buf) == 0 {
			return
		}
		text := strings.Trim(strings.Join(buf, "\n"), "\n")
		if strings.TrimSpace(text) == "" {
			buf = nil
			return
		}
		chunks = append(chunks, Chunk{
			Content: text,
			Meta: Meta{
				DocumentID: documentID,
				StartPos:   startLine,
				EndPos:     endLine,
			},
		})
		buf = nil
		paragraphs = 0
	}

	for i, line := range lines {
		lineNum := i + 1
		blank := strings.TrimSpace(line) == ""
		// Ignore blank lines before the first paragraph of a chunk.
		if blank && len(buf) == 0 {
			prevBlank = true
			continue
		}
		if len(buf) == 0 {
			startLine = lineNum
		}
		buf = append(buf, line)

		if blank && !prevBlank {
			paragraphs++
			if paragraphs >= c.maxParagraphs {
				flush(lineNum)
				startLine = lineNum + 1
			}
		}
		prevBlank = blank
	}

	flush(len(lines))
	return chunks
}

// 按照行和字符切分的实现
type LineChunker struct {
	maxLines int
	maxChars int
}

func NewLineChunker(maxLines, maxChars int) *LineChunker {
	if maxLines <= 0 {
		maxLines = 10 // 默认10行
	}
	if maxChars <= 0 { // 默认2000字符
		maxChars = 2000
	}
	return &LineChunker{
		maxLines: maxLines,
		maxChars: maxChars,
	}
}

func (c *LineChunker) Chunk(documentID string, content string) []Chunk {
	var chunks []Chunk
	lines := strings.Split(content, "\n")

	currentChunk := []string{}
	startLine := 1
	currentSize := 0

	for i, line := range lines {
		lineNum := i + 1
		lineSize := len(line)

		// 检查是否需要开始新的块
		if len(currentChunk) > 0 &&
			(len(currentChunk) >= c.maxLines || currentSize+lineSize > c.maxChars) {
			// 文件末尾的换行会切出纯空行块，没必要为它调用 embedding。
			if text := strings.Join(currentChunk, "\n"); strings.TrimSpace(text) != "" {
				chunks = append(chunks, Chunk{
					Content: text,
					Meta: Meta{
						DocumentID: documentID,
						StartPos:   startLine,
						EndPos:     lineNum - 1,
					},
				})
			}

			currentChunk = []string{}
			startLine = lineNum
			currentSize = 0
		}

		currentChunk = append(currentChunk, line)
		currentSize += lineSize
	}

	// 保存最后一个块
	if len(currentChunk) > 0 {
		if text := strings.Join(currentChunk, "\n"); strings.TrimSpace(text) != "" {
			chunks = append(chunks, Chunk{
				Content: text,
				Meta: Meta{
					DocumentID: documentID,
					StartPos:   startLine,
					EndPos:     len(lines),
				},
			})
		}
	}

	return chunks
}
