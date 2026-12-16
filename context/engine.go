package context

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/openai/openai-go/v4"
)

type OpenAIMessage = openai.ChatCompletionMessageParamUnion

// GetRoleName 从消息中获取角色名称（不依赖 GetRole()）
func GetRoleName(message OpenAIMessage) string {
	if message.OfSystem != nil {
		return "system"
	}
	if message.OfUser != nil {
		return "user"
	}
	if message.OfAssistant != nil {
		return "assistant"
	}
	if message.OfTool != nil {
		return "tool"
	}
	if message.OfDeveloper != nil {
		return "developer"
	}
	if message.OfFunction != nil {
		return "function"
	}
	return "unknown"
}

type messageWrap struct {
	Message OpenAIMessage
	Tokens  int
}

type Engine struct {
	systemPromptTemplate string // 系统提示词专门拿出来
	messages             []messageWrap
	policies             []Policy
	onPolicyEvent        func(policyName string, running bool, err error)
	contextTokens        int
	contextWindow        int
}

type TokenBudget struct {
	ContextWindow int
}

type TurnDraft struct {
	NewMessages []OpenAIMessage
}

func NewContextEngine(policies []Policy) *Engine {
	return &Engine{
		policies:      policies,
		messages:      make([]messageWrap, 0),
		contextWindow: 200000, // 默认上下文大小
	}
}

func (e *Engine) Init(systemPrompt string, budget TokenBudget) {
	e.systemPromptTemplate = systemPrompt
	if budget.ContextWindow > 0 {
		e.contextWindow = budget.ContextWindow
	}
}

// 上下文由引擎管理，构建请求中的消息也由引擎完成
func (e *Engine) BuildRequestMessages() []OpenAIMessage {
	result := make([]OpenAIMessage, 0, len(e.messages)+1)
	if e.systemPromptTemplate != "" {
		result = append(result, openai.SystemMessage(e.BuildSystemPrompt()))
	}
	for i := range e.messages {
		result = append(result, e.messages[i].Message)
	}
	return result
}

func (e *Engine) StartTurn(userMsg OpenAIMessage) TurnDraft {
	return TurnDraft{
		NewMessages: []OpenAIMessage{userMsg},
	}
}

func (e *Engine) CommitTurn(ctx context.Context, draft TurnDraft) error {
	previousMessages := e.messages
	previousTokens := e.contextTokens

	for i := range draft.NewMessages {
		msg := draft.NewMessages[i]
		e.messages = append(e.messages, messageWrap{Message: msg, Tokens: CountTokens(msg)})
	}

	e.recountTokens()
	if err := e.applyPolicies(ctx); err != nil {
		e.messages = previousMessages
		e.contextTokens = previousTokens
		return err
	}
	return nil

}

func (e *Engine) GetContextUsage() float64 {
	if e.contextWindow <= 0 {
		return 0
	}
	return float64(e.contextTokens) / float64(e.contextWindow)
}

func (e *Engine) recountTokens() {
	totalTokens := 0
	if e.systemPromptTemplate != "" {
		totalTokens += CountTokens(openai.SystemMessage(e.BuildSystemPrompt()))
	}
	for i := range e.messages {
		totalTokens += e.messages[i].Tokens
	}
	e.contextTokens = totalTokens
}

func (e *Engine) applyPolicies(ctx context.Context) error {
	for _, policy := range e.policies {
		if !policy.ShouldApply(ctx, e) {
			continue
		}
		if e.onPolicyEvent != nil {
			e.onPolicyEvent(policy.Name(), true, nil)
		}
		result, err := policy.Apply(ctx, e)
		if e.onPolicyEvent != nil {
			e.onPolicyEvent(policy.Name(), false, err)
		}
		if err != nil {
			return fmt.Errorf("apply policy %s: %w", policy.Name(), err)
		}
		e.messages = result.Messages
		e.contextTokens = result.ContextTokens
	}
	return nil
}

func (e *Engine) SetPolicyEventHook(hook func(policyName string, running bool, err error)) {
	e.onPolicyEvent = hook
}

func (e *Engine) BuildSystemPrompt() string {
	replaceMap := make(map[string]string)
	replaceMap["{runtime}"] = runtime.GOOS
	cwd, _ := os.Getwd()
	replaceMap["{workspace_path}"] = cwd

	// todo 集成 memory

	prompt := e.systemPromptTemplate
	for k, v := range replaceMap {
		prompt = strings.ReplaceAll(prompt, k, v)
	}
	return prompt
}

// Reset 清空所有消息（保留 system prompt）
func (e *Engine) Reset() {
	e.messages = make([]messageWrap, 0)
	e.contextTokens = 0
}