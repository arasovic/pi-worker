package history

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// removeRecord deletes one flat record through root, the opened records
// directory dir. It checks again what the delete relies on, although the
// reader produced the path: it is lexically inside dir, so no link is
// followed, and it ends in .jsonl. reported.json and its stages can therefore
// never be reached. The delete is by bare name in root, where os.Remove would
// resolve every parent of the full path again.
//
// One Lstat through root then answers three questions, in this order:
//
//   - Freshness. A record that could not be read when chosen and has changed
//     within the grace window is spared. This comes before identity, because a
//     record touched during the question has changed by definition. Nothing
//     more is asked of a spared record: keeping it destroys nothing.
//   - Identity. It is the same file, size and modification time as when
//     chosen. A replacement, or a file that was not there then, is refused.
//   - Type. A regular file or a link is removed, a link as a link. Anything
//     else is refused.
//
// Three limits are accepted. The name can be replaced between the Lstat and
// the Remove, and POSIX cannot unlink a particular file. A modification time
// can be forged or moved by a clock jump, so the grace window is a courtesy to
// a writer and no security boundary. Identity never reads content: a rewrite
// of the same length with its old timestamp restored passes.
func removeRecord(root *os.Root, dir string, run runlog.Run, listed os.FileInfo) (spared, error) {
	path := run.Path
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("refusing to delete %q: outside the records directory", path)
	}
	if !strings.HasSuffix(path, ".jsonl") {
		return "", fmt.Errorf("refusing to delete %q: not a .jsonl record", path)
	}
	name := filepath.Base(path)

	info, err := root.Lstat(name)
	if err != nil {
		return "", fmt.Errorf("refusing to delete %q: cannot be examined: %v", path, err)
	}
	if run.Outcome == runlog.OutcomeUnknown && fresh(info) {
		return sparedUnreadable, nil
	}
	if listed == nil || !os.SameFile(listed, info) || listed.Size() != info.Size() || !listed.ModTime().Equal(info.ModTime()) {
		return "", fmt.Errorf("refusing to delete %q: no longer the record that was listed", path)
	}
	if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return "", fmt.Errorf("refusing to delete %q: not a regular file or symlink", path)
	}
	return "", root.Remove(name)
}
