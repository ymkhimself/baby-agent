package context

import "context"

// 截断策略

type TruncatePolicy struct {
	// KeepRecentMessages 表示最少保留的最近消息数量。
	KeepRecentMessages int
	// UsageThreshold 表示上下文使用率超过该值时触发截断。
	UsageThreshold float64
}

func NewTruncatePolicy(keepRecentMessages int, usageThreshold float64) *TruncatePolicy {
	return &TruncatePolicy{
		KeepRecentMessages: keepRecentMessages,
		UsageThreshold:     usageThreshold,
	}
}

func (p TruncatePolicy) Name() string {
	return "truncate"
}

func (p TruncatePolicy) ShouldApply(ctx context.Context, engine *Engine) bool {
	return engine.GetContextUsage() >= p.UsageThreshold
}

func (p TruncatePolicy) Apply(context context.Context, engine *Engine) (PolicyResult, error) {
	if len(engine.messages) <= p.KeepRecentMessages {
		return PolicyResult{
			engine.messages,
			engine.contextTokens,
		}, nil
	}

	prefix := 0
	// 如果第一条是摘要消息，就要保留，prefix往前挪一点
	if len(engine.messages) > 0 && isSummaryMessage(engine.messages[0].Message) {
		prefix = 1
	}

	toRemove := len(engine.messages) - p.KeepRecentMessages
	removeIdx := toRemove - 1
	for i := toRemove - 1; i >= prefix; i-- { // 往前去找用户消息，找到最后一条用户消息，保留这个user之后的消息，再往前的就可以删掉了
		if engine.messages[i].Message.OfUser != nil {
			removeIdx = i
			break
		}
	}
	if removeIdx <= prefix {
		return PolicyResult{
			Messages:      engine.messages,
			ContextTokens: engine.contextTokens,
		}, nil
	}

	removedTokens := 0

	for i := prefix; i < removeIdx; i++ {
		removedTokens += engine.messages[i].Tokens
	}
	kept := engine.messages[removeIdx:]
	if prefix == 1 {
		kept = append([]messageWrap{engine.messages[0]}, kept...)
	}
	return PolicyResult{
		Messages:      kept,
		ContextTokens: engine.contextTokens - removedTokens,
	}, nil
}