package context

import (
	"encoding/json"
	"sync"

	"github.com/tiktoken-go/tokenizer"
)

const perMessageTokenOverhead = 4

var (
	tokenEncOnce sync.Once
	tokenEnc     tokenizer.Codec
)

func getTokenEncoder() tokenizer.Codec {
	tokenEncOnce.Do(func() {
		tokenEnc, _ = tokenizer.Get(tokenizer.Cl100kBase)
	})
	return tokenEnc
}

func CountTokens(message OpenAIMessage) int {
	count := perMessageTokenOverhead

	if content, ok := message.GetContent().AsAny().(*string); ok {
		count += countText(*content)
	}

	// Assistant tool calls live outside the content field. Without counting
	// their JSON, a turn with large tool arguments looks nearly free.
	if message.OfAssistant != nil && len(message.OfAssistant.ToolCalls) > 0 {
		if raw, err := json.Marshal(message.OfAssistant.ToolCalls); err == nil {
			count += countText(string(raw))
		}
	}

	return count

}

func countText(text string) int {
	encoder := getTokenEncoder()
	if encoder == nil {
		// 一般英文是4个字符一个token
		return len([]rune(text)) / 4
	}
	count, _ := encoder.Count(text)

	return count
}
