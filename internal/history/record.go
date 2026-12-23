package history

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// removeRunRecord deletes one record after re-validating the facts
// the delete is allowed to rely on, against the exact path being
// removed even though runlogList already produced it: the path is
// inside the records directory — compared lexically, so a symlink is
// never followed, and the removal removes a link itself, never its
// target — and its name ends in .jsonl. The reader's filter is the
// primary guard; this is cheap defence in depth for the product's
// first delete, and it means reported.json, a .reported.json.tmp-*
// stage, or any other file can never be reached here. The removal
// goes through the caller's single opened root, by bare name:
// os.Remove would resolve every parent component of the full path, so
// a records directory swapped after selection could redirect it at a
// file prune never listed, while a remove relative to the handle is
// pinned to the directory resolved before the first delete.
//
// What the name refers to now is then examined through that same
// handle — one Lstat answers the freshness, identity, and type
// questions, in that order — and only after all three pass is the
// name removed:
//
//   - a name that cannot be looked up — the record vanished, or the
//     directory stopped answering — is refused like any other delete
//     failure, and the caller's exit 9 says the run was not deleted;
//   - a record classified unknown at selection whose file was
//     modified within the grace window is spared, exactly as
//     selection would have spared it, and before anything else: the
//     freshness check during selection ran before the question, and
//     a record stale then may be in the middle of being written now.
//     A record touched during the prompt has by definition changed
//     since it was listed, so identity is asked after freshness —
//     asked first, it would turn today's kept into a refusal. The
//     consequence is accepted: a name that now holds a different
//     file — even a directory — is not refused, because neither the
//     identity nor the type question is asked of a spared record;
//     the record is still reported as kept, with exit 0. Sparing
//     destroys nothing, so nothing is risked by asking no more
//     questions. The caller reports it as kept, and sparing never
//     counts as a failure. A record with any other outcome is
//     deleted whatever its modification time;
//   - the file must be the one that was listed when the candidate was
//     chosen — os.SameFile against the info the caller captured at
//     selection, plus an unchanged size and modification time.
//     Anything else is refused: the name no longer holds what was
//     shown. A candidate whose selection-time lookup failed carries
//     no info at all, and the same refusal applies — nothing about
//     the file now at the name was ever shown;
//   - a regular file or a symlink may be removed; anything else — a
//     directory, a device, a socket, a named pipe — is refused by
//     what it is. Removing a symlink removes the link, never its
//     target.
//
// Three ceilings are accepted by design, and each names its own
// failure direction:
//
//   - The name can still be replaced between the Lstat and the
//     Remove: the window is now the few instructions between two
//     syscalls instead of the whole time a person spends reading a
//     prompt, and nothing in it waits on anybody, but POSIX offers no
//     way to unlink a specific inode. A delete that lands in that
//     window removes whatever holds the name then.
//   - A modification time can be forged, and a wall-clock jump or a
//     coarse filesystem timestamp can make a record that was just
//     written look older than the grace window. The grace window is
//     a courtesy to a writer, not a security boundary.
//   - The identity comparisons — the same file, the same size, the
//     same modification time — compare the name against what a
//     lookup can see, never against content. A record rewritten in
//     place during the prompt with different bytes of the same
//     length, whose modification time is then set back, or one
//     written twice within a single tick of a filesystem whose
//     timestamps are coarse, passes all three and is deleted. Closing
//     the ceiling would mean reading and comparing every record's
//     content at the delete. This gate is a courtesy to a writer and
//     a guard against accident, not a defence against someone
//     deliberately hiding a swap. The failure direction: the delete
//     removes a file whose content is no longer what was listed, and
//     the summary reports it under the listed run's id.
func removeRunRecord(root *os.Root, dir string, run runlog.Run, listed os.FileInfo) (spared bool, err error) {
	path := run.Path
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false, fmt.Errorf("refusing to delete %q: outside the records directory", path)
	}
	if !strings.HasSuffix(path, ".jsonl") {
		return false, fmt.Errorf("refusing to delete %q: not a .jsonl record", path)
	}
	base := filepath.Base(path)

	info, err := root.Lstat(base)
	if err != nil {
		return false, fmt.Errorf("refusing to delete %q: cannot be examined: %v", path, err)
	}
	// Freshness first: a record classified unknown at selection whose
	// file is fresh now is a record that may be being written right
	// now, whatever the file looks like — this check must run before
	// the identity check, because a record touched during the prompt
	// has by definition changed since it was listed, and identity
	// would refuse what freshness is meant to keep.
	if run.Outcome == "unknown" && time.Since(info.ModTime()) <= pruneGraceWindow {
		return true, nil
	}
	// Identity: the file under the name must be the file that was
	// listed when the candidate was chosen. A name that holds a
	// different file — a replacement, a freshly written file of the
	// same name, or nothing the selection ever captured — is refused:
	// the delete would remove something prune never showed.
	if listed == nil || !os.SameFile(listed, info) || listed.Size() != info.Size() || !listed.ModTime().Equal(info.ModTime()) {
		return false, fmt.Errorf("refusing to delete %q: no longer the record that was listed", path)
	}
	// Type: a regular file or a symlink may be removed — a symlink
	// removal takes the link, never its target — and anything else
	// under a record's name is refused by what it is.
	if !info.Mode().IsRegular() && info.Mode()&os.ModeSymlink == 0 {
		return false, fmt.Errorf("refusing to delete %q: not a regular file or symlink", path)
	}
	if err := root.Remove(base); err != nil {
		return false, err
	}
	return false, nil
}
