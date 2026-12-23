package history

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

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

// age moves the modification time of path back by age.
func age(t *testing.T, path string, by time.Duration) {
	t.Helper()
	then := time.Now().Add(-by)
	if err := os.Chtimes(path, then, then); err != nil {
		t.Fatalf("age %s: %v", path, err)
	}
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

// emptyRunDir makes a run directory that holds nothing, which lists as unknown.
func emptyRunDir(t *testing.T, parent, runID string) string {
	t.Helper()
	dir := filepath.Join(parent, runID)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	return dir
}
