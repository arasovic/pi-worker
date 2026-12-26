package gitexec

import (
	"context"
	"time"
)

type uninterruptedKey struct{}

// UninterruptedContext returns a context for git commands that must not be cut
// off. They go on for up to limit although ctx may be over, and a Ctrl-C at the
// terminal does not reach them, because people press it more than once.
func UninterruptedContext(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	ctx = context.WithValue(context.WithoutCancel(ctx), uninterruptedKey{}, true)
	return context.WithTimeout(ctx, limit)
}

func isUninterrupted(ctx context.Context) bool {
	return ctx.Value(uninterruptedKey{}) != nil
}
