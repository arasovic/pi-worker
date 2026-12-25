package gitchange

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestMovedPaths(t *testing.T) {
	t.Parallel()
	one, two := fileStamp{size: 1}, fileStamp{size: 2}
	got := movedPaths(
		map[string]fileStamp{"z": one, "changed": one, "same": one},
		map[string]fileStamp{"changed": two, "same": one, "a": one})
	if want := []string{"a", "changed", "z"}; !slices.Equal(got, want) {
		t.Errorf("moved = %v, want %v", got, want)
	}
}

// A symlink and a file holding its target agree on size, time and content hash.
func TestStampTellsASymlinkFromItsTargetText(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink("payload", link); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	before, err := snapshotStamp(dir, rawChange{path: "link"})
	if err != nil {
		t.Fatal(err)
	}

	remove(t, dir, "link")
	write(t, dir, "link", "payload")
	if err := os.Chmod(link, info.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(link, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	after, err := snapshotStamp(dir, rawChange{path: "link"})
	if err != nil || before == after {
		t.Errorf("the file has the stamp of the symlink: %+v, %v", after, err)
	}
}

// The manifest names files relative to the repository root, so errors do too.
func TestFileErrorsNameTheRepositoryPath(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, "sub/file.txt", "text")
	info, err := lstat(dir, "sub/file.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, statErr := lstat(dir, "sub/\x00")
	remove(t, dir, "sub/file.txt")
	_, _, openErr := hashPathContent(dir, "sub/file.txt", info)
	for want, err := range map[string]error{
		"lstat sub/\x00: invalid argument":             statErr,
		"open sub/file.txt: no such file or directory": openErr,
	} {
		if err == nil || err.Error() != want {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
}
