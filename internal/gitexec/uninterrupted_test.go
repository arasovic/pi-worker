package gitexec_test

import (
	"context"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/gitexec"
	"github.com/arasovic/pi-worker/internal/testutil/gitenv"
)

func TestUninterruptedGitGoesOnAfterCtrlC(t *testing.T) {
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	ctx, cancel := gitexec.UninterruptedContext(ended, time.Minute)
	defer cancel()

	if gitenv.CtrlCReaches(ctx, t) || !gitenv.CtrlCReaches(t.Context(), t) {
		t.Error("want Ctrl-C to reach every other git command")
	}
	// Ctrl-C can come before git has left that group.
	const once = "alias.once=!test -e started && echo done || { touch started; kill -INT $PPID; }"
	if out, err := gitexec.RunAt(ctx, t.TempDir(), "-c", once, "once"); out != "done\n" || err != nil {
		t.Errorf("Run = %q, %v, want git to run again", out, err)
	}
}

// The limit is for a git that hangs. One on a slow disk may take longer.
func TestUninterruptedContextEndsOnlyAfterItsParent(t *testing.T) {
	parent, end := context.WithCancel(t.Context())
	ctx, cancel := gitexec.UninterruptedContext(parent, 0)
	defer cancel()
	if ctx.Err() != nil {
		t.Error("the context is over before its parent")
	}
	end()
	<-ctx.Done()
}
