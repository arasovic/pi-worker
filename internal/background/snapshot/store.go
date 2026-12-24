package snapshot

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/arasovic/pi-worker/internal/config"
	"github.com/arasovic/pi-worker/internal/durable"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// Store keeps snapshots at <root>/<runId>/snapshot.json.
type Store struct {
	root string

	// Tests replace these to fail one step or to act between two.
	replaceFile func(path string, data []byte) error
	syncDir     func(path string) error
	beforeOpen  func() // runs between Load's check of a path and its open
}

// NewStore returns the store rooted at root. It does not touch the filesystem.
func NewStore(root string) (*Store, error) {
	if root == "" {
		return nil, fmt.Errorf("background: root must not be empty")
	}
	return &Store{
		root:        root,
		replaceFile: durable.ReplaceFile,
		syncDir:     durable.SyncDir,
		beforeOpen:  func() {},
	}, nil
}

// LegacyRoot returns the directory older versions kept snapshots in. Runs
// found there are read, and nothing new is written there.
func LegacyRoot() (string, error) {
	userDir, err := config.UserDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(userDir, "background"), nil
}

func snapshotPath(root, runID string) string {
	return filepath.Join(root, runID, runlog.SnapshotFileName)
}

// maxBytes caps the snapshot file, on write and on read. A real snapshot is
// tens of kilobytes. internal/runlog and internal/admission use the same cap.
const maxBytes int64 = 32 << 20

// TooLargeError reports a snapshot whose encoded form exceeds the store's cap.
type TooLargeError struct {
	Size int64 // encoded bytes, the trailing newline included
}

func (e *TooLargeError) Error() string {
	return fmt.Sprintf("snapshot is too large to store (%d bytes exceeds %d bytes)", e.Size, maxBytes)
}

// encode returns s as compact JSON followed by one newline.
func encode(s Snapshot) ([]byte, error) {
	data, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	data = append(data, '\n')
	if int64(len(data)) > maxBytes {
		return nil, &TooLargeError{Size: int64(len(data))}
	}
	return data, nil
}

// inspectRunDir requires dir to be a real directory. verb names the operation
// a symbolic link is refused for.
func inspectRunDir(dir, verb string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("inspect run dir %s: %w", dir, err)
	}
	return requireDir(dir, info, verb)
}

// inspectSnapshotFile requires path to be a regular file.
func inspectSnapshotFile(path, verb string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("inspect snapshot %s: %w", path, err)
	}
	return requireRegular(path, info, verb)
}

func requireDir(path string, info fs.FileInfo, verb string) error {
	if info.Mode()&fs.ModeSymlink != 0 {
		return symlinkError(path, verb)
	}
	if !info.IsDir() {
		return fmt.Errorf("%s exists but is not a directory", path)
	}
	return nil
}

func requireRegular(path string, info fs.FileInfo, verb string) error {
	if info.Mode()&fs.ModeSymlink != 0 {
		return symlinkError(path, verb)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s exists but is not a regular file", path)
	}
	return nil
}

func symlinkError(path, verb string) error {
	return fmt.Errorf("refusing to %s through a symbolic link at %s", verb, path)
}
