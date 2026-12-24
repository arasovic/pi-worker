package history

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// deadPID is a pid no process can have.
const deadPID = 1 << 30

// newHistory returns a history over two empty temporary roots.
func newHistory(t *testing.T) *History {
	t.Helper()
	return New(t.TempDir(), t.TempDir())
}

// planAndPin plans a prune and pins it, as a caller does before it asks.
func planAndPin(t *testing.T, h *History, keep int) *Plan {
	t.Helper()
	plan, err := h.Plan(keep)
	if err != nil {
		t.Fatalf("Plan(%d): %v", keep, err)
	}
	t.Cleanup(plan.Close)
	if err := plan.Pin(); err != nil {
		t.Fatalf("Pin: %v", err)
	}
	return plan
}

// deleteAll runs Delete to its end and returns what it reported.
func deleteAll(plan *Plan) []Result {
	var results []Result
	plan.Delete(context.Background(), func(result Result) { results = append(results, result) })
	return results
}

// prune runs a whole prune with nothing happening between its steps.
func prune(t *testing.T, h *History, keep int) (Outcome, []Result) {
	t.Helper()
	plan := planAndPin(t, h, keep)
	results := deleteAll(plan)
	return plan.Outcome(), results
}

// failures joins the messages of the runs a prune could not delete.
func failures(results []Result) string {
	var messages []string
	for _, result := range results {
		if result.Fate == Failed {
			messages = append(messages, result.Err.Error())
		}
	}
	return strings.Join(messages, "; ")
}

// requireRefresh refreshes plan and requires the given answer.
func requireRefresh(t *testing.T, plan *Plan, wantSame bool) {
	t.Helper()
	same, err := plan.Refresh(context.Background())
	if err != nil || same != wantSame {
		t.Fatalf("Refresh = (%t, %v), want (%t, nil)", same, err, wantSame)
	}
}

// requireDeleted fails the test unless the prune deleted exactly ids, in that
// order, and reported no failure.
func requireDeleted(t *testing.T, outcome Outcome, results []Result, ids ...string) {
	t.Helper()
	if got := failures(results); got != "" || !slices.Equal(outcome.Deleted, ids) {
		t.Fatalf("deleted %v with failures %q, want %v and none", outcome.Deleted, got, ids)
	}
}

// writeRecord writes one flat record. outcome "" leaves it unfinished, "error"
// finishes it with an error, and any other value with a result of that outcome.
func writeRecord(t *testing.T, dir, runID string, pid int, outcome string) string {
	t.Helper()
	lines := []map[string]any{{
		"schemaVersion": 1,
		"event":         "start",
		"runId":         runID,
		"startedAt":     "2026-08-30T10:15:00Z",
		"workspace":     "/workspace",
		"pid":           pid,
	}}
	if outcome != "" {
		finish := map[string]any{
			"schemaVersion": 1,
			"event":         "finish",
			"runId":         runID,
			"finishedAt":    "2026-08-30T10:15:30Z",
		}
		if outcome == "error" {
			finish["error"] = "boom"
		} else {
			finish["result"] = map[string]any{"schemaVersion": 1, "outcome": outcome}
		}
		lines = append(lines, finish)
	}
	var record []byte
	for _, line := range lines {
		data, err := json.Marshal(line)
		if err != nil {
			t.Fatalf("marshal record line: %v", err)
		}
		record = append(append(record, data...), '\n')
	}
	path := filepath.Join(dir, runID+".jsonl")
	writeFile(t, path, string(record))
	return path
}

// writeRunDir writes one run directory whose supervisor is gone and whose
// owner lock is free, so that the run lists as interrupted.
func writeRunDir(t *testing.T, parent, runID string) string {
	t.Helper()
	acceptedAt, err := runlog.ParseRunID(runID)
	if err != nil {
		t.Fatalf("ParseRunID: %v", err)
	}
	snap, err := snapshot.New(snapshot.Acceptance{
		RunID:            runID,
		AcceptedAt:       acceptedAt,
		Workspace:        "/ws-dir",
		Supervisor:       snapshot.ProcessIdentity{PID: deadPID, CreateTime: 1000},
		Tasks:            []run.Task{{Prompt: "go", Model: "acme/m-1"}},
		ExecutionTimeout: time.Minute,
	})
	if err != nil {
		t.Fatalf("NewSnapshot: %v", err)
	}
	store, err := snapshot.NewStore(parent)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	lock, err := store.Create(snap)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	lock.Close()
	return filepath.Join(parent, runID)
}

// emptyRunDir makes a run directory that holds nothing, which lists as unknown.
func emptyRunDir(t *testing.T, parent, runID string) string {
	t.Helper()
	dir := filepath.Join(parent, runID)
	mkdir(t, dir)
	return dir
}

// writeTranscript writes one file into the worker directory of a run.
func writeTranscript(t *testing.T, runDir, worker, file string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(runDir, worker), 0o700); err != nil {
		t.Fatalf("create %s: %v", worker, err)
	}
	writeFile(t, filepath.Join(runDir, worker, file), "{}\n")
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func mkdir(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

// age moves the modification time of path back by age.
func age(t *testing.T, path string, by time.Duration) {
	t.Helper()
	then := time.Now().Add(-by)
	if err := os.Chtimes(path, then, then); err != nil {
		t.Fatalf("age %s: %v", path, err)
	}
}

// ageRunDir ages every entry of dir and then dir itself: an entry written after
// the directory's own time was set would move it forward again.
func ageRunDir(t *testing.T, dir string, by time.Duration) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	for _, entry := range entries {
		age(t, filepath.Join(dir, entry.Name()), by)
	}
	age(t, dir, by)
}

// requirePresent fails the test for every path that no longer exists.
func requirePresent(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); err != nil {
			t.Fatalf("%s is gone: %v", path, err)
		}
	}
}

// requireGone fails the test for every path that still exists.
func requireGone(t *testing.T, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("%s still exists: %v", path, err)
		}
	}
}

// vacantPath returns a path under a temporary directory that does not exist.
func vacantPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "vacant")
}

// listing is a fixed answer for listRecords.
func listing(runs ...runlog.Run) func(string) ([]runlog.Run, error) {
	return func(string) ([]runlog.Run, error) { return runs, nil }
}

func requireContent(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("%s = (%q, %v), want %q", path, data, err, want)
	}
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

// swapForLink renames dir aside, links target in its place and returns where
// dir went.
func swapForLink(t *testing.T, dir, target string) string {
	t.Helper()
	aside := vacantPath(t)
	if err := os.Rename(dir, aside); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, dir); err != nil {
		t.Fatal(err)
	}
	return aside
}
