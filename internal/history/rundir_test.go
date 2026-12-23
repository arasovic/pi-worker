package history

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/runlog"
)

// Everything a supervisor writes goes with the run, what a killed one left
// behind and an empty worker directory included.
func TestPruneDeletesEverythingASupervisorWrites(t *testing.T) {
	h := newHistory(t)
	const runID = "20260830T101500Z-1"
	runDir := writeRunDir(t, h.records, runID)
	for _, name := range []string{"record.jsonl", "debug.log", ".snapshot.json.tmp-123456"} {
		writeFile(t, filepath.Join(runDir, name), "x\n")
	}
	writeTranscript(t, runDir, "worker-1", "2026-08-30T10-15-01-000Z_a.jsonl")
	writeTranscript(t, runDir, "worker-2", "2026-08-30T10-15-02-000Z_b.jsonl")
	mkdir(t, filepath.Join(runDir, "worker-3"))

	outcome, results := prune(t, h, 0)
	requireDeleted(t, outcome, results, runID)
	requireGone(t, runDir)
}

// Prune deletes known names one by one. A run directory holding anything else
// is refused whole, and nothing at either level is removed.
func TestPruneRefusesARunDirectoryWithAnUnexpectedEntry(t *testing.T) {
	transcripts := func(worker string) func(t *testing.T, runDir string) []string {
		return func(t *testing.T, runDir string) []string {
			writeTranscript(t, runDir, worker, "a.jsonl")
			return []string{worker + "/a.jsonl"}
		}
	}
	for name, add := range map[string]func(t *testing.T, runDir string) []string{
		"notes.txt": func(t *testing.T, runDir string) []string {
			writeFile(t, filepath.Join(runDir, "notes.txt"), "mine")
			return []string{"notes.txt"}
		},
		"transcripts/": transcripts("transcripts"),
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

// keep counts runs across the three layouts, and a run found in all of them is
// deleted whole and reported once.
func TestPruneCountsRunsAcrossLayouts(t *testing.T) {
	h := newHistory(t)
	const newest, middle, oldest = "20260830T103000Z-3", "20260830T102000Z-2", "20260830T101500Z-1"
	newestDir := writeRunDir(t, h.legacy, newest)
	newestFlat := writeRecord(t, h.records, newest, deadPID, "completed")
	gone := []string{
		writeRunDir(t, h.legacy, middle),
		writeRunDir(t, h.records, middle),
		writeRecord(t, h.records, middle, deadPID, "completed"),
		writeRecord(t, h.records, oldest, deadPID, "completed"),
	}

	outcome, results := prune(t, h, 1)
	requireDeleted(t, outcome, results, oldest, middle)
	if outcome.KeptNewest != 1 {
		t.Fatalf("kept newest = %d, want 1", outcome.KeptNewest)
	}
	requirePresent(t, newestDir, newestFlat)
	requireGone(t, gone...)
}
