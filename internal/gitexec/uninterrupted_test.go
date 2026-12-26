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

	if _, bounded := ctx.Deadline(); !bounded {
		t.Error("the context has no deadline")
	}
	if gitenv.CtrlCReaches(ctx, t) || !gitenv.CtrlCReaches(t.Context(), t) {
		t.Error("want Ctrl-C to reach every other git command")
	}
	// Ctrl-C can come before git has left that group.
	const once = "alias.once=!test -e started && echo done || { touch started; kill -INT $PPID; }"
	if out, err := gitexec.RunAt(ctx, t.TempDir(), "-c", once, "once"); out != "done\n" || err != nil {
		t.Errorf("Run = %q, %v, want git to run again", out, err)
	}
}
