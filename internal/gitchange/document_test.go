package gitchange

import (
	"encoding/json"
	"errors"
	"testing"
)

// These shapes are part of the result document a caller reads.
func TestResultDocument(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		value any
		want  string
	}{
		{"nothing changed", &Changes{Files: []FileChange{}, root: "/r"}, `{"totalFiles":0}`},
		{"not measured", &Changes{Omitted: reasonUnbornHead}, `{"omitted":"unborn head","totalFiles":0}`},
		{"measurement failed", OmittedMeasurementFailed(errors.New("why")), `{"omitted":"measurement failed","cause":"why","totalFiles":0}`},
		{"every field", &Changes{
			Files:      []FileChange{{Path: "a", Status: statusAdded, Added: 1, Directory: true, Binary: true, DirtyBefore: true, NoFinalNewline: true}},
			TotalFiles: 2, Truncated: true,
		}, `{"files":[{"path":"a","status":"added","added":1,"deleted":0,"directory":true,"binary":true,"dirtyBefore":true,"noFinalNewline":true}],"totalFiles":2,"truncated":true}`},
		{"plain entry", FileChange{Path: "a", Status: statusModified}, `{"path":"a","status":"modified","added":0,"deleted":0}`},
		{"clean check", &WriteCheck{}, `{"undeclaredCount":0}`},
		{"strays", &WriteCheck{Undeclared: []string{"a"}, UndeclaredCount: 2, Truncated: true}, `{"undeclared":["a"],"undeclaredCount":2,"truncated":true}`},
		{"skipped check", SkippedManifestUnavailable(), `{"skipped":"change manifest unavailable","undeclaredCount":0}`},
		{"git change", StateChange{
			Before: State{Head: "a", Branch: "main", StashEntries: []string{"hidden"}},
			After:  State{Dirty: true, Stashes: 1},
			Stash:  &StashChange{Added: []string{"x"}, Removed: []string{"y"}},
		}, `{"before":{"head":"a","branch":"main","dirty":false,"stashes":0},"after":{"head":"","dirty":true,"stashes":1},"stash":{"added":["x"],"removed":["y"]}}`},
	} {
		got, err := json.Marshal(test.value)
		if err != nil || string(got) != test.want {
			t.Errorf("%s:\n got %s, %v\nwant %s", test.name, got, err, test.want)
		}
	}
}
