package snapshot

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Load, Replace and Remove follow no symbolic link and take only a regular
// file in a real directory.
func TestStoreRefusesUnexpectedPaths(t *testing.T) {
	const outsideText = "outside"
	// Each plant puts something unexpected at the run directory or the snapshot.
	plants := map[string]func(t *testing.T, runDir, path, outside string) error{
		"linked run directory": func(t *testing.T, runDir, path, outside string) error {
			moved := filepath.Join(filepath.Dir(outside), "run")
			return errors.Join(os.Rename(runDir, moved), os.Symlink(moved, runDir))
		},
		"file as run directory": func(t *testing.T, runDir, path, outside string) error {
			return errors.Join(os.RemoveAll(runDir), os.WriteFile(runDir, nil, 0o600))
		},
		"linked snapshot": func(t *testing.T, runDir, path, outside string) error {
			return errors.Join(os.Remove(path), os.Symlink(outside, path))
		},
		"dangling snapshot link": func(t *testing.T, runDir, path, outside string) error {
			return errors.Join(os.Remove(path), os.Symlink(outside+"-missing", path))
		},
		"directory as snapshot": func(t *testing.T, runDir, path, outside string) error {
			return errors.Join(os.Remove(path), os.Mkdir(path, 0o700))
		},
	}
	for _, tc := range []struct {
		plant                 string
		load, replace, remove string
	}{
		{"linked run directory", "read through a symbolic link", "read through a symbolic link", "remove through a symbolic link"},
		{"file as run directory", "not a directory", "not a directory", "not a directory"},
		{"linked snapshot", "read through a symbolic link", "replace through a symbolic link", "remove through a symbolic link"},
		{"dangling snapshot link", "read through a symbolic link", "replace through a symbolic link", "remove through a symbolic link"},
		{"directory as snapshot", "not a regular file", "not a regular file", "not a regular file"},
	} {
		t.Run(tc.plant, func(t *testing.T) {
			root := t.TempDir()
			store := newStore(t, root)
			snap := newSnapshot(t)
			createRun(t, store, snap)
			outside := filepath.Join(t.TempDir(), "outside")
			if err := os.WriteFile(outside, []byte(outsideText), 0o600); err != nil {
				t.Fatal(err)
			}
			runDir := filepath.Join(root, snap.RunID)
			if err := plants[tc.plant](t, runDir, snapshotPath(root, snap.RunID), outside); err != nil {
				t.Fatal(err)
			}

			_, loadErr := store.Load(snap.RunID)
			for op, got := range map[string]struct {
				err  error
				want string
			}{
				"Load":    {loadErr, tc.load},
				"Replace": {store.Replace(running(snap)), tc.replace},
				"Remove":  {store.Remove(snap.RunID), tc.remove},
			} {
				if got.err == nil || !strings.Contains(got.err.Error(), got.want) {
					t.Errorf("%s = %v, want %q", op, got.err, got.want)
				}
			}
			if _, err := os.Lstat(runDir); err != nil || readFile(t, outside) != outsideText {
				t.Errorf("a refusal changed something: %v", err)
			}
		})
	}
}

func TestCreateRefusesALinkedRoot(t *testing.T) {
	target := t.TempDir()
	root := filepath.Join(t.TempDir(), "root")
	if err := os.Symlink(target, root); err != nil {
		t.Fatal(err)
	}
	_, err := newStore(t, root).Create(newSnapshot(t))
	if err == nil || !strings.Contains(err.Error(), "refusing to write through a symbolic link") {
		t.Fatalf("Create = %v, want a symbolic link refusal", err)
	}
	if got := dirNames(t, target); len(got) != 0 {
		t.Fatalf("link target holds %q, want nothing", got)
	}
}
