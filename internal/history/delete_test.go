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

// An unknown run directory that was stale when listed and changed since is
// spared at the delete, not removed.
func TestDeleteSparesAnUnknownDirectoryChangedSinceThePlan(t *testing.T) {
	h := newHistory(t)
	const runID = "20260830T101500Z-1"
	runDir := emptyRunDir(t, h.records, runID)
	age(t, runDir, 2*time.Hour)
	plan := planAndPin(t, h, 0)

	age(t, runDir, 0)
	results := deleteAll(plan)
	if len(results) != 1 || results[0].Fate != Spared || !slices.Equal(plan.Outcome().KeptUnreadable, []string{runID}) {
		t.Fatalf("Delete reported %+v, kept unreadable %v, want the run spared as unreadable", results, plan.Outcome().KeptUnreadable)
	}
	requirePresent(t, runDir)
}

// The same for a flat record, though its changed timestamp would also fail the
// identity check: freshness is asked first.
func TestDeleteSparesAnUnknownRecordChangedSinceThePlan(t *testing.T) {
	h := newHistory(t)
	const runID = "20260830T101500Z-1"
	record := writeRecord(t, h.records, runID, deadPID, "completed")
	writeFile(t, record, "not json at all\n")
	age(t, record, 2*time.Hour)
	plan := planAndPin(t, h, 0)

	age(t, record, 0)
	results := deleteAll(plan)
	if len(results) != 1 || results[0].Fate != Spared || !slices.Equal(plan.Outcome().KeptUnreadable, []string{runID}) {
		t.Fatalf("Delete reported %+v, kept unreadable %v, want the run spared as unreadable", results, plan.Outcome().KeptUnreadable)
	}
	requirePresent(t, record)
}

// A run directory that changed after the plan is not the one that was shown.
func TestDeleteRefusesARunDirectoryChangedSinceThePlan(t *testing.T) {
	h := newHistory(t)
	runDir := writeRunDir(t, h.records, "20260830T101500Z-1")
	age(t, runDir, time.Hour)
	plan := planAndPin(t, h, 0)

	writeFile(t, filepath.Join(runDir, "debug.log"), "new\n")
	if got := failures(deleteAll(plan)); !strings.Contains(got, "no longer the run directory that was listed") {
		t.Fatalf("failures = %q, want the identity refusal", got)
	}
	requirePresent(t, filepath.Join(runDir, "snapshot.json"), filepath.Join(runDir, "debug.log"))
}

// A record that cannot be looked up counts as fresh, so it is spared.
func TestRecentlyModifiedUnstatablePathSpares(t *testing.T) {
	dir := t.TempDir()
	if !recentlyModified(filepath.Join(dir, "missing.jsonl")) {
		t.Fatalf("recentlyModified on an unstatable path = false, want true: a record that cannot be examined must be spared, not deleted")
	}
}

// Freshness is the link's own timestamp, never the target's, and a selected
// symlink record is removed as a link: its target is never touched.
func TestPruneSymlinkRecordByTheLinkNotTheTarget(t *testing.T) {
	h := newHistory(t)
	targetPath := filepath.Join(t.TempDir(), "old.jsonl")
	if err := os.WriteFile(targetPath, []byte("not a record\n"), 0o600); err != nil {
		t.Fatalf("write target: %v", err)
	}
	age(t, targetPath, 2*time.Hour)
	const runID = "20260831T120000Z-1"
	linkPath := filepath.Join(h.records, runID+".jsonl")
	if err := os.Symlink(targetPath, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	// The link is new and its target is old: the unknown record is spared.
	plan := planAndPin(t, h, 0)
	if len(plan.Runs()) != 0 || !slices.Equal(plan.Outcome().KeptUnreadable, []string{runID}) {
		t.Fatalf("plan deletes %v and keeps unreadable %v, want the fresh link kept", plan.Runs(), plan.Outcome().KeptUnreadable)
	}

	// The same link, selected under an outcome that is never spared: a gate
	// that refused it by type would leave it forever, and one that followed
	// it would destroy the target.
	h.listRecords = func(string) ([]runlog.Run, error) {
		return []runlog.Run{{RunID: runID, Outcome: "completed", Path: linkPath}}, nil
	}
	results := deleteAll(planAndPin(t, h, 0))
	if len(results) != 1 || results[0].Fate != Deleted {
		t.Fatalf("Delete reported %+v, want the run deleted", results)
	}
	requireGone(t, linkPath)
	requirePresent(t, targetPath)
}
