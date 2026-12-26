package snapshot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"

	"github.com/arasovic/pi-worker/internal/runlog"
)

var errStep = errors.New("injected failure")

func failWrite(s *Store, _ string) {
	s.replaceFile = func(string, []byte) error { return errStep }
}

// failSync fails the first directory sync of path.
func failSync(s *Store, path string) {
	sync, failed := s.syncDir, false
	s.syncDir = func(dir string) error {
		if dir == path && !failed {
			failed = true
			return errStep
		}
		return sync(dir)
	}
}

func TestCreateRemovesWhatItAddedAfterAFailedStep(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fault func(s *Store, runDir string)
	}{
		{"write", failWrite},
		{"run directory sync", failSync},
		{"root sync", func(s *Store, runDir string) { failSync(s, filepath.Dir(runDir)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "unrelated"), 0o700); err != nil {
				t.Fatal(err)
			}
			store := newStore(t, root)
			snap := newSnapshot(t)
			tc.fault(store, filepath.Join(root, snap.RunID))

			lock, err := store.Create(snap)
			if lock != nil || !errors.Is(err, errStep) {
				t.Fatalf("Create = %v, %v, want %v", lock, err, errStep)
			}
			if got := dirNames(t, root); !reflect.DeepEqual(got, []string{"unrelated"}) {
				t.Fatalf("root holds %q, want only the unrelated directory", got)
			}
		})
	}
}

// A file Create did not add stays, and so does its directory.
func TestCreateReportsAFailedCleanupWithItsCause(t *testing.T) {
	root := t.TempDir()
	store := newStore(t, root)
	snap := newSnapshot(t)
	store.replaceFile = func(path string, _ []byte) error {
		return errors.Join(errStep, os.WriteFile(filepath.Join(filepath.Dir(path), "foreign"), nil, 0o600))
	}

	_, err := store.Create(snap)
	var cleanup *os.PathError
	if !errors.Is(err, errStep) || !errors.As(err, &cleanup) {
		t.Fatalf("Create = %v, want both failures", err)
	}
	if got := dirNames(t, filepath.Join(root, snap.RunID)); !reflect.DeepEqual(got, []string{"foreign"}) {
		t.Fatalf("run directory = %q, want only the foreign file", got)
	}
}

func TestReplaceLeavesOneWholeSnapshotAfterAFailedStep(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fault    func(s *Store, runDir string)
		replaced bool // the failure came after the write
	}{
		{"write", failWrite, false},
		{"run directory sync", failSync, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			store := newStore(t, root)
			old := newSnapshot(t)
			createRun(t, store, old)
			runDir := filepath.Join(root, old.RunID)
			next := running(old)
			tc.fault(store, runDir)

			if err := store.Replace(next); !errors.Is(err, errStep) {
				t.Fatalf("Replace = %v, want %v", err, errStep)
			}
			want := old
			if tc.replaced {
				want = next
			}
			if got, err := store.Load(old.RunID); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("Load = %+v, %v\nwant %+v", got, err, want)
			}
			if got, want := dirNames(t, runDir), []string{".snapshot.json.tmp-reserve", runlog.OwnerLockName, "snapshot.json"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("run directory = %q, want %q", got, want)
			}
		})
	}
}

// Only a snapshot that found no room is worth another try without its answers.
func TestReplaceReportsAFullDiskAsTooLarge(t *testing.T) {
	store := newStore(t, t.TempDir())
	snap := newSnapshot(t)
	createRun(t, store, snap)
	for cause, want := range map[error]bool{syscall.ENOSPC: true, syscall.EDQUOT: true, syscall.EIO: false} {
		store.replaceFile = func(path string, _ []byte) error {
			return fmt.Errorf("write: %w", &os.PathError{Op: "write", Path: path, Err: cause})
		}
		err := store.Replace(running(snap))
		var tooLarge *TooLargeError
		if err == nil || errors.As(err, &tooLarge) != want {
			t.Errorf("Replace after %q = %v, want a TooLargeError: %t", cause, err, want)
		}
	}
}
