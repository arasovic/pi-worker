package gitchange

import (
	"slices"
	"testing"
)

func TestMovedPaths(t *testing.T) {
	t.Parallel()
	got := movedPaths(
		map[string]int{"z": 1, "changed": 1, "same": 1},
		map[string]int{"changed": 2, "same": 1, "a": 1})
	if want := []string{"a", "changed", "z"}; !slices.Equal(got, want) {
		t.Errorf("moved = %v, want %v", got, want)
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
