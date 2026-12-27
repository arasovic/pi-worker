package gitexec

import (
	"context"
	"time"
)

type uninterruptedKey struct{}

// UninterruptedContext returns a context for git commands that must not be cut
// off. They go on for up to limit after ctx is over, and a Ctrl-C at the
// terminal does not reach them, because people press it more than once.
func UninterruptedContext(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	uninterrupted, cancel := context.WithCancel(context.WithValue(context.WithoutCancel(ctx), uninterruptedKey{}, true))
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(limit, cancel) })
	return uninterrupted, func() {
		stop()
		cancel()
	}
}

func isUninterrupted(ctx context.Context) bool {
	return ctx.Value(uninterruptedKey{}) != nil
}
