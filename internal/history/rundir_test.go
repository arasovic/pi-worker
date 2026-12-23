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

// A legacy background directory whose supervisor is long gone is an
// interrupted run like any other: the directory goes, not only its snapshot.
func TestPruneDeletesAnInterruptedLegacyRun(t *testing.T) {
	h := newHistory(t)
	const runID = "20260911T085209Z-50677"
	runDir := writeRunDir(t, h.legacy, runID)
	ageRunDir(t, runDir, 19*24*time.Hour)

	outcome, results := prune(t, h, 0)
	requireDeleted(t, outcome, results, runID)
	requireGone(t, runDir)
}

// A run directory holding anything the supervisor does not write is refused
// whole: prune deletes known names one by one, never a tree.
func TestPruneRefusesARunDirectoryWithAnUnexpectedEntry(t *testing.T) {
	for name, add := range map[string]func(t *testing.T, runDir string){
		"notes.txt": func(t *testing.T, runDir string) { writeFile(t, filepath.Join(runDir, "notes.txt"), "mine") },
		"transcripts/": func(t *testing.T, runDir string) {
			writeTranscript(t, runDir, "transcripts", "a.jsonl")
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHistory(t)
			runDir := writeRunDir(t, h.records, "20260830T101500Z-1")
			writeFile(t, filepath.Join(runDir, "record.jsonl"), "{}\n")
			add(t, runDir)
			entries, err := os.ReadDir(runDir)
			if err != nil {
				t.Fatal(err)
			}

			outcome, results := prune(t, h, 0)
			if got := failures(results); !strings.Contains(got, "unexpected entry") || len(outcome.Deleted) != 0 {
				t.Fatalf("deleted %v with failures %q, want the refusal", outcome.Deleted, got)
			}
			for _, entry := range entries {
				requirePresent(t, filepath.Join(runDir, entry.Name()))
			}
		})
	}
}

// One transcript directory per worker goes with the run, an empty one too.
func TestPruneDeletesWorkerTranscriptDirectories(t *testing.T) {
	h := newHistory(t)
	const runID = "20260830T101500Z-1"
	runDir := writeRunDir(t, h.records, runID)
	writeTranscript(t, runDir, "worker-1", "2026-08-30T10-15-01-000Z_a.jsonl")
	writeTranscript(t, runDir, "worker-2", "2026-08-30T10-15-02-000Z_b.jsonl")
	mkdir(t, filepath.Join(runDir, "worker-3"))

	outcome, results := prune(t, h, 0)
	requireDeleted(t, outcome, results, runID)
	requireGone(t, runDir)
}

// Anything but a real worker-<n> directory of *.jsonl files refuses the whole
// run directory, and nothing at either level is removed.
func TestPruneRefusesAWorkerDirectoryItDoesNotRecognise(t *testing.T) {
	transcripts := func(worker string) func(t *testing.T, runDir string) []string {
		return func(t *testing.T, runDir string) []string {
			writeTranscript(t, runDir, worker, "a.jsonl")
			return []string{worker + "/a.jsonl"}
		}
	}
	for name, add := range map[string]func(t *testing.T, runDir string) []string{
		"worker-1/subdir": func(t *testing.T, runDir string) []string {
			writeTranscript(t, runDir, "worker-1", "a.jsonl")
			mkdir(t, filepath.Join(runDir, "worker-1", "subdir"))
			return []string{"worker-1/a.jsonl", "worker-1/subdir"}
		},
		"worker-1/notes.txt": func(t *testing.T, runDir string) []string {
			writeTranscript(t, runDir, "worker-1", "a.jsonl")
			writeTranscript(t, runDir, "worker-1", "notes.txt")
			return []string{"worker-1/a.jsonl", "worker-1/notes.txt"}
		},
		"worker-1/symlink.jsonl": func(t *testing.T, runDir string) []string {
			writeTranscript(t, runDir, "worker-1", "a.jsonl")
			if err := os.Symlink("a.jsonl", filepath.Join(runDir, "worker-1", "link.jsonl")); err != nil {
				t.Fatalf("symlink: %v", err)
			}
			return []string{"worker-1/a.jsonl", "worker-1/link.jsonl"}
		},
		"worker-1 symlink to a directory": func(t *testing.T, runDir string) []string {
			target := t.TempDir()
			writeFile(t, filepath.Join(target, "a.jsonl"), "{}\n")
			if err := os.Symlink(target, filepath.Join(runDir, "worker-1")); err != nil {
				t.Fatalf("symlink: %v", err)
			}
			return []string{"worker-1", filepath.Join(target, "a.jsonl")}
		},
		"worker-0":  transcripts("worker-0"),
		"worker-01": transcripts("worker-01"),
		"worker-x":  transcripts("worker-x"),
	} {
		t.Run(name, func(t *testing.T) {
			h := newHistory(t)
			runDir := writeRunDir(t, h.records, "20260830T101500Z-1")
			writeFile(t, filepath.Join(runDir, "record.jsonl"), "{}\n")
			// A good worker directory beside the bad one must survive too.
			writeTranscript(t, runDir, "worker-2", "b.jsonl")
			kept := append([]string{"record.jsonl", "snapshot.json", runlog.OwnerLockName, "worker-2/b.jsonl"}, add(t, runDir)...)

			outcome, results := prune(t, h, 0)
			if got := failures(results); !strings.Contains(got, "unexpected entry") || len(outcome.Deleted) != 0 {
				t.Fatalf("deleted %v with failures %q, want the refusal", outcome.Deleted, got)
			}
			for _, path := range kept {
				if !filepath.IsAbs(path) {
					path = filepath.Join(runDir, path)
				}
				requirePresent(t, path)
			}
		})
	}
}

// The debug log and a snapshot stage left by a killed supervisor go too.
func TestPruneDeletesOrphanedSnapshotStageAndDebugLog(t *testing.T) {
	h := newHistory(t)
	const runID = "20260830T101500Z-1"
	runDir := writeRunDir(t, h.records, runID)
	for _, name := range []string{"record.jsonl", "debug.log", ".snapshot.json.tmp-123456"} {
		writeFile(t, filepath.Join(runDir, name), "x\n")
	}

	outcome, results := prune(t, h, 0)
	requireDeleted(t, outcome, results, runID)
	requireGone(t, runDir)
}

// A run directory that cannot be read and changed within the grace window may
// be a run being created. The same directory, older, is junk.
func TestPruneUnreadableRunDirectoryGrace(t *testing.T) {
	const runID = "20260830T101500Z-1"
	setup := func(t *testing.T) (*History, string) {
		h := newHistory(t)
		runDir := emptyRunDir(t, h.records, runID)
		writeFile(t, filepath.Join(runDir, "snapshot.json"), "not json")
		return h, runDir
	}

	t.Run("changed within the grace window", func(t *testing.T) {
		h, runDir := setup(t)
		outcome, results := prune(t, h, 0)
		requireDeleted(t, outcome, results)
		if !slices.Equal(outcome.KeptUnreadable, []string{runID}) {
			t.Fatalf("kept unreadable = %v, want %s", outcome.KeptUnreadable, runID)
		}
		requirePresent(t, filepath.Join(runDir, "snapshot.json"))
	})

	t.Run("older than the grace window", func(t *testing.T) {
		h, runDir := setup(t)
		ageRunDir(t, runDir, 2*time.Hour)
		outcome, results := prune(t, h, 0)
		requireDeleted(t, outcome, results, runID)
		requireGone(t, runDir)
	})
}

// A run found in all three places is one run: all of it goes, reported once.
func TestPruneDeletesEveryArtifactOfARunOnce(t *testing.T) {
	h := newHistory(t)
	const runID = "20260830T101500Z-1"
	legacyDir := writeRunDir(t, h.legacy, runID)
	runDir := writeRunDir(t, h.records, runID)
	flat := writeRecord(t, h.records, runID, deadPID, "completed")

	outcome, results := prune(t, h, 0)
	requireDeleted(t, outcome, results, runID)
	requireGone(t, legacyDir, runDir, flat)
}

// keep counts runs, not files.
func TestPruneKeepCountsRunsAcrossLayouts(t *testing.T) {
	h := newHistory(t)
	const newest, middle, oldest = "20260830T103000Z-3", "20260830T102000Z-2", "20260830T101500Z-1"
	newestDir := writeRunDir(t, h.legacy, newest)
	newestFlat := writeRecord(t, h.records, newest, deadPID, "completed")
	middleDir := writeRunDir(t, h.records, middle)
	oldestFlat := writeRecord(t, h.records, oldest, deadPID, "completed")

	outcome, results := prune(t, h, 1)
	requireDeleted(t, outcome, results, oldest, middle)
	if outcome.KeptNewest != 1 {
		t.Fatalf("kept newest = %d, want 1", outcome.KeptNewest)
	}
	requirePresent(t, newestDir, newestFlat)
	requireGone(t, middleDir, oldestFlat)
}
