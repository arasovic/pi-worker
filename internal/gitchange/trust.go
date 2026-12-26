package gitchange

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// trustInputs is what decides whether git's later answers can be believed,
// read before a worker could change any of it.
type trustInputs struct {
	hiding  string       // what already hid changes, see hidingSetting
	leftOut indexEntries // whose files are not checked out, see hiddenFile
	ignores ignoreRules
}

// indexEntries identifies entries of the index by the hash of their records. A
// sparse checkout can leave out hundreds of thousands of files.
type indexEntries map[[sha256.Size]byte]bool

func snapshotTrust(ctx context.Context, root string) (*trustInputs, error) {
	var trust trustInputs
	var err error
	if trust.hiding, trust.leftOut, err = hidingSetting(ctx, root, nil); err != nil {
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
		if hiding, _, err = hidingSetting(ctx, root, t.leftOut); err != nil {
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
// file that changed, or returns "". See hiddenFile for known and leftOut.
func hidingSetting(ctx context.Context, root string, known indexEntries) (hiding string, leftOut indexEntries, err error) {
	hiding, leftOut, err = hiddenFile(ctx, root, known)
	if err != nil || hiding != "" {
		return hiding, nil, err
	}
	for _, key := range []string{"core.trustctime", "core.fileMode"} {
		value, err := gitConfigValue(ctx, root, "--bool", key)
		if err != nil {
			return "", nil, err
		}
		// Both are true when unset.
		if value != "" && value != "true" {
			return key + " is " + value, nil, nil
		}
	}
	return "", leftOut, nil
}

// hiddenFile names the first file that git may not compare, or returns "". A
// sparse checkout marks each file that it leaves out. git hides nothing there as
// long as there is no file, so these entries are returned as leftOut. After the
// run only the known ones count, because a worker can delete a file and mark it.
// known is nil before the run.
func hiddenFile(ctx context.Context, root string, known indexEntries) (hidden string, leftOut indexEntries, err error) {
	out, err := gitexec.Run(ctx, root, "ls-files", "-v", "-s", "-z", "--")
	if err != nil {
		return "", nil, err
	}
	leftOut = indexEntries{}
	files := lookup{root: root}
	for _, record := range nulSplit(out) {
		tag, path, err := parseIndexRecord(record)
		switch {
		case err != nil:
			return "", nil, err
		case 'a' <= tag && tag <= 'z':
			return fmt.Sprintf("%q is marked assume-unchanged", path), nil, nil
		case tag != 'S':
			continue
		}
		missing, err := files.missing(path)
		if err != nil {
			return "", nil, err
		}
		entry := sha256.Sum256([]byte(record))
		if !missing || known != nil && !known[entry] {
			return fmt.Sprintf("%q is marked skip-worktree", path), nil, nil
		}
		leftOut[entry] = true
	}
	return "", leftOut, nil
}

// lookup finds out which index entries have no file. git lists the entries of a
// directory in a row, so one that is not there is looked up once.
type lookup struct {
	root       string
	missingDir string // the last one
}

func (l *lookup) missing(path string) (bool, error) {
	dir := filepath.Dir(path)
	if dir == l.missingDir {
		return true, nil
	}
	if _, err := lstat(l.root, dir); os.IsNotExist(err) {
		l.missingDir = dir
		return true, nil
	}
	_, err := lstat(l.root, path)
	if os.IsNotExist(err) {
		return true, nil
	}
	return false, err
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
