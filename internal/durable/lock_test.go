//go:build darwin || linux

package durable

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLockIsExclusive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	unlock, err := Lock(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := TryLock(path); !errors.Is(err, ErrLocked) {
		t.Errorf("TryLock of a taken lock = %v, want ErrLocked", err)
	}
	second := make(chan error, 1)
	go func() {
		unlockSecond, err := Lock(path)
		if err == nil {
			unlockSecond()
		}
		second <- err
	}()
	select {
	case err := <-second:
		t.Fatalf("a second Lock returned while the lock was held: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	unlock()
	unlock() // a second call does nothing
	select {
	case err := <-second:
		if err != nil {
			t.Fatalf("second Lock: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the second Lock did not get the released lock")
	}
	unlock, err = TryLock(path)
	if err != nil {
		t.Fatalf("TryLock of a free lock: %v", err)
	}
	unlock()
}

func TestLockFileIsForTheOwnerOnly(t *testing.T) {
	created := filepath.Join(t.TempDir(), "created")
	existing := filepath.Join(t.TempDir(), "existing")
	if err := os.WriteFile(existing, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{created, existing} {
		unlock, err := Lock(path)
		if err != nil {
			t.Fatal(err)
		}
		unlock()
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Errorf("%s = %v, %v, want mode 0600", filepath.Base(path), info, err)
		}
	}
}

func TestLockRefusesSymbolicLink(t *testing.T) {
	for name, dangling := range map[string]bool{"link to a file": false, "dangling link": true} {
		dir := t.TempDir()
		target, path := filepath.Join(dir, "target"), filepath.Join(dir, "lock")
		if !dangling {
			if err := os.WriteFile(target, []byte("data"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		if _, err := Lock(path); err == nil || !strings.Contains(err.Error(), "symbolic link") {
			t.Errorf("%s: Lock = %v, want a symbolic link refusal", name, err)
		}
		data, err := os.ReadFile(target)
		if dangling && !errors.Is(err, fs.ErrNotExist) || !dangling && string(data) != "data" {
			t.Errorf("%s: target = %q, %v, want it unchanged", name, data, err)
		}
	}
}
