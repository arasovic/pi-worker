package history

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// The newest keep runs stay, a running run is never deleted, and the rest go
// oldest first. A run kept as newest is not also reported as running.
func TestPruneKeepsTheNewestAndEveryRunningRun(t *testing.T) {
	h := newHistory(t)
	newestRunning := writeRecord(t, h.records, "20260830T103000Z-4", os.Getpid(), "")
	completed := writeRecord(t, h.records, "20260830T102000Z-3", deadPID, "completed")
	failed := writeRecord(t, h.records, "20260830T101700Z-2", deadPID, "error")
	olderRunning := writeRecord(t, h.records, "20260830T101500Z-1", os.Getpid(), "")

	outcome, results := prune(t, h, 1)
	requireDeleted(t, outcome, results, "20260830T101700Z-2", "20260830T102000Z-3")
	if outcome.KeptNewest != 1 || !slices.Equal(outcome.KeptRunning, []string{"20260830T101500Z-1"}) || len(outcome.KeptUnreadable) != 0 {
		t.Fatalf("outcome = %+v, want one kept as newest and the older run as running", outcome)
	}
	requireGone(t, completed, failed)
	requirePresent(t, newestRunning, olderRunning)
}

// Keeping none deletes completed, interrupted and unreadable runs alike, and
// still spares the running one.
func TestPruneKeepZeroDeletesEverythingExceptRunning(t *testing.T) {
	h := newHistory(t)
	running := writeRecord(t, h.records, "20260830T103000Z-3", os.Getpid(), "")
	completed := writeRecord(t, h.records, "20260830T102000Z-2", deadPID, "completed")
	interrupted := writeRecord(t, h.records, "20260830T101500Z-1", deadPID, "")
	unreadable := filepath.Join(h.records, "20260830T101000Z-4.jsonl")
	writeFile(t, unreadable, "not json at all\n")
	age(t, unreadable, 2*time.Hour)

	outcome, results := prune(t, h, 0)
	requireDeleted(t, outcome, results, "20260830T101000Z-4", "20260830T101500Z-1", "20260830T102000Z-2")
	if outcome.KeptNewest != 0 || !slices.Equal(outcome.KeptRunning, []string{"20260830T103000Z-3"}) {
		t.Fatalf("outcome = %+v, want only the running run kept", outcome)
	}
	requireGone(t, completed, interrupted, unreadable)
	requirePresent(t, running)
}

// An unreadable run changed within the grace window may be a run being created:
// it is kept, and not reported as running. An older one is junk.
func TestPruneUnreadableRunGrace(t *testing.T) {
	const runID = "20260831T120000Z-1"
	layouts := map[string]func(t *testing.T, h *History) string{
		"flat record": func(t *testing.T, h *History) string {
			path := filepath.Join(h.records, runID+".jsonl")
			writeFile(t, path, "")
			return path
		},
		"run directory": func(t *testing.T, h *History) string {
			dir := emptyRunDir(t, h.records, runID)
			writeFile(t, filepath.Join(dir, "snapshot.json"), "not json")
			return dir
		},
	}
	for name, write := range layouts {
		t.Run(name, func(t *testing.T) {
			h := newHistory(t)
			path := write(t, h)
			outcome, results := prune(t, h, 0)
			requireDeleted(t, outcome, results)
			if outcome.KeptNewest != 0 || len(outcome.KeptRunning) != 0 || !slices.Equal(outcome.KeptUnreadable, []string{runID}) {
				t.Fatalf("outcome = %+v, want the fresh run kept as unreadable", outcome)
			}
			requirePresent(t, path)

			if info, err := os.Stat(path); err != nil {
				t.Fatal(err)
			} else if info.IsDir() {
				ageRunDir(t, path, 2*time.Hour)
			} else {
				age(t, path, 2*time.Hour)
			}
			outcome, results = prune(t, h, 0)
			requireDeleted(t, outcome, results, runID)
			requireGone(t, path)
		})
	}
}

// The report watermark, a stage it left behind and a stray file are not records.
func TestPruneLeavesFilesThatAreNotRecords(t *testing.T) {
	h := newHistory(t)
	record := writeRecord(t, h.records, "20260830T101500Z-1", deadPID, "completed")
	others := map[string]string{
		"reported.json":         "{\"schemaVersion\":1,\"watermark\":\"20260830T101500Z-1\"}\n",
		".reported.json.tmp-77": "stale stage",
		"notes.txt":             "not a record\n",
	}
	for name, content := range others {
		writeFile(t, filepath.Join(h.records, name), content)
	}

	outcome, results := prune(t, h, 0)
	requireDeleted(t, outcome, results, "20260830T101500Z-1")
	requireGone(t, record)
	for name, content := range others {
		requireContent(t, filepath.Join(h.records, name), content)
	}
}

// The delete checks every listed path again. What is not a record of this
// directory is refused, and the other runs are still deleted. The readers never
// list such a path, so the listing is faked.
func TestDeleteRefusesAPathThatIsNotARecordOfThisDirectory(t *testing.T) {
	file := func(t *testing.T, path string) string {
		writeFile(t, path, "not a record\n")
		return path
	}
	for _, test := range []struct {
		name  string
		place func(t *testing.T, h *History) string
		want  string
	}{
		{"outside the records directory", func(t *testing.T, _ *History) string {
			return file(t, filepath.Join(t.TempDir(), "20260830T101500Z-0.jsonl"))
		}, "refusing to delete"},
		{"not a .jsonl file", func(t *testing.T, h *History) string {
			return file(t, filepath.Join(h.records, "notes.txt"))
		}, "refusing to delete"},
		{"a directory named like a record", func(t *testing.T, h *History) string {
			path := filepath.Join(h.records, "20260830T101500Z-0.jsonl")
			mkdir(t, path)
			return path
		}, "not a regular file or symlink"},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newHistory(t)
			record := writeRecord(t, h.records, "20260830T103000Z-1", deadPID, "completed")
			other := test.place(t, h)
			h.listRecords = listing(
				runlog.Run{RunID: "20260830T101500Z-0", Outcome: "completed", Path: other},
				runlog.Run{RunID: "20260830T103000Z-1", Outcome: "completed", Path: record},
			)

			outcome, results := prune(t, h, 0)
			if got := failures(results); !strings.Contains(got, test.want) || !strings.Contains(got, other) {
				t.Fatalf("failures = %q, want %q for %s", got, test.want, other)
			}
			if !slices.Equal(outcome.Deleted, []string{"20260830T103000Z-1"}) {
				t.Fatalf("deleted = %v, want only the record", outcome.Deleted)
			}
			requireGone(t, record)
			requirePresent(t, other)
		})
	}
}

// A record whose timestamp cannot be read counts as fresh.
func TestPruneKeepsAnUnstatableUnreadableRecord(t *testing.T) {
	h := newHistory(t)
	record := writeRecord(t, h.records, "20260830T103000Z-1", deadPID, "completed")
	h.listRecords = listing(
		runlog.Run{RunID: "20260830T101500Z-0", Outcome: "unknown", Path: filepath.Join(h.records, "20260830T101500Z-0.jsonl")},
		runlog.Run{RunID: "20260830T103000Z-1", Outcome: "completed", Path: record},
	)

	outcome, results := prune(t, h, 0)
	requireDeleted(t, outcome, results, "20260830T103000Z-1")
	if !slices.Equal(outcome.KeptUnreadable, []string{"20260830T101500Z-0"}) {
		t.Fatalf("kept unreadable = %v, want the unstatable record", outcome.KeptUnreadable)
	}
	requireGone(t, record)
}
