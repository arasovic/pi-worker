package durable

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReplaceFileWritesOwnerOnlyContent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.json")
	if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceFile(path, []byte("new")); err != nil {
		t.Fatalf("ReplaceFile: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil || string(data) != "new" {
		t.Fatalf("content = %q, %v", data, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", info.Mode().Perm())
	}
}

func TestReplaceFileErrorsNameTheStepAndWrapTheCause(t *testing.T) {
	dir := t.TempDir()
	err := ReplaceFile(filepath.Join(dir, "missing", "state.json"), nil)
	if err == nil || !strings.HasPrefix(err.Error(), "create temporary file: ") || !errors.Is(errors.Unwrap(err), fs.ErrNotExist) {
		t.Fatalf("missing directory: %v", err)
	}

	// A directory with an entry cannot be renamed over.
	target := filepath.Join(dir, "state.json")
	if err := os.MkdirAll(filepath.Join(target, "entry"), 0o700); err != nil {
		t.Fatal(err)
	}
	err = ReplaceFile(target, []byte("new"))
	if err == nil || !strings.HasPrefix(err.Error(), "replace: ") || errors.Unwrap(err) == nil {
		t.Fatalf("rename over a directory: %v", err)
	}
	entries, readErr := os.ReadDir(dir)
	if readErr != nil || len(entries) != 1 {
		t.Fatalf("entries = %v, %v, want only the target", entries, readErr)
	}
}
