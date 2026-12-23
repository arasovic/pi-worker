//go:build darwin || linux

package snapshot

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Whatever replaces the file between the check of the path and the open is
// checked again on the opened file.
func TestLoadChecksWhatItOpened(t *testing.T) {
	newer := newSnapshot(t)
	newer.UpdatedAt = fixtureTime.Add(time.Second)
	oversized := func(path string) error { return os.Truncate(path, maxBytes+1) }
	rename := func(make func(path string) error) func(swap, path string) error {
		return func(swap, path string) error {
			if err := make(swap); err != nil {
				return err
			}
			return os.Rename(swap, path)
		}
	}
	file := func(data []byte) func(string) error {
		return func(path string) error { return os.WriteFile(path, data, 0o600) }
	}
	refusal := func(text string) func(error) bool {
		return func(err error) bool { return err != nil && strings.Contains(err.Error(), text) }
	}
	for _, tc := range []struct {
		name  string
		swap  func(swap, path string) error
		check func(error) bool
	}{
		// An atomic replace is normal and is read.
		{"newer snapshot", rename(file(encoded(t, newer))), func(err error) bool { return err == nil }},
		{"oversized file", rename(func(swap string) error {
			return errors.Join(file(nil)(swap), oversized(swap))
		}), refusal("too large (" + strconv.FormatInt(maxBytes+1, 10))},
		{"writerless pipe", rename(func(swap string) error { return syscall.Mkfifo(swap, 0o600) }), refusal("not a regular file")},
		{"symbolic link", rename(func(swap string) error { return os.Symlink("elsewhere", swap) }),
			func(err error) bool { return errors.Is(err, syscall.ELOOP) }},
		{"nothing", func(_, path string) error { return os.Remove(path) },
			func(err error) bool { return errors.Is(err, fs.ErrNotExist) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			path := plantSnapshot(t, root, newer.RunID, encoded(t, newSnapshot(t)))
			store := newStore(t, root)
			store.beforeOpen = func() {
				if err := tc.swap(filepath.Join(root, "swap"), path); err != nil {
					t.Error(err)
				}
			}
			type loaded struct {
				snap Snapshot
				err  error
			}
			done := make(chan loaded, 1)
			go func() {
				snap, err := store.Load(newer.RunID)
				done <- loaded{snap, err}
			}()
			select {
			case got := <-done:
				if !tc.check(got.err) {
					t.Fatalf("Load = %v", got.err)
				}
				if got.err == nil && !got.snap.UpdatedAt.Equal(newer.UpdatedAt) {
					t.Fatalf("Load read the snapshot of %v, want the newer one", got.snap.UpdatedAt)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Load blocked")
			}
		})
	}
}

func TestLoadRefusesAnOversizedFile(t *testing.T) {
	root := t.TempDir()
	snap := newSnapshot(t)
	path := plantSnapshot(t, root, snap.RunID, encoded(t, snap))
	if err := os.Truncate(path, maxBytes+1); err != nil {
		t.Fatal(err)
	}
	store := newStore(t, root)
	store.beforeOpen = func() { t.Error("an oversized file was about to be opened") }
	if _, err := store.Load(snap.RunID); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Fatalf("Load = %v, want too large", err)
	}
}
