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

// The newest keep runs stay whatever their outcome, and every later run is
// deleted, oldest first.
func TestPruneKeepsNewestAndDeletesTheRest(t *testing.T) {
	h := newHistory(t)
	oldest := writeRecord(t, h.records, "20260830T101500Z-1", deadPID, "completed")
	middle := writeRecord(t, h.records, "20260830T102000Z-2", deadPID, "error")
	newest := writeRecord(t, h.records, "20260830T103000Z-3", deadPID, "completed")

	outcome, results := prune(t, h, 1)
	requireDeleted(t, outcome, results, "20260830T101500Z-1", "20260830T102000Z-2")
	if outcome.KeptNewest != 1 || len(outcome.KeptRunning) != 0 || len(outcome.KeptUnreadable) != 0 {
		t.Fatalf("outcome = %+v, want one run kept as newest only", outcome)
	}
	requireGone(t, oldest, middle)
	requirePresent(t, newest)
}

// A running run is never deleted, however old. One kept by the keep rule is
// not also reported as running.
func TestPruneSparesARunningRunPastTheCutoff(t *testing.T) {
	h := newHistory(t)
	newestRunning := writeRecord(t, h.records, "20260830T103000Z-3", os.Getpid(), "")
	completed := writeRecord(t, h.records, "20260830T102000Z-2", deadPID, "completed")
	olderRunning := writeRecord(t, h.records, "20260830T101500Z-1", os.Getpid(), "")

	outcome, results := prune(t, h, 1)
	requireDeleted(t, outcome, results, "20260830T102000Z-2")
	if outcome.KeptNewest != 1 || !slices.Equal(outcome.KeptRunning, []string{"20260830T101500Z-1"}) {
		t.Fatalf("outcome = %+v, want the older running run kept as running", outcome)
	}
	requireGone(t, completed)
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

// An unreadable record changed within the grace window may be a run being
// created: it is kept, and never reported as running.
func TestPruneSparesAFreshUnreadableRecord(t *testing.T) {
	h := newHistory(t)
	const runID = "20260831T120000Z-1"
	record := filepath.Join(h.records, runID+".jsonl")
	writeFile(t, record, "")

	plan := planAndPin(t, h, 0)
	if len(plan.Runs()) != 0 || plan.Outcome().KeptNewest != 0 || len(plan.Outcome().KeptRunning) != 0 || !slices.Equal(plan.Outcome().KeptUnreadable, []string{runID}) {
		t.Fatalf("plan deletes %v with outcome %+v, want the record kept unreadable", plan.Runs(), plan.Outcome())
	}
	deleteAll(plan)
	requirePresent(t, record)
}

// The same record, stale, is junk and is deleted.
func TestPruneDeletesAStaleUnreadableRecord(t *testing.T) {
	h := newHistory(t)
	const runID = "20260831T120000Z-1"
	record := filepath.Join(h.records, runID+".jsonl")
	writeFile(t, record, "")
	age(t, record, 2*time.Hour)

	outcome, results := prune(t, h, 0)
	requireDeleted(t, outcome, results, runID)
	requireGone(t, record)
}

// The report watermark and a stage it left behind are not records.
func TestPruneLeavesTheMarkerAndItsStages(t *testing.T) {
	h := newHistory(t)
	record := writeRecord(t, h.records, "20260830T101500Z-1", deadPID, "completed")
	marker := filepath.Join(h.records, "reported.json")
	const markerContent = "{\"schemaVersion\":1,\"watermark\":\"20260830T101500Z-1\"}\n"
	writeFile(t, marker, markerContent)
	stage := filepath.Join(h.records, ".reported.json.tmp-77")
	writeFile(t, stage, "stale stage")

	outcome, results := prune(t, h, 0)
	requireDeleted(t, outcome, results, "20260830T101500Z-1")
	requireGone(t, record)
	requireContent(t, marker, markerContent)
	requireContent(t, stage, "stale stage")
}

func TestPruneLeavesOtherFilesUntouched(t *testing.T) {
	h := newHistory(t)
	record := writeRecord(t, h.records, "20260830T101500Z-1", deadPID, "completed")
	notes := filepath.Join(h.records, "notes.txt")
	writeFile(t, notes, "not a record\n")

	outcome, results := prune(t, h, 0)
	requireDeleted(t, outcome, results, "20260830T101500Z-1")
	requireGone(t, record)
	requireContent(t, notes, "not a record\n")
}

// The delete checks every listed path again: one outside the records directory,
// or not a record inside it, is refused while the others are still deleted.
func TestDeleteRefusesAPathThatIsNotARecordOfThisDirectory(t *testing.T) {
	for name, place := range map[string]func(h *History) string{
		"outside the records directory": func(*History) string {
			return filepath.Join(t.TempDir(), "20260830T101500Z-0.jsonl")
		},
		"not a .jsonl file": func(h *History) string { return filepath.Join(h.records, "notes.txt") },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHistory(t)
			record := writeRecord(t, h.records, "20260830T103000Z-1", deadPID, "completed")
			other := place(h)
			writeFile(t, other, "not a record\n")
			h.listRecords = listing(
				runlog.Run{RunID: "20260830T103000Z-1", Outcome: "completed", Path: record},
				runlog.Run{RunID: "20260830T101500Z-0", Outcome: "completed", Path: other},
			)

			outcome, results := prune(t, h, 0)
			if got := failures(results); !strings.Contains(got, "refusing to delete") || !strings.Contains(got, other) {
				t.Fatalf("failures = %q, want the refusal of %s", got, other)
			}
			if !slices.Equal(outcome.Deleted, []string{"20260830T103000Z-1"}) {
				t.Fatalf("deleted = %v, want the record that is one", outcome.Deleted)
			}
			requireGone(t, record)
			requireContent(t, other, "not a record\n")
		})
	}
}

// A directory under a record's name passes the identity check and is refused
// for what it is. The readers never list one, so the listing is faked.
func TestDeleteRefusesADirectoryInPlaceOfARecord(t *testing.T) {
	h := newHistory(t)
	record := writeRecord(t, h.records, "20260830T103000Z-1", deadPID, "completed")
	directory := filepath.Join(h.records, "20260830T101500Z-0.jsonl")
	mkdir(t, directory)
	h.listRecords = listing(
		runlog.Run{RunID: "20260830T101500Z-0", Outcome: "completed", Path: directory},
		runlog.Run{RunID: "20260830T103000Z-1", Outcome: "completed", Path: record},
	)

	outcome, results := prune(t, h, 0)
	if got := failures(results); !strings.Contains(got, "not a regular file or symlink") {
		t.Fatalf("failures = %q, want the type refusal", got)
	}
	if !slices.Equal(outcome.Deleted, []string{"20260830T103000Z-1"}) {
		t.Fatalf("deleted = %v, want only the record", outcome.Deleted)
	}
	requirePresent(t, directory)
	requireGone(t, record)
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
