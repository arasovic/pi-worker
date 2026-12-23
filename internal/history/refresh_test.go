package history

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// The tests in this file change the disk between Pin and Refresh, which is
// where a person is answering the question.

// The records directory is swapped for a link to a directory holding a file of
// the same name. The plan no longer holds.
func TestRefreshRejectsASwappedRecordsDirectory(t *testing.T) {
	h := newHistory(t)
	const name = "20260830T101500Z-1.jsonl"
	writeRecord(t, h.records, "20260830T101500Z-1", deadPID, "completed")
	other := t.TempDir()
	decoy := filepath.Join(other, name)
	writeFile(t, decoy, "not a record")
	plan := planAndPin(t, h, 0)

	aside := swapForLink(t, h.records, other)
	requireRefresh(t, plan, false)
	requirePresent(t, decoy, filepath.Join(aside, name))
}

// The swapped-in directory lists the same, so the plan holds, and the delete
// goes through the directory that was pinned.
func TestDeleteStaysInThePinnedRecordsDirectory(t *testing.T) {
	h := newHistory(t)
	const runID = "20260830T101500Z-1"
	writeRecord(t, h.records, runID, deadPID, "completed")
	other := t.TempDir()
	replacement := writeRecord(t, other, runID, deadPID, "completed")
	plan := planAndPin(t, h, 0)

	aside := swapForLink(t, h.records, other)
	requireRefresh(t, plan, true)
	results := deleteAll(plan)
	requireDeleted(t, plan.Outcome(), results, runID)
	requireGone(t, filepath.Join(aside, runID+".jsonl"))
	requirePresent(t, replacement)
}

func TestDeleteStaysInThePinnedLegacyDirectory(t *testing.T) {
	h := newHistory(t)
	const runID = "20260830T101500Z-1"
	writeRunDir(t, h.legacy, runID)
	plan := planAndPin(t, h, 0)

	aside := vacantPath(t)
	if err := os.Rename(h.legacy, aside); err != nil {
		t.Fatal(err)
	}
	mkdir(t, h.legacy)
	writeRunDir(t, h.legacy, runID)

	requireRefresh(t, plan, true)
	results := deleteAll(plan)
	requireDeleted(t, plan.Outcome(), results, runID)
	requireGone(t, filepath.Join(aside, runID))
	requirePresent(t, filepath.Join(h.legacy, runID, "snapshot.json"))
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

func TestRefreshRejectsAChangedRecord(t *testing.T) {
	replaceWithDirectory := func(t *testing.T, record string) {
		remove(t, record)
		mkdir(t, record)
	}
	for _, test := range []struct {
		name string
		// unreadable starts with a stale record that cannot be read.
		unreadable bool
		change     func(t *testing.T, record string)
	}{
		{name: "replaced by a directory", change: replaceWithDirectory},
		{name: "unreadable, replaced by a directory", unreadable: true, change: replaceWithDirectory},
		{name: "vanished", change: remove},
		{name: "unreadable, touched", unreadable: true, change: func(t *testing.T, record string) { age(t, record, 0) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newHistory(t)
			const runID = "20260830T101500Z-1"
			record := writeRecord(t, h.records, runID, deadPID, "completed")
			if test.unreadable {
				writeFile(t, record, "not json at all\n")
				age(t, record, 2*time.Hour)
			}
			plan := planAndPin(t, h, 0)

			test.change(t, record)
			requireRefresh(t, plan, false)
		})
	}
}

func TestRefreshRejectsARecordReplacedByALink(t *testing.T) {
	h := newHistory(t)
	record := writeRecord(t, h.records, "20260830T101500Z-1", deadPID, "completed")
	target := filepath.Join(t.TempDir(), "precious.jsonl")
	writeFile(t, target, "not a record\n")
	plan := planAndPin(t, h, 0)

	remove(t, record)
	if err := os.Symlink(target, record); err != nil {
		t.Fatal(err)
	}
	requireRefresh(t, plan, false)
	requireContent(t, target, "not a record\n")
}

// A flat record that appears for a selected run directory changes what the run
// consists of.
func TestRefreshRejectsANewPlaceForASelectedRun(t *testing.T) {
	h := newHistory(t)
	const runID = "20260830T101500Z-1"
	runDir := writeRunDir(t, h.records, runID)
	plan := planAndPin(t, h, 0)

	flat := writeRecord(t, h.records, runID, deadPID, "completed")
	requireRefresh(t, plan, false)
	requirePresent(t, filepath.Join(runDir, "snapshot.json"), flat)
}

// A file that appears under a listed name that did not exist is not the one the
// plan saw, though the listing reads the same. The listing is faked.
func TestDeleteRefusesAFileThePlanNeverSaw(t *testing.T) {
	h := newHistory(t)
	const runID = "20260830T101500Z-1"
	record := filepath.Join(h.records, runID+".jsonl")
	h.listRecords = listing(runlog.Run{RunID: runID, Outcome: "completed", Path: record})
	plan := planAndPin(t, h, 0)

	writeFile(t, record, "{\"schemaVersion\":1}\n")
	requireRefresh(t, plan, true)
	results := deleteAll(plan)
	if got := failures(results); !strings.Contains(got, "no longer the record that was listed") || len(plan.Outcome().Deleted) != 0 {
		t.Fatalf("deleted %v with failures %q, want the identity refusal", plan.Outcome().Deleted, got)
	}
	if len(results) != 1 {
		t.Fatalf("results = %+v, want one", results)
	}
	requirePresent(t, record)
}

func remove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}
