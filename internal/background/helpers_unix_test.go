//go:build darwin || linux

package background

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
)

var fixtureTime = time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)

// newManager allows one model worker, the smallest limit NewManager accepts.
func newManager(t *testing.T, root, legacyRoot string) *Manager {
	t.Helper()
	m, err := NewManager(root, legacyRoot, t.TempDir(), 1)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func openStore(t *testing.T, root string) *snapshot.Store {
	t.Helper()
	store, err := snapshot.NewStore(root)
	if err != nil {
		t.Fatal(err)
	}
	return store
}

// storeSnapshot stores an unfinished run of owner under root. It leaves no owner
// lock, as a version before the lock did, so the recorded process alone decides
// whether the run is alive.
func storeSnapshot(t *testing.T, root string, owner snapshot.ProcessIdentity) snapshot.Snapshot {
	t.Helper()
	snap, err := snapshot.New(snapshot.Acceptance{
		RunID:            runlog.RunID(fixtureTime),
		AcceptedAt:       fixtureTime,
		Workspace:        "/test-workspace",
		Supervisor:       owner,
		Tasks:            []run.Task{{Prompt: "task", Model: "acme/m-1"}},
		ExecutionTimeout: time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	lock, err := openStore(t, root).Create(snap)
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	if err := os.Remove(filepath.Join(root, snap.RunID, runlog.OwnerLockName)); err != nil {
		t.Fatal(err)
	}
	return snap
}

// finished is snap as its supervisor stores it once every worker completed.
func finished(t *testing.T, snap snapshot.Snapshot) snapshot.Snapshot {
	t.Helper()
	result := run.Result{Status: contracts.RunCompleted, Workers: []pi.WorkerResult{{Model: "acme/m-1", Status: pi.StatusCompleted}}}
	done, err := snap.Finished(snapshot.Ending{Result: result, At: snap.AcceptedAt.Add(time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	return done
}

func liveIdentity(t *testing.T) snapshot.ProcessIdentity {
	t.Helper()
	identity, err := snapshot.IdentifyProcess(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	return identity
}

// deadIdentity is the identity of a process that has been killed and reaped.
func deadIdentity(t *testing.T) snapshot.ProcessIdentity {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	identity, err := snapshot.IdentifyProcess(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	return identity
}

func holdOwnerLock(t *testing.T, runDir string) {
	t.Helper()
	f, err := runlog.AcquireOwnerLock(runDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
}

// leaveOwnerLockFree creates the lock file of an owner that is gone.
func leaveOwnerLockFree(t *testing.T, runDir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(runDir, runlog.OwnerLockName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}
