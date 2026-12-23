package snapshot

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/runlog"
)

var errStep = errors.New("injected failure")

// faultFile writes through to a real file and fails the steps that are set.
type faultFile struct {
	writeFile
	short                       bool
	writeErr, syncErr, closeErr error
	chmodErr                    error
}

func (f *faultFile) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	if f.short {
		return f.writeFile.Write(p[:len(p)/2])
	}
	return f.writeFile.Write(p)
}

func (f *faultFile) Sync() error  { return errors.Join(f.syncErr, f.writeFile.Sync()) }
func (f *faultFile) Close() error { return errors.Join(f.writeFile.Close(), f.closeErr) }

func (f *faultFile) Chmod(mode fs.FileMode) error {
	return errors.Join(f.chmodErr, f.writeFile.Chmod(mode))
}

// faultyFiles makes every file the store creates fail as fault says.
func faultyFiles(s *Store, fault faultFile) {
	open, temp := s.openNew, s.createTemp
	wrap := func(f writeFile, err error) (writeFile, error) {
		if err != nil {
			return nil, err
		}
		failing := fault
		failing.writeFile = f
		return &failing, nil
	}
	s.openNew = func(path string) (writeFile, error) { return wrap(open(path)) }
	s.createTemp = func(dir, pattern string) (writeFile, error) { return wrap(temp(dir, pattern)) }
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
		want  error
	}{
		{"open", func(s *Store, _ string) {
			s.openNew = func(string) (writeFile, error) { return nil, errStep }
		}, errStep},
		{"write", func(s *Store, _ string) { faultyFiles(s, faultFile{writeErr: errStep}) }, errStep},
		{"short write", func(s *Store, _ string) { faultyFiles(s, faultFile{short: true}) }, io.ErrShortWrite},
		{"sync", func(s *Store, _ string) { faultyFiles(s, faultFile{syncErr: errStep}) }, errStep},
		{"close", func(s *Store, _ string) { faultyFiles(s, faultFile{closeErr: errStep}) }, errStep},
		{"run directory sync", func(s *Store, runDir string) { failSync(s, runDir) }, errStep},
		{"root sync", func(s *Store, runDir string) { failSync(s, filepath.Dir(runDir)) }, errStep},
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
			if lock != nil || !errors.Is(err, tc.want) {
				t.Fatalf("Create = %v, %v, want %v", lock, err, tc.want)
			}
			if got := dirNames(t, root); !reflect.DeepEqual(got, []string{"unrelated"}) {
				t.Fatalf("root holds %q, want only the unrelated directory", got)
			}
		})
	}
}

func TestCreateReportsAFailedCleanupWithItsCause(t *testing.T) {
	root := t.TempDir()
	store := newStore(t, root)
	snap := newSnapshot(t)
	faultyFiles(store, faultFile{syncErr: errStep})
	cleanup := errors.New("cannot remove")
	var removed []string
	store.remove = func(path string) error {
		removed = append(removed, filepath.Base(path))
		return cleanup
	}

	_, err := store.Create(snap)
	if !errors.Is(err, errStep) || !errors.Is(err, cleanup) {
		t.Fatalf("Create = %v, want both failures", err)
	}
	if want := []string{"snapshot.json", runlog.OwnerLockName, snap.RunID}; !reflect.DeepEqual(removed, want) {
		t.Fatalf("removals = %q, want %q", removed, want)
	}
}

func TestReplaceLeavesOneWholeSnapshotAfterAFailedStep(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fault    func(s *Store, runDir string)
		replaced bool // the failure came after the rename
	}{
		{"temporary file", func(s *Store, _ string) {
			s.createTemp = func(string, string) (writeFile, error) { return nil, errStep }
		}, false},
		{"chmod", func(s *Store, _ string) { faultyFiles(s, faultFile{chmodErr: errStep}) }, false},
		{"write", func(s *Store, _ string) { faultyFiles(s, faultFile{writeErr: errStep}) }, false},
		{"sync", func(s *Store, _ string) { faultyFiles(s, faultFile{syncErr: errStep}) }, false},
		{"close", func(s *Store, _ string) { faultyFiles(s, faultFile{closeErr: errStep}) }, false},
		{"rename", func(s *Store, _ string) {
			s.rename = func(string, string) error { return errStep }
		}, false},
		{"run directory sync", func(s *Store, runDir string) { failSync(s, runDir) }, true},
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
			if got, want := dirNames(t, runDir), []string{runlog.OwnerLockName, "snapshot.json"}; !reflect.DeepEqual(got, want) {
				t.Fatalf("run directory = %q, want %q", got, want)
			}
		})
	}
}

// The target is checked again just before the rename.
func TestReplaceRefusesALinkPutThereDuringTheWrite(t *testing.T) {
	root := t.TempDir()
	store := newStore(t, root)
	snap := newSnapshot(t)
	createRun(t, store, snap)
	path := snapshotPath(root, snap.RunID)
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	temp := store.createTemp
	store.createTemp = func(dir, pattern string) (writeFile, error) {
		if err := errors.Join(os.Remove(path), os.Symlink(outside, path)); err != nil {
			t.Fatal(err)
		}
		return temp(dir, pattern)
	}

	if err := store.Replace(running(snap)); err == nil || !strings.Contains(err.Error(), "symbolic link") {
		t.Fatalf("Replace = %v, want a symbolic link refusal", err)
	}
	if target, err := os.Readlink(path); err != nil || target != outside || readFile(t, outside) != "outside" {
		t.Fatalf("link = %q, %v, want it and its target untouched", target, err)
	}
	if got := dirNames(t, filepath.Dir(path)); len(got) != 2 {
		t.Fatalf("run directory = %q, want no temporary file", got)
	}
}
