//go:build darwin || linux

package gitchange

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestChangesDirtyBeforeStateUntrackedSymlinkRewriteReported(t *testing.T) {
	// A symlink's content is its target string, and that content can be
	// rewritten in place without moving the stat stamp: re-pointing a
	// pre-existing untracked symlink at a different target of the same
	// byte length leaves size, modification time, and the mode's
	// symlink bit unchanged, so a stat-only stamp would subtract the
	// move. The pre-run snapshot captures the target string, and the
	// subtraction sees the re-pointing; the manifest lists the symlink.
	dir := newGitRepo(t)
	if err := os.Symlink("target-one.txt", filepath.Join(dir, "stray-link")); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	info, err := os.Lstat(filepath.Join(dir, "stray-link"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	stampTime := info.ModTime()
	result := runWithChanges(t, mutate(func(dir string) error {
		if err := os.Remove(filepath.Join(dir, "stray-link")); err != nil {
			return err
		}
		if err := os.Symlink("target-two.txt", filepath.Join(dir, "stray-link")); err != nil {
			return err
		}

		// Lutimes sets the time on the link itself. Chtimes follows the link.
		restored := unix.NsecToTimeval(stampTime.UnixNano())
		return unix.Lutimes(filepath.Join(dir, "stray-link"), []unix.Timeval{restored, restored})
	}), dir)
	changes := result.Changes
	if changes == nil || changes.Omitted != "" {
		t.Fatalf("changes = %#v, want a measured manifest", changes)
	}
	if changes.TotalFiles != 1 || len(changes.Files) != 1 || changes.Truncated {
		t.Fatalf("changes = %#v, want the re-pointed symlink in the manifest", changes)
	}
	file := changes.Files[0]
	if file.Path != "stray-link" || file.Status != "added" || !file.DirtyBefore {
		t.Fatalf("file = %#v, want stray-link added with dirtyBefore", file)
	}
}
