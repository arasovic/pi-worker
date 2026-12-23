package history

import (
	"slices"
	"testing"
)

// A run found in several places is listed once, from the run directory under
// the records directory before the legacy one, and from either before its flat
// record.
func TestListShowsEachRunOnceNewestFirst(t *testing.T) {
	h := newHistory(t)
	if runs, err := h.List(); err != nil || runs == nil || len(runs) != 0 {
		t.Fatalf("empty history = (%#v, %v), want an empty list", runs, err)
	}
	const oldest, middle, newest = "20260830T101500Z-1", "20260830T102000Z-2", "20260830T103000Z-3"
	flat := writeRecord(t, h.records, oldest, deadPID, "completed")
	legacy := writeRunDir(t, h.legacy, middle)
	writeRecord(t, h.records, middle, deadPID, "completed")
	current := writeRunDir(t, h.records, newest)
	writeRunDir(t, h.legacy, newest)
	writeRecord(t, h.records, newest, deadPID, "completed")

	runs, err := h.List()
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, run := range runs {
		paths = append(paths, run.Path)
	}
	if want := []string{current, legacy, flat}; !slices.Equal(paths, want) {
		t.Errorf("listed %q, want %q", paths, want)
	}
}
