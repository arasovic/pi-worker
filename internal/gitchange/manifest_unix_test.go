//go:build darwin || linux

package gitchange

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// Re-pointing a symlink at a target of the same length and restoring its time
// leaves every stat field alone.
func TestRepointedSymlinkIsReported(t *testing.T) {
	t.Parallel()
	dir := newRepo(t)
	link := filepath.Join(dir, "link")
	if err := os.Symlink("target-one", link); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}

	report := measure(t, dir, nil, func() {
		remove(t, dir, "link")
		if err := os.Symlink("target-two", link); err != nil {
			t.Fatal(err)
		}
		// Lutimes sets the time on the link itself. Chtimes follows it.
		restored := unix.NsecToTimeval(info.ModTime().UnixNano())
		if err := unix.Lutimes(link, []unix.Timeval{restored, restored}); err != nil {
			t.Fatal(err)
		}
	})

	wantFiles(t, report.Changes, "added link +1 -0 dirtyBefore")
}
