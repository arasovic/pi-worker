package snapshot

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/config"
	"github.com/arasovic/pi-worker/internal/runlog"
)

func TestStoreRunLifecycle(t *testing.T) {
	root := t.TempDir()
	store := newStore(t, root)
	// The second task declares no paths: that must survive the round trip.
	snap := newSnapshot(t, fixtureTask("a.txt"), fixtureTask())
	createRun(t, store, snap)

	path := filepath.Join(root, snap.RunID, "snapshot.json")
	compact, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if got, want := readFile(t, path), string(compact)+"\n"; got != want {
		t.Fatalf("snapshot.json = %q, want %q", got, want)
	}
	for _, step := range []Snapshot{snap, running(snap), completed(t, snap)} {
		if step.State != RunAccepted {
			if err := store.Replace(step); err != nil {
				t.Fatalf("Replace %s: %v", step.State, err)
			}
		}
		if got, err := store.Load(snap.RunID); err != nil || !reflect.DeepEqual(got, step) {
			t.Fatalf("Load = %+v, %v\nwant %+v", got, err, step)
		}
		for name, want := range map[string]fs.FileMode{filepath.Dir(path): 0o700, path: 0o600} {
			if info, err := os.Stat(name); err != nil || info.Mode().Perm() != want {
				t.Fatalf("mode of %s = %v, %v, want %o", name, info.Mode().Perm(), err, want)
			}
		}
	}

	before := readFile(t, path)
	if _, err := store.Create(snap); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second Create = %v, want already exists", err)
	}
	if readFile(t, path) != before {
		t.Fatal("a refused Create changed the snapshot")
	}

	if err := store.Remove(snap.RunID); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := store.Load(snap.RunID); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Load after Remove = %v, want fs.ErrNotExist", err)
	}
	if got := dirNames(t, root); len(got) != 0 {
		t.Fatalf("root after Remove holds %q", got)
	}
}

// Nothing but what the store writes is ever deleted.
func TestRemoveRefusesADirectoryHoldingMore(t *testing.T) {
	for _, tc := range []struct {
		name string
		add  func(runDir string) error
	}{
		{"a run record beside the lock", func(runDir string) error {
			return os.WriteFile(filepath.Join(runDir, "record.jsonl"), nil, 0o600)
		}},
		{"an owner lock that is not a file", func(runDir string) error {
			lock := filepath.Join(runDir, runlog.OwnerLockName)
			return errors.Join(os.Remove(lock), os.Mkdir(lock, 0o700))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			store := newStore(t, root)
			snap := newSnapshot(t)
			createRun(t, store, snap)
			runDir := filepath.Join(root, snap.RunID)
			if err := tc.add(runDir); err != nil {
				t.Fatal(err)
			}
			before := dirNames(t, runDir)

			if err := store.Remove(snap.RunID); err == nil || !strings.Contains(err.Error(), "which the snapshot store did not write") {
				t.Fatalf("Remove = %v, want a refusal", err)
			}
			if got := dirNames(t, runDir); !reflect.DeepEqual(got, before) {
				t.Fatalf("run directory = %q, want %q untouched", got, before)
			}
		})
	}
}

func TestStoreUnknownAndMalformedRuns(t *testing.T) {
	root := t.TempDir()
	store := newStore(t, root)
	snap := newSnapshot(t)

	for _, id := range []string{"", "not-a-run-id", "../etc/passwd"} {
		if _, err := store.Load(id); err == nil {
			t.Errorf("Load(%q) = nil error", id)
		}
		if err := store.Remove(id); err == nil || errors.Is(err, fs.ErrNotExist) {
			t.Errorf("Remove(%q) = %v, want a refused id", id, err)
		}
	}

	_, loadErr := store.Load(snap.RunID)
	for op, err := range map[string]error{"Load": loadErr, "Replace": store.Replace(snap), "Remove": store.Remove(snap.RunID)} {
		if !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s of an unknown run = %v, want fs.ErrNotExist", op, err)
		}
	}

	// A run directory without a snapshot is a broken run, not an unknown one.
	if err := os.Mkdir(filepath.Join(root, snap.RunID), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(snap.RunID); errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "holds no snapshot") {
		t.Errorf("Load without a snapshot = %v, want holds no snapshot", err)
	}
}

// A supervisor killed during Create leaves its lock file and a temporary file.
func TestRemoveClearsAHalfCreatedRun(t *testing.T) {
	root := t.TempDir()
	snap := newSnapshot(t)
	runDir := filepath.Join(root, snap.RunID)
	for _, name := range []string{runlog.OwnerLockName, ".snapshot.json.tmp-123456"} {
		if err := errors.Join(os.MkdirAll(runDir, 0o700), os.WriteFile(filepath.Join(runDir, name), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := newStore(t, root).Remove(snap.RunID); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if got := dirNames(t, root); len(got) != 0 {
		t.Fatalf("root after Remove holds %q", got)
	}
}

func TestStoreRoots(t *testing.T) {
	if _, err := NewStore(""); err == nil {
		t.Error("NewStore accepted an empty root")
	}
	userDir, err := config.UserDir()
	if err != nil {
		t.Fatalf("UserDir: %v", err)
	}
	if got, err := LegacyRoot(); err != nil || got != filepath.Join(userDir, "background") {
		t.Errorf("LegacyRoot = %q, %v, want <user dir>/background", got, err)
	}
}

func TestStoreNeverWritesARefusedSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edit  func(*Snapshot)
		check func(error) bool
	}{
		{"invalid", func(s *Snapshot) { s.State = "corrupt" }, func(err error) bool {
			return err != nil && strings.Contains(err.Error(), "validate")
		}},
		{"too large", func(s *Snapshot) { s.Workspace = strings.Repeat("x", int(maxBytes)) }, func(err error) bool {
			var size *TooLargeError
			return errors.As(err, &size)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			store := newStore(t, root)
			snap := newSnapshot(t)
			bad := snap
			tc.edit(&bad)

			if lock, err := store.Create(bad); lock != nil || !tc.check(err) {
				t.Fatalf("Create = %v, %.200v", lock, err)
			}
			if got := dirNames(t, root); len(got) != 0 {
				t.Fatalf("root after a refused Create holds %q", got)
			}

			createRun(t, store, snap)
			path := snapshotPath(root, snap.RunID)
			before := readFile(t, path)
			if err := store.Replace(bad); !tc.check(err) {
				t.Fatalf("Replace = %.200v", err)
			}
			if readFile(t, path) != before {
				t.Fatal("a refused Replace changed the snapshot")
			}
		})
	}
}

// The owner lock is held before snapshot.json exists, so no reader sees a
// snapshot beside a free lock. The returned file is that lock.
func TestCreateHoldsTheOwnerLock(t *testing.T) {
	root := t.TempDir()
	store := newStore(t, root)
	snap := newSnapshot(t)
	runDir := filepath.Join(root, snap.RunID)
	write := store.replaceFile
	var atWrite runlog.LockState
	store.replaceFile = func(path string, data []byte) error {
		atWrite = runlog.ProbeOwnerLock(runDir)
		return write(path, data)
	}

	lock, err := store.Create(snap)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got := runlog.ProbeOwnerLock(runDir); atWrite != runlog.LockHeld || got != runlog.LockHeld {
		t.Fatalf("owner lock at the write = %v, after Create = %v, want held", atWrite, got)
	}
	lock.Close()
	if got := runlog.ProbeOwnerLock(runDir); got != runlog.LockFree {
		t.Fatalf("owner lock after closing the returned file = %v, want free", got)
	}
}

// Workers can fill the disk, and the result still has to be stored.
func TestTheResultGetsTheSpaceThatCreateReserved(t *testing.T) {
	root := t.TempDir()
	store := newStore(t, root)
	snap := newSnapshot(t)
	var reserved []int64 // at every write
	write := store.replaceFile
	store.replaceFile = func(path string, data []byte) error {
		info, err := os.Stat(filepath.Join(filepath.Dir(path), ".snapshot.json.tmp-reserve"))
		if errors.Is(err, fs.ErrNotExist) {
			reserved = append(reserved, 0)
		} else {
			reserved = append(reserved, info.Size())
		}
		return write(path, data)
	}

	createRun(t, store, snap)
	for _, next := range []Snapshot{running(snap), completed(t, snap)} {
		if err := store.Replace(next); err != nil {
			t.Fatal(err)
		}
	}
	if want := []int64{resultReserve, resultReserve, 0}; !slices.Equal(reserved, want) {
		t.Errorf("reserved bytes at accepted, running and completed = %v, want %v", reserved, want)
	}
}

func TestConcurrentCreateHasOneWinner(t *testing.T) {
	root := t.TempDir()
	snap := newSnapshot(t)
	errs := make(chan error, 2)
	for range cap(errs) {
		store := newStore(t, root)
		go func() {
			lock, err := store.Create(snap)
			if err == nil {
				defer lock.Close()
			}
			errs <- err
		}()
	}
	if first, second := <-errs, <-errs; (first == nil) == (second == nil) {
		t.Fatalf("Create errors = %v and %v, want exactly one winner", first, second)
	}
	if got, err := newStore(t, root).Load(snap.RunID); err != nil || !reflect.DeepEqual(got, snap) {
		t.Fatalf("Load after the collision = %+v, %v", got, err)
	}
}

func TestLoadDuringReplaceSeesWholeSnapshots(t *testing.T) {
	store := newStore(t, t.TempDir())
	snap := newSnapshot(t)
	createRun(t, store, snap)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	written := make(chan struct{})
	reads := make(chan error, 2)
	for range cap(reads) {
		go func() {
			for {
				if _, err := store.Load(snap.RunID); err != nil {
					reads <- err
					return
				}
				select {
				case <-written:
					reads <- nil
					return
				case <-ctx.Done():
					reads <- ctx.Err()
					return
				default:
				}
			}
		}()
	}
	next := running(snap)
	for i := range 30 {
		next.UpdatedAt = fixtureTime.Add(time.Duration(i+1) * time.Second)
		if err := store.Replace(next); err != nil {
			t.Fatalf("Replace %d: %v", i, err)
		}
	}
	close(written)
	for range cap(reads) {
		if err := <-reads; err != nil {
			t.Fatalf("Load during Replace: %v", err)
		}
	}
}
