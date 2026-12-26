package context

import (
	"context"
	"fmt"
	"log"
	"os"
	"runtime"
	"strings"

	"github.com/openai/openai-go/v4"
	"github.com/ymkhimself/baby-agent/memory"
	"github.com/ymkhimself/baby-agent/types"
)

// OpenAIMessage 保留包内别名，避免内部引用点全部改写。
type OpenAIMessage = types.OpenAIMessage

// GetRoleName 转发到 types 包，保持 context 内部调用不变。
func GetRoleName(message OpenAIMessage) string {
	return types.GetRoleName(message)
}

type messageWrap struct {
	Message types.OpenAIMessage
	Tokens  int
}

type Engine struct {
	systemPromptTemplate string // 系统提示词专门拿出来
	messages             []messageWrap
	policies             []Policy
	onPolicyEvent        func(policyName string, running bool, err error)
	contextTokens        int
	contextWindow        int
	onMemoryEvent        func(running bool, err error)
	memory               memory.Memory
	skillManager         SkillManager
}

type TokenBudget struct {
	ContextWindow int
}

type TurnDraft struct {
	NewMessages []types.OpenAIMessage
}

// SkillManager is the interface for accessing skill metadata.
type SkillManager interface {
	FormatForPrompt() string
	LoadAll() error
}

func NewContextEngine(policies []Policy, memory memory.Memory, skillManager SkillManager) *Engine {
	return &Engine{
		policies:      policies,
		messages:      make([]messageWrap, 0),
		contextWindow: 200000, // 默认上下文大小
		memory:        memory,
		skillManager:  skillManager,
	}
}

// Fork 创建一个共享配置（system prompt 模板、policies、memory、skills）但消息为空的会话引擎。
// Web 服务每次请求都会从数据库重建 history，因此不能复用同一个 Engine 的 messages。
func (e *Engine) Fork() *Engine {
	return &Engine{
		systemPromptTemplate: e.systemPromptTemplate,
		messages:             make([]messageWrap, 0),
		policies:             e.policies,
		contextWindow:        e.contextWindow,
		memory:               e.memory,
		skillManager:         e.skillManager,
	}
}

// SeedHistory 用历史消息初始化会话上下文，并在发送给模型前应用上下文策略
// （offload / summary / truncate），让 Web 请求也能复用上下文压缩能力。
func (e *Engine) SeedHistory(ctx context.Context, history []types.OpenAIMessage) error {
	e.messages = make([]messageWrap, 0, len(history))
	for _, msg := range history {
		e.messages = append(e.messages, messageWrap{Message: msg, Tokens: CountTokens(msg)})
	}
	e.recountTokens()
	return e.applyPolicies(ctx)
}

func (e *Engine) Init(systemPrompt string, budget TokenBudget) {
	e.systemPromptTemplate = systemPrompt
	if budget.ContextWindow > 0 {
		e.contextWindow = budget.ContextWindow
	}
}

// 上下文由引擎管理，构建请求中的消息也由引擎完成
func (e *Engine) BuildRequestMessages() []types.OpenAIMessage {
	result := make([]types.OpenAIMessage, 0, len(e.messages)+1)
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

func (e *Engine) CommitTurn(ctx context.Context, draft TurnDraft, skipPoliciesAndMemory bool) error {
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

	if e.memory != nil {
		if e.onMemoryEvent != nil {
			e.onMemoryEvent(true, nil)
		}
		err := e.memory.Update(ctx, draft.NewMessages)

		if e.onMemoryEvent != nil {
			e.onMemoryEvent(false, err)
		}
		if err != nil {
			log.Printf("update memory: %v", err)
		}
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

	if e.memory != nil {
		replaceMap["{memory}"] = e.memory.String()
	} else {
		replaceMap["{memory}"] = ""
	}
	if e.skillManager != nil {
		replaceMap["{skills}"] = e.skillManager.FormatForPrompt()
	} else {
		replaceMap["{skills}"] = "No skills available."
	}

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

func (e *Engine) SetMemoryEventHook(hook func(running bool, err error)) {
	e.onMemoryEvent = hook
}
