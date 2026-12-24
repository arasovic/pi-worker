package durable

import (
	"errors"
	"io/fs"
	"path/filepath"
	"testing"
)

type fakeDir struct {
	syncErr  error
	closeErr error
}

func (f *fakeDir) Sync() error  { return f.syncErr }
func (f *fakeDir) Close() error { return f.closeErr }

func openFake(openErr, syncErr, closeErr error) func(string) (dirHandle, error) {
	return func(string) (dirHandle, error) {
		if openErr != nil {
			return nil, openErr
		}
		return &fakeDir{syncErr: syncErr, closeErr: closeErr}, nil
	}
}

func TestSyncDirReturnsIOErrors(t *testing.T) {
	openErr, syncErr, closeErr := errors.New("open failed"), errors.New("sync failed"), errors.New("close failed")
	for name, test := range map[string]struct {
		open func(string) (dirHandle, error)
		want error
	}{
		"open":  {openFake(openErr, nil, nil), openErr},
		"sync":  {openFake(nil, syncErr, nil), syncErr},
		"close": {openFake(nil, nil, closeErr), closeErr},
	} {
		t.Run(name, func(t *testing.T) {
			if err := syncDir(test.open, "dir"); !errors.Is(err, test.want) {
				t.Fatalf("syncDir() = %v, want wrapped %v", err, test.want)
			}
		})
	}
}

func TestSyncDirOpensTheNamedDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := SyncDir(dir); err != nil {
		t.Fatalf("SyncDir(%s): %v", dir, err)
	}
	if err := SyncDir(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("SyncDir(missing) = %v, want fs.ErrNotExist", err)
	}
}
