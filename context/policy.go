package context

import "context"

type Policy interface {
	Name() string
	ShouldApply(ctx context.Context, engine *Engine) bool
	Apply(contet context.Context, engine *Engine) (PolicyResult, error)
}
