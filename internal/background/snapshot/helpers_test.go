package snapshot

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
)

var fixtureTime = time.Date(2026, 9, 1, 12, 0, 0, 0, time.UTC)

// fixtureTask declares writes (none is a declaration too) and attaches data.
func fixtureTask(writes ...string) run.Task {
	return run.Task{
		Prompt:        "do the thing",
		Model:         "fake/model",
		ThinkingLevel: pi.ThinkingLow,
		Writes:        run.WriteDeclaration{Declared: true, Paths: writes},
		Data:          []run.DataFile{{Path: "readme.md", Content: []byte("hello world")}},
	}
}

func acceptance(tasks ...run.Task) Acceptance {
	if len(tasks) == 0 {
		tasks = []run.Task{fixtureTask("a.txt")}
	}
	return Acceptance{
		RunID:            runlog.RunID(fixtureTime),
		AcceptedAt:       fixtureTime,
		Workspace:        "/ws",
		Supervisor:       ProcessIdentity{PID: 1, CreateTime: 100},
		Tasks:            tasks,
		ExecutionTimeout: time.Minute,
	}
}

func newSnapshot(t *testing.T, tasks ...run.Task) Snapshot {
	t.Helper()
	snap, err := New(acceptance(tasks...))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return snap
}

// running starts worker 1.
func running(snap Snapshot) Snapshot {
	return snap.WorkerStarted(1, Launch{
		Process:   ProcessIdentity{PID: 42, CreateTime: 100},
		StartedAt: snap.AcceptedAt.Add(time.Second),
	})
}

// completed finishes every worker successfully.
func completed(t *testing.T, snap Snapshot) Snapshot {
	t.Helper()
	result := run.Result{Status: contracts.RunCompleted, Workers: make([]pi.WorkerResult, len(snap.Workers))}
	for i := range result.Workers {
		result.Workers[i] = pi.WorkerResult{Model: snap.Workers[i].Task.Model, Status: pi.StatusCompleted}
	}
	done, err := snap.Finished(Ending{Result: result, At: snap.AcceptedAt.Add(2 * time.Second)})
	if err != nil {
		t.Fatalf("Finished: %v", err)
	}
	return done
}

func newStore(t *testing.T, root string) *Store {
	t.Helper()
	store, err := NewStore(root)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return store
}

// createRun stores snap and releases the owner lock, leaving its file.
func createRun(t *testing.T, store *Store, snap Snapshot) {
	t.Helper()
	lock, err := store.Create(snap)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	lock.Close()
}

// plantSnapshot writes content as a run's snapshot.json without the store.
func plantSnapshot(t *testing.T, root, runID string, content []byte) string {
	t.Helper()
	path := snapshotPath(root, runID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("mkdir run dir: %v", err)
	}
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write snapshot: %v", err)
	}
	return path
}

func encoded(t *testing.T, snap Snapshot) []byte {
	t.Helper()
	data, err := encode(snap)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return data
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}
