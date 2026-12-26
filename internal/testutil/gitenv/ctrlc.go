package gitenv

import (
	"context"
	"testing"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// CtrlCReaches reports whether git commands that get ctx are in the process
// group of the test. The terminal sends Ctrl-C to that group.
func CtrlCReaches(ctx context.Context, t *testing.T) bool {
	t.Helper()
	group := func(ctx context.Context) string {
		out, err := gitexec.RunAt(ctx, t.TempDir(), "-c", "alias.group=!ps -o pgid= -p $$", "group")
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	return group(ctx) == group(t.Context())
}
