// Package background is what a command sees of background runs. A Manager
// starts a run in a detached supervisor process, reads what the run has stored
// and asks it to stop. DispatchRole runs the role processes, which are the same
// binary started again.
package background

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/background/supervisor"
	"github.com/arasovic/pi-worker/internal/runlog"
	"github.com/arasovic/pi-worker/internal/worktree"
)

// SupportsBackgroundRuns reports whether a background run can exist on this
// platform. A caller that only reads runs asks first, so that it refuses where
// none could have been started.
func SupportsBackgroundRuns() bool { return roleproc.Supported }

// Manager starts, reads and cancels background runs. It keeps no handle on a
// run it started, so it answers the same about any run under its roots.
type Manager struct {
	root            string
	legacyRoot      string
	admissionRoot   string
	maxModelWorkers int

	// Replaced by tests.
	handoff        func(ctx context.Context, executable string, env []string, req supervisor.Request) (*snapshot.Snapshot, error)
	removeWorktree func(ctx context.Context, cwd string, expected worktree.Prepared) error
	ownerAlive     func(runDir string, pid int, createTime int64) bool
	identify       func(pid int) (snapshot.ProcessIdentity, error)
	signal         func(pid int) error
}

// NewManager returns a Manager that keeps run state under root and admits at
// most maxModelWorkers live model workers through the gate at admissionRoot.
// legacyRoot holds runs an older version started, which are only read. It may be
// empty. Nothing is created on disk here.
func NewManager(root, legacyRoot, admissionRoot string, maxModelWorkers int) (*Manager, error) {
	if root == "" || admissionRoot == "" {
		return nil, errors.New("the directories for runs and admission must not be empty")
	}
	if maxModelWorkers <= 0 {
		return nil, fmt.Errorf("maxModelWorkers must be positive, got %d", maxModelWorkers)
	}
	return &Manager{
		root:            root,
		legacyRoot:      legacyRoot,
		admissionRoot:   admissionRoot,
		maxModelWorkers: maxModelWorkers,
		handoff:         supervisor.Start,
		removeWorktree:  worktree.RemoveUntouched,
		ownerAlive:      runlog.OwnerAlive,
		identify:        snapshot.IdentifyProcess,
		signal:          terminateProcess,
	}, nil
}

// rootOf returns the root that holds runID: the legacy root when the run
// directory exists only there, and otherwise the root new runs are written to.
// A run never moves between them.
func (m *Manager) rootOf(runID string) string {
	if m.legacyRoot == "" {
		return m.root
	}
	if _, err := os.Lstat(filepath.Join(m.root, runID)); !errors.Is(err, fs.ErrNotExist) {
		return m.root
	}
	if _, err := os.Lstat(filepath.Join(m.legacyRoot, runID)); err != nil {
		return m.root
	}
	return m.legacyRoot
}

// DebugLogPath names the debug log of a run started with debug on. The file
// appears once a worker of that run has started.
func (m *Manager) DebugLogPath(runID string) string {
	return filepath.Join(m.rootOf(runID), runID, runlog.DebugLogFileName)
}
