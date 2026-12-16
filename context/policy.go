package context

import "context"

// PolicyResult policy 执行结果
type PolicyResult struct {
	Messages      []messageWrap // 新的消息列表
	ContextTokens int           // 新的 context token 计数
}

type Policy interface {
	Name() string
	ShouldApply(ctx context.Context, engine *Engine) bool
	Apply(context context.Context, engine *Engine) (PolicyResult, error)
}