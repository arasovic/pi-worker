package history

import (
	"os"
	"time"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// pruneGraceWindow is how recent an unclassifiable record's file must
// be to count as possibly still being written. A record that was
// modified within the last hour and cannot be read may be a run that
// just created its record and has not yet written its start line; no
// record is legitimately left half-written for an hour, so an older
// unreadable record is still exactly the junk prune exists to clear.
const pruneGraceWindow = runlog.UnknownGrace

// pruneSelection is one prune's whole selection in runs-newest-first
// order: the runs to delete, the running and unreadable runs spared
// and reported apart — with keptRunningIDs and keptUnreadableIDs
// holding their ids in the same order — every artifact each run was
// found under, the per-path file each delete candidate's artifact was
// when chosen, which removeRunRecord and removeRunDir compare the name
// against at the delete, and keptNewest, the kept count capped at the
// number of listed runs.
type pruneSelection struct {
	toDelete          []runlog.Run
	keptRunning       []runlog.Run
	keptUnreadable    []runlog.Run
	keptRunningIDs    []string
	keptUnreadableIDs []string
	artifacts         map[string][]runArtifact
	listedFiles       map[string]os.FileInfo
	keptNewest        int
}

// selectPruneRuns chooses what a prune deletes and what it spares,
// running entirely on top of listRunInventory. The first keep runs are
// kept whatever their outcome and are never candidates. Every later
// run is a candidate, judged by every artifact it was found under. Two
// kinds of candidate are kept, and they are reported apart. A
// candidate any of whose artifacts is still running is kept and
// reported as running — a run still writing to its record must never
// have that record pulled out from under it, and a background run's
// flat record can still read running after its snapshot turned
// terminal. A candidate with an artifact too unreadable to classify is
// kept and reported separately when that artifact could be one being
// written: either it changed within the grace window, or its timestamp
// could not be read at all — an artifact whose timestamp this reader
// cannot even examine is exactly the one not to delete. The same
// freshness question is asked a second time, at the moment of each
// delete, because the prompt can wait on a person: an artifact stale
// when listed may be freshly changed by the time the delete happens —
// see removeRunRecord and removeRunDir. Every other candidate is
// deleted, stale unknown ones included: an unreadable record is
// exactly the junk this command exists to clear.
func selectPruneRuns(runs []runlog.Run, artifacts map[string][]runArtifact, keep int) pruneSelection {
	var selection pruneSelection
	selection.artifacts = artifacts
	selection.keptNewest = keep
	if selection.keptNewest > len(runs) {
		selection.keptNewest = len(runs)
	}
	// A candidate artifact whose file cannot be looked up here keeps
	// nothing for its path: what delete-time would compare is absent,
	// and the removal refuses any artifact it cannot examine, so the
	// entry-less artifact gets exactly that refusal at the delete.
	selection.listedFiles = make(map[string]os.FileInfo)
	for i, run := range runs {
		if i < keep {
			continue
		}
		running, unreadable := false, false
		for _, art := range artifacts[run.RunID] {
			running = running || art.Outcome == "running"
			unreadable = unreadable || (art.Outcome == "unknown" && recordRecentlyModified(art.Path))
		}
		if running {
			selection.keptRunning = append(selection.keptRunning, run)
			continue
		}
		if unreadable {
			selection.keptUnreadable = append(selection.keptUnreadable, run)
			continue
		}
		selection.toDelete = append(selection.toDelete, run)
		for _, art := range artifacts[run.RunID] {
			if info, err := os.Lstat(art.Path); err == nil {
				selection.listedFiles[art.Path] = info
			}
		}
	}
	selection.keptRunningIDs = make([]string, 0, len(selection.keptRunning))
	for _, run := range selection.keptRunning {
		selection.keptRunningIDs = append(selection.keptRunningIDs, run.RunID)
	}
	selection.keptUnreadableIDs = make([]string, 0, len(selection.keptUnreadable))
	for _, run := range selection.keptUnreadable {
		selection.keptUnreadableIDs = append(selection.keptUnreadableIDs, run.RunID)
	}
	return selection
}

// pruneDeletionSelectionEqual reports whether two selections would
// delete the same runs, in the same order, each through the same
// artifact paths.
func pruneDeletionSelectionEqual(a, b pruneSelection) bool {
	if len(a.toDelete) != len(b.toDelete) {
		return false
	}
	for i := range a.toDelete {
		if a.toDelete[i].Path != b.toDelete[i].Path || a.toDelete[i].RunID != b.toDelete[i].RunID {
			return false
		}
		artsA, artsB := a.artifacts[a.toDelete[i].RunID], b.artifacts[b.toDelete[i].RunID]
		if len(artsA) != len(artsB) {
			return false
		}
		for j := range artsA {
			if artsA[j].Path != artsB[j].Path {
				return false
			}
		}
	}
	return true
}

// recordRecentlyModified reports whether the record's file was
// modified within the grace window: only a fresh file can be a record
// in the middle of being written. The file's own timestamp is the one
// that matters — Lstat, never Stat, so a symlink's target never
// answers for the link — and a file that cannot be looked up reports
// fresh, not stale: a record this reader cannot even examine is
// exactly the one not to delete. Doubt resolves toward silence, never
// toward acting, the same direction every other reader here takes.
func recordRecentlyModified(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return true
	}
	return time.Since(info.ModTime()) <= pruneGraceWindow
}
