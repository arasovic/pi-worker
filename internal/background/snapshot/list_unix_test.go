//go:build darwin || linux

package snapshot

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/arasovic/pi-worker/internal/run"
	"github.com/arasovic/pi-worker/internal/runlog"
)

// deadProcess returns the identity a process had before it was killed.
func deadProcess(t *testing.T) ProcessIdentity {
	t.Helper()
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start sleep: %v", err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	identity, err := IdentifyProcess(cmd.Process.Pid)
	if err != nil {
		t.Fatalf("IdentifyProcess: %v", err)
	}
	return identity
}

// leaveOwnerLock puts the owner lock of a run in one of the states a reader can
// find. held is the lock file that Create returned.
func leaveOwnerLock(t *testing.T, held *os.File, state string) {
	t.Helper()
	switch state {
	case "held":
		t.Cleanup(func() { held.Close() })
	case "free":
		held.Close()
	case "none": // as written before runs had an owner lock
		held.Close()
		if err := os.Remove(held.Name()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestListRuns(t *testing.T) {
	live, err := IdentifyProcess(os.Getpid())
	if err != nil {
		t.Fatalf("IdentifyProcess: %v", err)
	}
	dead := deadProcess(t)
	root := t.TempDir()
	store := newStore(t, root)

	if got, err := ListRuns(filepath.Join(root, "missing")); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("ListRuns of a missing root = %#v, %v, want an empty list", got, err)
	}

	// Entries are listed newest first whatever order they were made in.
	var want []runlog.Run
	add := func(hour string, supervisor ProcessIdentity, lock, outcome string, models ...string) {
		runID := "20260901T" + hour + "0000Z-1"
		a := acceptance()
		a.RunID, a.Supervisor, a.Tasks = runID, supervisor, nil
		if a.AcceptedAt, err = runlog.ParseRunID(runID); err != nil {
			t.Fatal(err)
		}
		for _, model := range models {
			a.Tasks = append(a.Tasks, run.Task{Prompt: "task", Model: model})
		}
		snap, err := New(a)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if outcome == "completed" {
			snap = completed(t, snap)
		}
		held, err := store.Create(snap)
		if err != nil {
			t.Fatalf("Create: %v", err)
		}
		leaveOwnerLock(t, held, lock)
		distinct := []string{models[0]}
		if len(models) > 1 {
			distinct = append(distinct, models[1])
		}
		want = append(want, runlog.Run{RunID: runID, StartedAt: "2026-09-01T" + hour + ":00:00Z",
			Workspace: "/ws", Tasks: len(models), Models: distinct, Outcome: outcome, Path: filepath.Join(root, runID)})
	}
	add("17", dead, "free", "completed", "acme/a", "acme/b", "acme/a")
	add("16", dead, "held", "running", "acme/a")
	add("15", live, "free", "interrupted", "acme/a")
	add("14", dead, "none", "interrupted", "acme/a")
	add("13", live, "none", "running", "acme/a")

	unreadable := "20260901T120000Z-1"
	plantSnapshot(t, root, unreadable, []byte("not a snapshot"))
	want = append(want, runlog.Run{RunID: unreadable, Models: []string{}, Outcome: "unknown", Path: filepath.Join(root, unreadable)})

	// Only directories named by a run id are runs.
	if err := os.Mkdir(filepath.Join(root, "not-a-run-id"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"reported.json", "20260901T110000Z-1.jsonl", "20260901T100000Z-1"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if got, err := ListRuns(root); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("ListRuns = %+v, %v\nwant %+v", got, err, want)
	}
}
