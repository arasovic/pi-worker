//go:build darwin || linux

package admission

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLockFilesAreForTheOwnerOnly(t *testing.T) {
	for name, existing := range map[string]bool{"new directory": false, "existing wider modes": true} {
		root := filepath.Join(t.TempDir(), "missing", "root")
		if existing {
			if err := os.MkdirAll(root, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "queue.lock"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		unlock, err := lockState(root)
		if err != nil {
			t.Fatalf("%s: lockState: %v", name, err)
		}
		unlock()
		assertMode(t, root, 0o700)
		assertMode(t, filepath.Join(root, "queue.lock"), 0o600)
	}
}

func TestLockIsExclusive(t *testing.T) {
	root := t.TempDir()
	unlock, err := lockState(root)
	if err != nil {
		t.Fatal(err)
	}
	second := make(chan error, 1)
	go func() {
		unlockSecond, err := lockState(root)
		if err == nil {
			unlockSecond()
		}
		second <- err
	}()
	select {
	case err := <-second:
		t.Fatalf("a second lockState returned while the lock was held: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	unlock() // a second call does nothing
	select {
	case err := <-second:
		if err != nil {
			t.Fatalf("second lockState: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second lockState did not get the released lock")
	}
}

func TestLockRefusesSymlinkedLockFile(t *testing.T) {
	for name, dangling := range map[string]bool{"link to a file": false, "dangling link": true} {
		target := filepath.Join(t.TempDir(), "target")
		if !dangling {
			if err := os.WriteFile(target, []byte("data"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		root := t.TempDir()
		if err := os.Symlink(target, filepath.Join(root, "queue.lock")); err != nil {
			t.Fatal(err)
		}
		if _, err := lockState(root); err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Errorf("%s: lockState = %v, want a symbolic link refusal", name, err)
		}
		if !dangling {
			if got := readFile(t, target); got != "data" {
				t.Errorf("%s: target = %q, want it unchanged", name, got)
			}
		} else if _, err := os.Lstat(target); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: the link target was created: %v", name, err)
		}
	}
}
