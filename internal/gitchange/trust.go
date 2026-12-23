package gitchange

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// trustInputs is what decides whether git's later answers can be believed,
// read before a worker could change any of it.
type trustInputs struct {
	unsafeIndex bool // an entry is skip-worktree or assume-unchanged
	trustCtime  bool // core.trustctime
	fileMode    bool // core.fileMode
	ignores     ignoreRules
}

func snapshotTrust(ctx context.Context, root string) (*trustInputs, error) {
	var trust trustInputs
	var err error
	if trust.unsafeIndex, err = readIndexMarkers(ctx, root); err != nil {
		return nil, fmt.Errorf("git ls-files metadata: %w", err)
	}
	if trust.trustCtime, err = readBoolSetting(ctx, root, "core.trustctime"); err != nil {
		return nil, fmt.Errorf("git config core.trustctime: %w", err)
	}
	if trust.fileMode, err = readBoolSetting(ctx, root, "core.fileMode"); err != nil {
		return nil, fmt.Errorf("git config core.fileMode: %w", err)
	}
	if trust.ignores, err = snapshotIgnoreRules(ctx, root); err != nil {
		return nil, err
	}
	return &trust, nil
}

// holds reports whether an empty diff can be taken to mean no change. A marked
// index entry, core.trustctime=false or core.fileMode=false hides changes even
// when the run did not set it. Anything that changed during the run can hide
// what the run wrote.
func (t *trustInputs) holds(ctx context.Context, root string) bool {
	if t.unsafeIndex || !t.trustCtime || !t.fileMode {
		return false
	}
	drifted, err := t.drifted(ctx, root)
	return err == nil && !drifted
}

// drifted reads the inputs again. It is called only when holds found them
// trustworthy before the run, so any other value is a change.
func (t *trustInputs) drifted(ctx context.Context, root string) (bool, error) {
	if unsafeIndex, err := readIndexMarkers(ctx, root); err != nil || unsafeIndex {
		return true, err
	}
	for _, key := range []string{"core.trustctime", "core.fileMode"} {
		if value, err := readBoolSetting(ctx, root, key); err != nil || !value {
			return true, err
		}
	}
	return t.ignores.drifted(ctx, root)
}

func readIndexMarkers(ctx context.Context, root string) (bool, error) {
	out, err := gitexec.Run(ctx, root, "ls-files", "-v", "-z", "--")
	if err != nil {
		return false, err
	}
	return parseIndexMarkers(out)
}

// readBoolSetting reads a boolean that git takes as true when unset.
func readBoolSetting(ctx context.Context, root, key string) (bool, error) {
	value, err := gitConfigValue(ctx, root, "--bool", key)
	if err != nil {
		return false, err
	}
	switch value {
	case "", "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, fmt.Errorf("unexpected %s value %q", key, value)
}

// gitConfigValue returns "" for an unset key, for which git exits 1.
func gitConfigValue(ctx context.Context, root string, args ...string) (string, error) {
	out, err := gitexec.Run(ctx, root, append([]string{"config", "--get"}, args...)...)
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 && strings.TrimSpace(out) == "" {
			return "", nil
		}
		return "", err
	}
	return strings.TrimSpace(out), nil
}
