package agent

import (
	"encoding/json"
	"testing"

	"github.com/openai/openai-go/v4"
)

func TestReasoningText(t *testing.T) {
	cases := []struct {
		name  string
		delta string
		want  string
	}{
		{"deepseek", `{"reasoning_content":"用户想做","content":"你好"}`, "用户想做"},
		{"reasoning", `{"reasoning":"思考中","content":"hi"}`, "思考中"},
		{"no reasoning", `{"content":"hi"}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var d openai.ChatCompletionChunkChoiceDelta
			if err := json.Unmarshal([]byte(tc.delta), &d); err != nil {
				t.Fatal(err)
			}
			if got := reasoningText(d); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
