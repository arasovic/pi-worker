package gitchange

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestFileStampEqual(t *testing.T) {
	t.Parallel()
	base := fileStamp{size: 10, modTime: time.Unix(100, 0), hashed: true, contentHash: sha256.Sum256([]byte("a")), descendants: []string{"x"}}
	if !fileStampEqual(base, base) {
		t.Error("a stamp differs from itself")
	}
	for name, change := range map[string]func(*fileStamp){
		"absent":      func(s *fileStamp) { s.absent = true },
		"size":        func(s *fileStamp) { s.size++ },
		"modTime":     func(s *fileStamp) { s.modTime = s.modTime.Add(time.Second) },
		"exec":        func(s *fileStamp) { s.exec = true },
		"kind":        func(s *fileStamp) { s.kind = os.ModeSymlink },
		"hashed":      func(s *fileStamp) { s.hashed = false },
		"contentHash": func(s *fileStamp) { s.contentHash = sha256.Sum256([]byte("b")) },
		"dir":         func(s *fileStamp) { s.dir = true },
		"gitMarker":   func(s *fileStamp) { s.gitMarker = true },
		"descendants": func(s *fileStamp) { s.descendants = []string{"y"} },
	} {
		other := base
		change(&other)
		if fileStampEqual(base, other) || fileStampEqual(other, base) {
			t.Errorf("stamps that differ in %s are equal", name)
		}
	}
	// nil means not a replaced tracked file, empty means one with nothing in it.
	if fileStampEqual(fileStamp{}, fileStamp{descendants: []string{}}) {
		t.Error("nil and empty descendants are equal")
	}
}

func TestMovedPaths(t *testing.T) {
	t.Parallel()
	one, two := fileStamp{size: 1}, fileStamp{size: 2}
	got := movedPaths(
		map[string]fileStamp{"z": one, "changed": one, "same": one},
		map[string]fileStamp{"changed": two, "same": one, "a": one}, fileStampEqual)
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
	stamp, err := snapshotStamp(dir, "link")
	if err != nil {
		t.Fatal(err)
	}
	if same, err := stampMatches(dir, "link", stamp); err != nil || !same {
		t.Fatalf("untouched symlink: same = %v, %v, want true", same, err)
	}

	remove(t, dir, "link")
	write(t, dir, "link", "payload")
	if err := os.Chmod(link, info.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(link, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if same, err := stampMatches(dir, "link", stamp); err != nil || same {
		t.Errorf("file in place of the symlink: same = %v, %v, want false", same, err)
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
	_, statErr := lstat(dir, "sub/file.txt/below")
	remove(t, dir, "sub/file.txt")
	_, _, openErr := hashPathContent(dir, "sub/file.txt", info)
	for want, err := range map[string]error{
		"lstat sub/file.txt/below: not a directory":    statErr,
		"open sub/file.txt: no such file or directory": openErr,
	} {
		if err == nil || err.Error() != want {
			t.Errorf("error = %v, want %q", err, want)
		}
	}
}
