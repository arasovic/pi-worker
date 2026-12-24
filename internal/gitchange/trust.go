package gitchange

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// trustInputs is what decides whether git's later answers can be believed,
// read before a worker could change any of it.
type trustInputs struct {
	hiding  string // what already hid changes, see hidingSetting
	ignores ignoreRules
}

func snapshotTrust(ctx context.Context, root string) (*trustInputs, error) {
	var trust trustInputs
	var err error
	if trust.hiding, err = hidingSetting(ctx, root); err != nil {
		return nil, err
	}
	if trust.ignores, err = snapshotIgnoreRules(ctx, root); err != nil {
		return nil, err
	}
	return &trust, nil
}

// check returns why an empty diff cannot be taken to mean no change, or nil. A
// setting that hides changes counts even when the run did not set it. An ignore
// rule that changed during the run can hide what the run wrote.
func (t *trustInputs) check(ctx context.Context, root string) error {
	hiding := t.hiding
	if hiding == "" {
		var err error
		if hiding, err = hidingSetting(ctx, root); err != nil {
			return err
		}
	}
	if hiding == "" {
		changed, err := t.ignores.changed(ctx, root)
		if err != nil || changed == "" {
			return err
		}
		hiding = changed + " changed during the run"
	}
	return fmt.Errorf("%s, so git may hide changes", hiding)
}

// hidingSetting names the first setting that lets git report no change for a
// file that changed, or returns "".
func hidingSetting(ctx context.Context, root string) (string, error) {
	out, err := gitexec.Run(ctx, root, "ls-files", "-v", "-z", "--")
	if err != nil {
		return "", err
	}
	if marked, err := parseIndexMarkers(out); err != nil || marked != "" {
		return marked, err
	}
	for _, key := range []string{"core.trustctime", "core.fileMode"} {
		value, err := gitConfigValue(ctx, root, "--bool", key)
		if err != nil {
			return "", err
		}
		// Both are true when unset.
		if value != "" && value != "true" {
			return key + " is " + value, nil
		}
	}
	return "", nil
}

// gitConfigValue returns "" for an unset key.
func gitConfigValue(ctx context.Context, root string, args ...string) (string, error) {
	out, err := gitexec.Run(ctx, root, append([]string{"config", "--get"}, args...)...)
	value := strings.TrimSpace(out)
	if value == "" && exitedOne(err) {
		return "", nil
	}
	return value, err
}

// exitedOne reports whether git exited 1. That is an answer from git config
// for an unset key, and from git diff --no-index for a difference.
func exitedOne(err error) bool {
	var gitErr *gitexec.Error
	return errors.As(err, &gitErr) && gitErr.ExitCode == 1
}
