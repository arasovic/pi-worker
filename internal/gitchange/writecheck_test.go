package gitchange

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// writeCheckDocument marshals check and returns the decoded document,
// so tests can assert the exact serialized key set.
func writeCheckDocument(t *testing.T, check *WriteCheck) map[string]any {
	t.Helper()
	data, err := json.Marshal(check)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return document
}

// assertExactJSONKeys fails unless document carries exactly the given
// keys.
func assertExactJSONKeys(t *testing.T, document map[string]any, want ...string) {
	t.Helper()
	if len(document) != len(want) {
		t.Fatalf("document keys = %v, want %v", documentKeys(document), want)
	}
	for _, key := range want {
		if _, present := document[key]; !present {
			t.Fatalf("document missing key %q: %v", key, document)
		}
	}
}

func documentKeys(document map[string]any) []string {
	keys := make([]string, 0, len(document))
	for key := range document {
		keys = append(keys, key)
	}
	return keys
}

func TestWritesInsideDeclarationClean(t *testing.T) {
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		return os.WriteFile(filepath.Join(dir, "file.txt"), []byte("changed\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("file.txt")})
	writes := result.Writes
	if writes == nil {
		t.Fatalf("writes = nil, want a verdict on an in-declaration run")
	}
	if writes.Skipped != "" || writes.UndeclaredCount != 0 || len(writes.Undeclared) != 0 || writes.Truncated {
		t.Fatalf("writes = %#v, want checked-clean", writes)
	}
	// The presence discipline: a checked run serializes undeclaredCount
	// as a present zero, never as an absent field, and carries neither
	// the empty undeclared list, a false truncation, nor a skip reason.
	document := writeCheckDocument(t, writes)
	assertExactJSONKeys(t, document, "undeclaredCount")
	if document["undeclaredCount"] != float64(0) {
		t.Fatalf("undeclaredCount = %v, want present 0", document["undeclaredCount"])
	}
}

func TestWritesFromSubdirectoryReanchorDeclarations(t *testing.T) {
	// --writes paths are relative to the run workspace, while the change
	// manifest is relative to the repository root. Both directions matter:
	// the workspace file must be accepted, and the root-level sibling with
	// the same relative spelling must remain undeclared.
	repo := newGitRepo(t)
	workspace := filepath.Join(repo, "sub")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	result := runWithWrites(t, mutate(func(dir string) error {
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("workspace\n"), 0o644); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(repo, "file.txt"), []byte("root\n"), 0o644)
	}),

		workspace, []string{"a"}, [][]string{declaredPaths("file.txt")})
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	if writes.UndeclaredCount != 1 || len(writes.Undeclared) != 1 || writes.Undeclared[0] != "file.txt" || writes.Truncated {
		t.Fatalf("writes = %#v, want only root-level file.txt undeclared", writes)
	}
}

func TestWritesWorkspaceSpelledInOtherCase(t *testing.T) {
	// A workspace whose spelling differs from git's canonical root only
	// in letter case must still anchor declarations inside the repository.
	// The manifest is rooted at git's spelling, so the write check has to
	// re-spell the workspace from git's root and prefix rather than from
	// req.Workspace. The skip keeps Linux CI green: a case-sensitive
	// filesystem cannot express the differing spelling at all.
	t.Run("root", func(t *testing.T) {
		repo := newGitRepo(t)
		workspace := strings.ToUpper(repo)
		real, err := os.Stat(repo)
		if err != nil {
			t.Fatalf("stat repo: %v", err)
		}
		respelled, err := os.Stat(workspace)
		if err != nil || !os.SameFile(real, respelled) {
			t.Skip("filesystem is case-sensitive")
		}
		result := runWithWrites(t, mutate(func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "file.txt"), []byte("changed\n"), 0o644)
		}),

			workspace, []string{"a"}, [][]string{declaredPaths("file.txt")})
		writes := result.Writes
		if writes == nil {
			t.Fatalf("writes = nil, want a verdict")
		}
		if writes.Skipped != "" || writes.UndeclaredCount != 0 || len(writes.Undeclared) != 0 {
			t.Fatalf("writes = %#v, want checked-clean", writes)
		}
	})
	t.Run("subdirectory", func(t *testing.T) {
		repo := newGitRepo(t)
		realSubdir := filepath.Join(repo, "sub")
		if err := os.MkdirAll(realSubdir, 0o755); err != nil {
			t.Fatalf("mkdir sub: %v", err)
		}
		workspace := filepath.Join(repo, "SUB")
		real, err := os.Stat(realSubdir)
		if err != nil {
			t.Fatalf("stat sub: %v", err)
		}
		respelled, err := os.Stat(workspace)
		if err != nil || !os.SameFile(real, respelled) {
			t.Skip("filesystem is case-sensitive")
		}
		result := runWithWrites(t, mutate(func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "file.txt"), []byte("changed\n"), 0o644)
		}),

			workspace, []string{"a"}, [][]string{declaredPaths("file.txt")})
		writes := result.Writes
		if writes == nil {
			t.Fatalf("writes = nil, want a verdict")
		}
		if writes.Skipped != "" || writes.UndeclaredCount != 0 || len(writes.Undeclared) != 0 {
			t.Fatalf("writes = %#v, want checked-clean", writes)
		}
	})
}

func TestWritesUndeclaredPathReported(t *testing.T) {
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "src", "a.txt"), []byte("a\n"), 0o644); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "src", "stray.txt"), []byte("stray\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("src/a.txt")})
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	if writes.UndeclaredCount != 1 || len(writes.Undeclared) != 1 || writes.Undeclared[0] != "src/stray.txt" || writes.Truncated {
		t.Fatalf("writes = %#v, want exactly src/stray.txt undeclared", writes)
	}
	document := writeCheckDocument(t, writes)
	assertExactJSONKeys(t, document, "undeclared", "undeclaredCount")
	if document["undeclaredCount"] != float64(1) {
		t.Fatalf("undeclaredCount = %v, want 1", document["undeclaredCount"])
	}
}

func TestWritesDirectoryDeclarationCoversBeneath(t *testing.T) {
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		if err := os.MkdirAll(filepath.Join(dir, "src", "a"), 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "src", "a", "b.go"), []byte("package a\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("src/a")})
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	if writes.UndeclaredCount != 0 || len(writes.Undeclared) != 0 || writes.Truncated {
		t.Fatalf("writes = %#v, want the file beneath the declared directory covered", writes)
	}
}

func TestWritesPrefixWithoutSegmentBoundaryUndeclared(t *testing.T) {
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "src", "ab.go"), []byte("package ab\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("src/a")})
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	// Declaring src/a must not cover src/ab.go: "a" is a string prefix
	// but not a segment.
	if writes.UndeclaredCount != 1 || len(writes.Undeclared) != 1 || writes.Undeclared[0] != "src/ab.go" || writes.Truncated {
		t.Fatalf("writes = %#v, want exactly src/ab.go undeclared", writes)
	}
}

func TestWritesAbsentWithoutDeclaration(t *testing.T) {
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		return os.WriteFile(filepath.Join(dir, "file.txt"), []byte("changed\n"), 0o644)
	}),

		dir, []string{"a"}, nil)
	if result.Writes != nil {
		t.Fatalf("writes = %#v, want nil when the request declared nothing", result.Writes)
	}
}

func TestWritesDeclaredEmptySetCheckedCleanWhenNothingChanged(t *testing.T) {
	// A task that declared it writes nothing, on a run that changed
	// nothing, gets a clean verdict, not a skip: the read-only run is
	// proven read-only, which is the whole point of the writes-nothing
	// declaration.
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		return nil
	}),

		dir, []string{"a"}, [][]string{declaredPaths()})
	writes := result.Writes
	if writes == nil {
		t.Fatalf("writes = nil, want a verdict on a declared writes-nothing run")
	}
	if writes.Skipped != "" || writes.UndeclaredCount != 0 || len(writes.Undeclared) != 0 || writes.Truncated {
		t.Fatalf("writes = %#v, want checked-clean", writes)
	}
}

func TestWritesDeclaredEmptySetReportsStrayPathUndeclared(t *testing.T) {
	// A task that declared it writes nothing, on a run that changed one
	// path: that path is undeclared. The empty set is a real declaration
	// the check holds the run to, not an absence the check skips over.
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		return os.WriteFile(filepath.Join(dir, "file.txt"), []byte("changed\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths()})
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	if writes.UndeclaredCount != 1 || len(writes.Undeclared) != 1 || writes.Undeclared[0] != "file.txt" || writes.Truncated {
		t.Fatalf("writes = %#v, want exactly file.txt undeclared", writes)
	}
}

func TestWritesOneTaskDeclaresOneDeclaresWritesNothing(t *testing.T) {
	// A run where one task declares paths and another declares the empty
	// set: both declared, so the check runs, and only paths outside the
	// pooled declaration are undeclared. The writes-nothing task's
	// emptiness is a statement, not a gap in the declaration.
	dir := newGitRepo(t)
	result := runWithWrites(t, byTask(map[int]func(dir string) error{
		1: func(dir string) error {
			if err := os.MkdirAll(filepath.Join(dir, "src", "a"), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, "src", "a", "a.txt"), []byte("a\n"), 0o644); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("stray\n"), 0o644)
		},
		2: nil, // declares writes-nothing, writes nothing
	}), dir, []string{"a", "b"}, [][]string{declaredPaths("src/a"), declaredPaths()})
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict: the writes-nothing task declared, so the check runs", writes)
	}
	if writes.UndeclaredCount != 1 || len(writes.Undeclared) != 1 || writes.Undeclared[0] != "stray.txt" || writes.Truncated {
		t.Fatalf("writes = %#v, want exactly stray.txt undeclared", writes)
	}
}

func TestWritesVerdictOnDirtyBeforeState(t *testing.T) {
	// A dirty before-state is measured, so the write check answers: the
	// untouched dirty path is subtracted from the manifest, nothing was
	// changed, and the declared path comes back clean — a verdict, not
	// a manifest-unavailable skip.
	dir := newGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	result := runWithWrites(t, idle, dir, []string{"a"}, [][]string{declaredPaths("file.txt")})
	if result.Changes == nil || result.Changes.Omitted != "" {
		t.Fatalf("changes = %#v, want a measured manifest on the dirty before-state", result.Changes)
	}
	if result.Changes.TotalFiles != 0 {
		t.Fatalf("changes = %#v, want zero changed paths", result.Changes)
	}
	writes := result.Writes
	if writes == nil {
		t.Fatalf("writes = nil, want a verdict")
	}
	if writes.Skipped != "" {
		t.Fatalf("skipped = %q, want a verdict", writes.Skipped)
	}
	if writes.UndeclaredCount != 0 || len(writes.Undeclared) != 0 || writes.Truncated {
		t.Fatalf("writes = %#v, want checked-clean", writes)
	}
	document := writeCheckDocument(t, writes)
	assertExactJSONKeys(t, document, "undeclaredCount")
	if document["undeclaredCount"] != float64(0) {
		t.Fatalf("undeclaredCount = %v, want present 0", document["undeclaredCount"])
	}
}

func TestWritesFindsUndeclaredBeyondManifestCap(t *testing.T) {
	// The manifest caps its kept entries at maxChangeFiles and drops
	// untracked files beyond the cap without measuring them; the check
	// must still see every changed path, including one that appears
	// only beyond the cap. The files are created inside the worker, so
	// the before-tree stays clean and the manifest is measured instead
	// of omitted — creating them first would silently turn this test
	// into a test of the skip path.
	dir := newGitRepo(t)
	declared := make([]string, 0, maxChangeFiles)
	for i := 0; i < maxChangeFiles; i++ {
		declared = append(declared, fmt.Sprintf("a%03d.txt", i))
	}
	result := runWithWrites(t, mutate(func(dir string) error {
		for i := 0; i < maxChangeFiles; i++ {
			path := filepath.Join(dir, fmt.Sprintf("a%03d.txt", i))
			if err := os.WriteFile(path, []byte("line\n"), 0o644); err != nil {
				return err
			}
		}
		return os.WriteFile(filepath.Join(dir, "z000.txt"), []byte("stray\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths(declared...)})
	changes := result.Changes
	if changes == nil || changes.Omitted != "" {
		t.Fatalf("changes = %#v, want a measured manifest", changes)
	}
	if !changes.Truncated || changes.TotalFiles != maxChangeFiles+1 || len(changes.Files) != maxChangeFiles {
		t.Fatalf("changes = %#v, want a truncated %d-path manifest", changes, maxChangeFiles+1)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	if writes.UndeclaredCount != 1 || len(writes.Undeclared) != 1 || writes.Undeclared[0] != "z000.txt" || writes.Truncated {
		t.Fatalf("writes = %#v, want exactly z000.txt undeclared from beyond the cap", writes)
	}
}

func TestWritesSpellingsCleanThroughFullPipeline(t *testing.T) {
	// The accepted spellings were only ever driven by calling checkWrites
	// directly on a hand-built Changes; the trailing slash and the
	// doubled separator must also travel the real route — validate, a
	// real git workspace, the manifest, and then the check — with a path
	// changed beneath the declaration coming back clean.
	tests := []string{
		"internal/run/", // trailing slash
		"internal//run", // doubled separator
	}
	for _, declared := range tests {
		t.Run(declared, func(t *testing.T) {
			dir := newGitRepo(t)
			result := runWithWrites(t, mutate(func(dir string) error {
				if err := os.MkdirAll(filepath.Join(dir, "internal", "run"), 0o755); err != nil {
					return err
				}
				return os.WriteFile(filepath.Join(dir, "internal", "run", "x.go"), []byte("package run\n"), 0o644)
			}),

				dir, []string{"a"}, [][]string{declaredPaths(declared)})
			writes := result.Writes
			if writes == nil || writes.Skipped != "" {
				t.Fatalf("writes = %#v, want a verdict", writes)
			}
			if writes.UndeclaredCount != 0 || len(writes.Undeclared) != 0 || writes.Truncated {
				t.Fatalf("writes = %#v, want checked-clean for declared %q", writes, declared)
			}
		})
	}
}

func TestWritesUndeclaredListTruncatedAtCap(t *testing.T) {
	// More than maxChangeFiles changed paths are outside the
	// declaration: UndeclaredCount carries the true count and the list
	// itself is capped, with Truncated set. Tracked files keep the
	// measurement to one diff command, so the run stays fast.
	const total = maxChangeFiles + 110
	dir := newGitRepo(t)
	for i := 0; i < total; i++ {
		path := filepath.Join(dir, fmt.Sprintf("f%03d.txt", i))
		if err := os.WriteFile(path, []byte("one\n"), 0o644); err != nil {
			t.Fatalf("write file: %v", err)
		}
	}
	gitCommit(t, dir)
	declared := make([]string, 0, maxChangeFiles)
	for i := 0; i < maxChangeFiles; i++ {
		declared = append(declared, fmt.Sprintf("f%03d.txt", i))
	}
	result := runWithWrites(t, mutate(func(dir string) error {
		for i := 0; i < total; i++ {
			path := filepath.Join(dir, fmt.Sprintf("f%03d.txt", i))
			if err := os.WriteFile(path, []byte("two\n"), 0o644); err != nil {
				return err
			}
		}
		return nil
	}),

		dir, []string{"a"}, [][]string{declaredPaths(declared...)})
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	const undeclared = total - maxChangeFiles
	if writes.UndeclaredCount != undeclared {
		t.Fatalf("undeclaredCount = %d, want %d", writes.UndeclaredCount, undeclared)
	}
	if !writes.Truncated {
		t.Fatalf("truncated = false, want true when the cap dropped undeclared paths")
	}
	if len(writes.Undeclared) != maxChangeFiles {
		t.Fatalf("undeclared = %d entries, want the %d cap", len(writes.Undeclared), maxChangeFiles)
	}
	// The undeclared paths sort by path, so the cap keeps the first
	// hundred of the f100..f209 range.
	if writes.Undeclared[0] != "f100.txt" {
		t.Fatalf("first undeclared = %q, want f100.txt", writes.Undeclared[0])
	}
	if writes.Undeclared[maxChangeFiles-1] != "f199.txt" {
		t.Fatalf("last undeclared = %q, want f199.txt", writes.Undeclared[maxChangeFiles-1])
	}
	document := writeCheckDocument(t, writes)
	assertExactJSONKeys(t, document, "truncated", "undeclared", "undeclaredCount")
	if document["truncated"] != true {
		t.Fatalf("truncated = %v, want true", document["truncated"])
	}
}

func TestWriteCheckCleanVerdictForEveryAcceptedDeclaredForm(t *testing.T) {
	// The request keeps the raw declared strings; only validate's
	// discarded normalized copy was Clean'ed, so a trailing slash, a
	// ./ prefix, a doubled separator, an interior ., and a non-escaping
	// interior .. each reached the check uncleaned and each falsely
	// flagged a changed path beneath it as undeclared. The check must
	// clean its own declared inputs, so every form validation accepts
	// yields a clean verdict.
	tests := []string{
		"internal/run/",       // trailing slash
		"./internal/run",      // ./ prefix
		"internal//run",       // doubled separator
		"internal/./run",      // interior .
		"src/../internal/run", // non-escaping interior ..
	}
	for _, declared := range tests {
		t.Run(declared, func(t *testing.T) {
			check := checkWrites(&Changes{allPaths: []string{"internal/run/x.go"}}, [][]string{declaredPaths(declared)}, "", nil)
			if check.Skipped != "" || check.UndeclaredCount != 0 || len(check.Undeclared) != 0 || check.Truncated {
				t.Fatalf("writes = %#v, want checked-clean for declared %q", check, declared)
			}
		})
	}
}

func TestWriteCheckCollapsedDirectoryEntryCoveredLikeItsPath(t *testing.T) {
	// A collapsed nested repository participates in the write check as
	// one path — the directory itself. A declaration of the directory
	// covers the entry in either spelling (the check cleans its own
	// declared inputs), a declaration of something inside the
	// repository does not cover the directory entry, and an uncovered
	// entry is undeclared exactly once. The check compares canonical
	// paths, so a changed directory is never reported under two
	// spellings of one path.
	tests := []struct {
		name     string
		changed  string
		declared []string
		count    int
	}{
		{name: "declared plain directory", changed: "nested", declared: []string{"nested"}, count: 0},
		{name: "declared with trailing slash", changed: "nested", declared: []string{"nested/"}, count: 0},
		{name: "declared parent segment", changed: "src/nested", declared: []string{"src"}, count: 0},
		{name: "declared inside the repository does not cover", changed: "nested", declared: []string{"nested/a.go"}, count: 1},
		{name: "nothing declared", changed: "nested", declared: nil, count: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			check := checkWrites(&Changes{allPaths: []string{test.changed}}, [][]string{declaredPaths(test.declared...)}, "", nil)
			if check.Skipped != "" {
				t.Fatalf("writes = %#v, want a verdict", check)
			}
			if check.UndeclaredCount != test.count {
				t.Fatalf("undeclaredCount = %d, want %d for declaration %v", check.UndeclaredCount, test.count, test.declared)
			}
			if test.count == 0 {
				if len(check.Undeclared) != 0 || check.Truncated {
					t.Fatalf("writes = %#v, want checked-clean", check)
				}
			} else if len(check.Undeclared) != 1 || check.Undeclared[0] != test.changed {
				t.Fatalf("undeclared = %#v, want the directory entry once", check.Undeclared)
			}
		})
	}
}

func TestWriteCheckUndeclaredListFullAtCapNotTruncated(t *testing.T) {
	// Exactly maxChangeFiles undeclared paths: the list is full, the
	// cap dropped nothing, and Truncated must not be set. This is the
	// boundary itself — an off-by-one in either direction would pass
	// the driven counts alone — and UndeclaredCount must carry the true
	// count, not the length of the list, which happens to agree here
	// only because nothing was dropped.
	paths := make([]string, maxChangeFiles)
	for i := range paths {
		paths[i] = fmt.Sprintf("f%03d.txt", i)
	}
	check := checkWrites(&Changes{allPaths: paths}, [][]string{declaredPaths("declared.txt")}, "", nil)
	if check.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", check)
	}
	if check.Truncated {
		t.Fatalf("truncated = true, want false when the cap dropped nothing")
	}
	if check.UndeclaredCount != maxChangeFiles || len(check.Undeclared) != maxChangeFiles {
		t.Fatalf("undeclaredCount = %d, undeclared = %d entries, want both %d", check.UndeclaredCount, len(check.Undeclared), maxChangeFiles)
	}
}

func TestWriteCheckUndeclaredListCappedOnePastCap(t *testing.T) {
	// One more than maxChangeFiles undeclared paths: the cap drops the
	// last entry and sets Truncated. UndeclaredCount must still carry
	// the true count, not the length of the capped list.
	paths := make([]string, maxChangeFiles+1)
	for i := range paths {
		paths[i] = fmt.Sprintf("f%03d.txt", i)
	}
	check := checkWrites(&Changes{allPaths: paths}, [][]string{declaredPaths("declared.txt")}, "", nil)
	if check.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", check)
	}
	if !check.Truncated {
		t.Fatalf("truncated = false, want true when the cap dropped an entry")
	}
	if check.UndeclaredCount != maxChangeFiles+1 {
		t.Fatalf("undeclaredCount = %d, want %d", check.UndeclaredCount, maxChangeFiles+1)
	}
	if len(check.Undeclared) != maxChangeFiles {
		t.Fatalf("undeclared = %d entries, want the %d cap", len(check.Undeclared), maxChangeFiles)
	}
	// The paths sort by path, so the cap keeps the first hundred.
	if check.Undeclared[maxChangeFiles-1] != "f099.txt" {
		t.Fatalf("last undeclared = %q, want f099.txt", check.Undeclared[maxChangeFiles-1])
	}
}

func TestWritesSkipWorktreeTrackedRewriteUnavailable(t *testing.T) {
	// Regression for #78: setting skip-worktree before a tracked rewrite
	// makes the post-run index-backed Git diff hide the file. The controller
	// must not report a measured-zero manifest and checked-clean write verdict
	// for a file the worker actually rewrote and did not declare; metadata
	// drift makes the measurement unavailable instead.
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		cmd := exec.Command("git", "update-index", "--skip-worktree", "--", "file.txt")
		cmd.Dir = dir
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("set skip-worktree: %v\\n%s", err, output)
		}
		return os.WriteFile(filepath.Join(dir, "file.txt"), []byte("rewritten\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	if got, err := os.ReadFile(filepath.Join(dir, "file.txt")); err != nil || string(got) != "rewritten\n" {
		t.Fatalf("tracked file after run = %q, err %v; want the same-run rewrite", got, err)
	}
	changes := result.Changes
	if changes == nil || changes.Omitted != reasonMeasurementFail {
		t.Fatalf("changes = %#v, want the exact measurement-failed omission", changes)
	}
	if changes.Files != nil || changes.TotalFiles != 0 || changes.Truncated {
		t.Fatalf("changes = %#v, want no measured fields alongside the omission", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != reasonManifestUnavailable {
		t.Fatalf("writes = %#v, want the exact unavailable skip", writes)
	}
	if writes.UndeclaredCount != 0 || writes.Undeclared != nil || writes.Truncated {
		t.Fatalf("writes = %#v, want no verdict fields alongside the skip", writes)
	}
}

func TestWritesSameRunExcludeHidesUntrackedFileUnavailable(t *testing.T) {
	// Regression for #78: changing .git/info/exclude before creating an
	// untracked file makes the post-run exclude-standard listing hide it. The
	// controller must not report measured-zero and checked-clean for that
	// undeclared same-run file; metadata drift makes the measurement
	// unavailable instead.
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		exclude := filepath.Join(dir, ".git", "info", "exclude")
		file, err := os.OpenFile(exclude, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		if _, err := file.WriteString("\nhidden.txt\n"); err != nil {
			file.Close()
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "hidden.txt"), []byte("hidden\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	if _, err := os.Stat(filepath.Join(dir, "hidden.txt")); err != nil {
		t.Fatalf("untracked file after run: %v", err)
	}
	changes := result.Changes
	if changes == nil || changes.Omitted != reasonMeasurementFail {
		t.Fatalf("changes = %#v, want the exact measurement-failed omission", changes)
	}
	if changes.Files != nil || changes.TotalFiles != 0 || changes.Truncated {
		t.Fatalf("changes = %#v, want no measured fields alongside the omission", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != reasonManifestUnavailable {
		t.Fatalf("writes = %#v, want the exact unavailable skip", writes)
	}
	if writes.UndeclaredCount != 0 || writes.Undeclared != nil || writes.Truncated {
		t.Fatalf("writes = %#v, want no verdict fields alongside the skip", writes)
	}
}

func TestWritesDirtyBeforeSameSizeRewriteRestoredMtimeUndeclared(t *testing.T) {
	// Regression for #71, write-check side: an already-dirty tracked
	// file that the worker rewrites with different content of the same
	// size and a restored modification time used to drop out of the
	// manifest entirely — its stat stamp matched, so it was subtracted —
	// and the write check then reported checked-clean for a write that
	// was never declared. The content-identity stamp keeps the path in
	// the manifest, and the check must answer with an undeclared
	// verdict, never a skip and never silence.
	dir := newGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	info, err := os.Lstat(filepath.Join(dir, "file.txt"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	stampTime := info.ModTime()
	result := runWithWrites(t, mutate(func(dir string) error {
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("clean\n"), 0o644); err != nil {
			return err
		}
		return os.Chtimes(filepath.Join(dir, "file.txt"), stampTime, stampTime)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	changes := result.Changes
	if changes == nil || changes.Omitted != "" {
		t.Fatalf("changes = %#v, want a measured manifest", changes)
	}
	if changes.TotalFiles != 1 || len(changes.Files) != 1 {
		t.Fatalf("changes = %#v, want the rewritten path in the manifest", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict, not a skip", writes)
	}
	if writes.UndeclaredCount != 1 || len(writes.Undeclared) != 1 || writes.Undeclared[0] != "file.txt" || writes.Truncated {
		t.Fatalf("writes = %#v, want file.txt the single undeclared path", writes)
	}
}

func TestWritesDirtyBeforeUntrackedSameSizeRewriteRestoredMtimeUndeclared(t *testing.T) {
	// Regression for #132, write-check side: an already-dirty untracked
	// regular file that the worker rewrites with different content of
	// the same size and a restored modification time used to drop out
	// of the manifest entirely — its stat stamp matched, so it was
	// subtracted — and the write check then reported checked-clean for
	// a write that was never declared. The content-identity stamp now
	// covers the untracked file, so the path stays in the manifest and
	// the check must answer with an undeclared verdict, never a skip
	// and never silence.
	dir := newGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	info, err := os.Lstat(filepath.Join(dir, "stray.txt"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	stampTime := info.ModTime()
	result := runWithWrites(t, mutate(func(dir string) error {
		if err := os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("clean\n"), 0o644); err != nil {
			return err
		}
		return os.Chtimes(filepath.Join(dir, "stray.txt"), stampTime, stampTime)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	changes := result.Changes
	if changes == nil || changes.Omitted != "" {
		t.Fatalf("changes = %#v, want a measured manifest", changes)
	}
	if changes.TotalFiles != 1 || len(changes.Files) != 1 {
		t.Fatalf("changes = %#v, want the rewritten path in the manifest", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict, not a skip", writes)
	}
	if writes.UndeclaredCount != 1 || len(writes.Undeclared) != 1 || writes.Undeclared[0] != "stray.txt" || writes.Truncated {
		t.Fatalf("writes = %#v, want stray.txt the single undeclared path", writes)
	}
}

func TestWritesPreExistingSkipWorktreeUnavailable(t *testing.T) {
	// Regression for #78, declared-writes side of a pre-existing marker:
	// a skip-worktree entry already set when the run started hides any
	// rewrite of its file from the measurement with nothing for the
	// post-run drift check to catch. Even a run that changed nothing
	// must not report checked-clean under an index that cannot support
	// the claim: the manifest omits with measurement-failed and the
	// declared-writes check skips with the manifest-unavailable reason.
	dir := newGitRepo(t)
	runGit(t, dir, "update-index", "--skip-worktree", "--", "file.txt")
	result := runWithWrites(t, idle, dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	changes := result.Changes
	if changes == nil || changes.Omitted != reasonMeasurementFail {
		t.Fatalf("changes = %#v, want the exact measurement-failed omission", changes)
	}
	if changes.Files != nil || changes.TotalFiles != 0 || changes.Truncated {
		t.Fatalf("changes = %#v, want no measured fields alongside the omission", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != reasonManifestUnavailable {
		t.Fatalf("writes = %#v, want the exact unavailable skip", writes)
	}
	if writes.UndeclaredCount != 0 || writes.Undeclared != nil || writes.Truncated {
		t.Fatalf("writes = %#v, want no verdict fields alongside the skip", writes)
	}
}

func TestWritesPreExistingTrustCtimeFalseUnavailable(t *testing.T) {
	// Regression for #130, declared-writes side: core.trustctime=false
	// already set before the run lets git trust the stat cache over
	// content, so the post-run measurement cannot see a same-size
	// rewrite with a restored modification time at all — git itself
	// reports nothing. A run that changed nothing would otherwise
	// produce a confident zero and a checked-clean verdict the
	// repository's own trust setting cannot support; the manifest
	// omits with measurement-failed and the declared-writes check
	// skips.
	dir := newGitRepo(t)
	runGit(t, dir, "config", "core.trustctime", "false")
	result := runWithWrites(t, idle, dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	changes := result.Changes
	if changes == nil || changes.Omitted != reasonMeasurementFail {
		t.Fatalf("changes = %#v, want the exact measurement-failed omission", changes)
	}
	if changes.Files != nil || changes.TotalFiles != 0 || changes.Truncated {
		t.Fatalf("changes = %#v, want no measured fields alongside the omission", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != reasonManifestUnavailable {
		t.Fatalf("writes = %#v, want the exact unavailable skip", writes)
	}
	if writes.UndeclaredCount != 0 || writes.Undeclared != nil || writes.Truncated {
		t.Fatalf("writes = %#v, want no verdict fields alongside the skip", writes)
	}
}

func TestWritesSameRunFileModeValueFlipUnavailable(t *testing.T) {
	// Regression for #133, declared-writes side: a worker that flips
	// core.fileMode=false during the run changes the trust input the
	// post-run measurement runs under. Even a plainly visible write is
	// then measured under a setting that can hide mode-only siblings,
	// so the changed value makes the measurement unavailable rather
	// than a verdict the repository's own configuration no longer
	// supports.
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		cmd := exec.Command("git", "config", "core.fileMode", "false")
		cmd.Dir = dir
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("set fileMode: %v\n%s", err, output)
		}
		return os.WriteFile(filepath.Join(dir, "file.txt"), []byte("two\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	changes := result.Changes
	if changes == nil || changes.Omitted != reasonMeasurementFail {
		t.Fatalf("changes = %#v, want the exact measurement-failed omission", changes)
	}
	if changes.Files != nil || changes.TotalFiles != 0 || changes.Truncated {
		t.Fatalf("changes = %#v, want no measured fields alongside the omission", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != reasonManifestUnavailable {
		t.Fatalf("writes = %#v, want the exact unavailable skip", writes)
	}
	if writes.UndeclaredCount != 0 || writes.Undeclared != nil || writes.Truncated {
		t.Fatalf("writes = %#v, want no verdict fields alongside the skip", writes)
	}
}

func TestWritesSameRunExcludesFileValueRedirectUnavailable(t *testing.T) {
	// Regression for #78, core.excludesFile side: the exclude-standard
	// listing honours the effective core.excludesFile, so redirecting
	// that value during the run can hide untracked paths the run wrote
	// behind rules the pre-run snapshot never saw. The effective value
	// is a recorded trust input, and a value that moved makes the
	// measurement unavailable rather than a confident clean.
	dir := newGitRepo(t)
	first := filepath.Join(dir, ".git", "excludes-a")
	second := filepath.Join(dir, ".git", "excludes-b")
	if err := os.WriteFile(first, []byte("hidden.txt\n"), 0o644); err != nil {
		t.Fatalf("write excludes-a: %v", err)
	}
	if err := os.WriteFile(second, []byte("hidden.txt\n"), 0o644); err != nil {
		t.Fatalf("write excludes-b: %v", err)
	}
	runGit(t, dir, "config", "core.excludesFile", first)
	result := runWithWrites(t, mutate(func(dir string) error {
		cmd := exec.Command("git", "config", "core.excludesFile", second)
		cmd.Dir = dir
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("redirect excludesFile: %v\n%s", err, output)
		}
		return os.WriteFile(filepath.Join(dir, "hidden.txt"), []byte("hidden\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	if _, err := os.Stat(filepath.Join(dir, "hidden.txt")); err != nil {
		t.Fatalf("untracked file after run: %v", err)
	}
	changes := result.Changes
	if changes == nil || changes.Omitted != reasonMeasurementFail {
		t.Fatalf("changes = %#v, want the exact measurement-failed omission", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != reasonManifestUnavailable {
		t.Fatalf("writes = %#v, want the exact unavailable skip", writes)
	}
	if writes.UndeclaredCount != 0 || writes.Undeclared != nil || writes.Truncated {
		t.Fatalf("writes = %#v, want no verdict fields alongside the skip", writes)
	}
}

func TestWritesSameRunExcludesFileTargetModifiedUnavailable(t *testing.T) {
	// Regression for #78, core.excludesFile file side: a worker that
	// appends a rule to the file the effective core.excludesFile names
	// changes the ignore-rule input in place — the value is untouched,
	// so only the file's stamp can see the move. The stamped file is a
	// recorded trust input, and drift makes the measurement unavailable
	// rather than a confident clean.
	dir := newGitRepo(t)
	excludes := filepath.Join(dir, ".git", "test-excludes")
	if err := os.WriteFile(excludes, []byte("# empty\n"), 0o644); err != nil {
		t.Fatalf("write excludes: %v", err)
	}
	runGit(t, dir, "config", "core.excludesFile", excludes)
	result := runWithWrites(t, mutate(func(dir string) error {
		file, err := os.OpenFile(excludes, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		if _, err := file.WriteString("hidden.txt\n"); err != nil {
			file.Close()
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "hidden.txt"), []byte("hidden\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	if _, err := os.Stat(filepath.Join(dir, "hidden.txt")); err != nil {
		t.Fatalf("untracked file after run: %v", err)
	}
	changes := result.Changes
	if changes == nil || changes.Omitted != reasonMeasurementFail {
		t.Fatalf("changes = %#v, want the exact measurement-failed omission", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != reasonManifestUnavailable {
		t.Fatalf("writes = %#v, want the exact unavailable skip", writes)
	}
	if writes.UndeclaredCount != 0 || writes.Undeclared != nil || writes.Truncated {
		t.Fatalf("writes = %#v, want no verdict fields alongside the skip", writes)
	}
}

func TestWritesSameRunExcludeSameSizeRestoredMtimeUnavailable(t *testing.T) {
	// Regression for #390: a worker that rewrites .git/info/exclude with a
	// same-size rule and restores the modification time still moves the
	// status-change time, which no process can set back. The stamp must
	// catch that rewrite and make the measurement unavailable instead of a
	// wrong clean that hides the untracked file the new rule covers.
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("status-change time stamp only on darwin and linux")
	}
	dir := newGitRepo(t)
	exclude := filepath.Join(dir, ".git", "info", "exclude")
	if err := os.WriteFile(exclude, []byte("aaaaaa.tmp\n"), 0o644); err != nil {
		t.Fatalf("write exclude: %v", err)
	}
	result := runWithWrites(t, mutate(func(dir string) error {
		path := filepath.Join(dir, ".git", "info", "exclude")
		before, err := os.Stat(path)
		if err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte("hidden.txt\n"), 0o644); err != nil {
			return err
		}
		if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
			return err
		}
		after, err := os.Stat(path)
		if err != nil {
			return err
		}
		if after.Size() != before.Size() || !after.ModTime().Equal(before.ModTime()) {
			return fmt.Errorf("size or mtime not restored: %v -> %v", before, after)
		}
		return os.WriteFile(filepath.Join(dir, "hidden.txt"), []byte("hidden\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	if _, err := os.Stat(filepath.Join(dir, "hidden.txt")); err != nil {
		t.Fatalf("untracked file after run: %v", err)
	}
	changes := result.Changes
	if changes == nil || changes.Omitted != reasonMeasurementFail {
		t.Fatalf("changes = %#v, want the exact measurement-failed omission", changes)
	}
	if changes.Files != nil || changes.TotalFiles != 0 || changes.Truncated {
		t.Fatalf("changes = %#v, want no measured fields alongside the omission", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != reasonManifestUnavailable {
		t.Fatalf("writes = %#v, want the exact unavailable skip", writes)
	}
	if writes.UndeclaredCount != 0 || writes.Undeclared != nil || writes.Truncated {
		t.Fatalf("writes = %#v, want no verdict fields alongside the skip", writes)
	}
}

func TestWritesSameRunTrackedGitignoreAppendHidesUntrackedFileUnavailable(t *testing.T) {
	// Regression for the spec-review gap on #78, declared-writes side: a
	// worker that appends an ignore rule to a tracked .gitignore and then
	// creates an untracked file the new rule matches hides the payload
	// from the post-run exclude-standard listing while the tracked diff
	// reports only the .gitignore edit. The in-tree rule file moved
	// during the run, so the manifest omits with measurement-failed and
	// the declared-writes check skips with the manifest-unavailable
	// reason instead of a verdict the incomplete manifest cannot
	// support.
	dir := newGitRepo(t)
	sub := filepath.Join(dir, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	if err := os.WriteFile(filepath.Join(sub, ".gitignore"), []byte("# base rules\n"), 0o644); err != nil {
		t.Fatalf("write .gitignore: %v", err)
	}
	gitCommit(t, dir)
	result := runWithWrites(t, mutate(func(dir string) error {
		rule := filepath.Join(dir, "sub", ".gitignore")
		file, err := os.OpenFile(rule, os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		if _, err := file.WriteString("\n*.tmp\n"); err != nil {
			file.Close()
			return err
		}
		if err := file.Close(); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "sub", "payload.tmp"), []byte("hidden\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	if _, err := os.Stat(filepath.Join(dir, "sub", "payload.tmp")); err != nil {
		t.Fatalf("untracked file after run: %v", err)
	}
	changes := result.Changes
	if changes == nil || changes.Omitted != reasonMeasurementFail {
		t.Fatalf("changes = %#v, want the exact measurement-failed omission", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != reasonManifestUnavailable {
		t.Fatalf("writes = %#v, want the exact unavailable skip", writes)
	}
	if writes.UndeclaredCount != 0 || writes.Undeclared != nil || writes.Truncated {
		t.Fatalf("writes = %#v, want no verdict fields alongside the skip", writes)
	}
}

func TestWritesSameRunNewSelfIgnoredGitignoreHidesUntrackedFileUnavailable(t *testing.T) {
	// Regression for the spec-review gap on #78, declared-writes side of
	// the self-ignored shape: a worker that creates a .gitignore whose
	// first rule ignores the file itself and whose next rule hides a
	// payload leaves both invisible to the exclude-standard listing. The
	// newly created rule file is trust-input drift, so the manifest
	// omits with measurement-failed and the declared-writes check skips
	// rather than reporting a checked-clean verdict for a payload it
	// cannot see.
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "sub", ".gitignore"), []byte(".gitignore\npayload.dat\n"), 0o644); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "sub", "payload.dat"), []byte("hidden\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	if !gitignoredPayloadHidden(t, dir, "sub/.gitignore") || !gitignoredPayloadHidden(t, dir, "sub/payload.dat") {
		t.Skipf("git does not support the self-ignored .gitignore shape")
	}
	changes := result.Changes
	if changes == nil || changes.Omitted != reasonMeasurementFail {
		t.Fatalf("changes = %#v, want the exact measurement-failed omission", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != reasonManifestUnavailable {
		t.Fatalf("writes = %#v, want the exact unavailable skip", writes)
	}
	if writes.UndeclaredCount != 0 || writes.Undeclared != nil || writes.Truncated {
		t.Fatalf("writes = %#v, want no verdict fields alongside the skip", writes)
	}
}

func TestWritesIgnoredUntrackedPathOutsideManifest(t *testing.T) {
	// The untracked pass (git ls-files --others --exclude-standard)
	// honours ignore rules, so an ignored path a worker wrote is outside
	// the manifest: it appears in no file entry and counts toward
	// nothing, and the write check — which compares against the
	// manifest — cannot see it either. A run that wrote only such a path
	// reports a clean verdict even though the path was never declared:
	// the documented false-clean, pinned so a future change to the
	// untracked pass cannot make it silently different.
	dir := newGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("ignored.txt\n"), 0o644); err != nil {
		t.Fatalf("write .gitignore: %v", err)
	}
	gitCommit(t, dir)
	result := runWithWrites(t, mutate(func(dir string) error {
		return os.WriteFile(filepath.Join(dir, "ignored.txt"), []byte("hidden\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	changes := result.Changes
	if changes == nil || changes.Omitted != "" {
		t.Fatalf("changes = %#v, want a measured manifest", changes)
	}
	if changes.TotalFiles != 0 || len(changes.Files) != 0 || changes.Truncated {
		t.Fatalf("changes = %#v, want measured-zero: the ignored path is outside the manifest", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	if writes.UndeclaredCount != 0 || len(writes.Undeclared) != 0 || writes.Truncated {
		t.Fatalf("writes = %#v, want checked-clean: the ignored path was never declared and never seen", writes)
	}
}

func TestWritesTrackedPathMatchedByIgnoreRuleStillChecked(t *testing.T) {
	// Ignore rules do not apply to files git already tracks: the tracked
	// pass (git diff against the before-state HEAD) lists every tracked
	// change regardless of a matching rule, so a tracked path a rule
	// matches is still measured and still checked. Modified and
	// undeclared, it appears in the manifest and counts as undeclared.
	dir := newGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("file.txt\n"), 0o644); err != nil {
		t.Fatalf("write .gitignore: %v", err)
	}
	gitCommit(t, dir)
	result := runWithWrites(t, mutate(func(dir string) error {
		return os.WriteFile(filepath.Join(dir, "file.txt"), []byte("two\n"), 0o644)
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	changes := result.Changes
	if changes == nil || changes.Omitted != "" {
		t.Fatalf("changes = %#v, want a measured manifest", changes)
	}
	var found bool
	for _, file := range changes.Files {
		if file.Path == "file.txt" {
			found = true
			if file.Status != "modified" || file.Added != 1 || file.Deleted != 1 {
				t.Fatalf("file = %#v, want file.txt modified +1/-1", file)
			}
		}
	}
	if !found {
		t.Fatalf("file.txt missing from the manifest despite being tracked and matched by an ignore rule")
	}
	if changes.TotalFiles != 1 {
		t.Fatalf("totalFiles = %d, want 1", changes.TotalFiles)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	if writes.UndeclaredCount != 1 || len(writes.Undeclared) != 1 || writes.Undeclared[0] != "file.txt" || writes.Truncated {
		t.Fatalf("writes = %#v, want exactly file.txt undeclared", writes)
	}
}

func TestWritesDeletedTrackedFileUndeclared(t *testing.T) {
	// Deleting a file is writing to the workspace: a run that removed a
	// tracked file it never declared must be told, with the deletion
	// recorded in the manifest and the path reported undeclared.
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		return os.Remove(filepath.Join(dir, "file.txt"))
	}),

		dir, []string{"a"}, [][]string{declaredPaths("declared.txt")})
	changes := result.Changes
	if changes == nil || changes.Omitted != "" || len(changes.Files) != 1 || changes.Files[0].Status != "deleted" {
		t.Fatalf("changes = %#v, want file.txt deleted in the manifest", changes)
	}
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	if writes.UndeclaredCount != 1 || len(writes.Undeclared) != 1 || writes.Undeclared[0] != "file.txt" || writes.Truncated {
		t.Fatalf("writes = %#v, want exactly file.txt undeclared", writes)
	}
}

func TestWritesDeletedTrackedFileDeclaredClean(t *testing.T) {
	// A caller who declared the deleted file gets a clean verdict: the
	// manifest gives a deletion the deleted status and checkWrites
	// compares its path like any other.
	dir := newGitRepo(t)
	result := runWithWrites(t, mutate(func(dir string) error {
		return os.Remove(filepath.Join(dir, "file.txt"))
	}),

		dir, []string{"a"}, [][]string{declaredPaths("file.txt")})
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	if writes.UndeclaredCount != 0 || len(writes.Undeclared) != 0 || writes.Truncated {
		t.Fatalf("writes = %#v, want checked-clean for the declared deletion", writes)
	}
}

func TestWritesTwoTasksPoolDeclaredPathsClean(t *testing.T) {
	// checkWrites pools every task's declared paths into one set: two
	// tasks declaring disjoint paths, each writing beneath its own
	// declaration, come back clean because the pooled set covers every
	// changed path.
	dir := newGitRepo(t)
	result := runWithWrites(t, byTask(map[int]func(dir string) error{
		1: func(dir string) error {
			if err := os.MkdirAll(filepath.Join(dir, "src", "a"), 0o755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, "src", "a", "a.txt"), []byte("a\n"), 0o644)
		},
		2: func(dir string) error {
			if err := os.MkdirAll(filepath.Join(dir, "src", "b"), 0o755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, "src", "b", "b.txt"), []byte("b\n"), 0o644)
		},
	}), dir, []string{"a", "b"}, [][]string{declaredPaths("src/a"), declaredPaths("src/b")})
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	if writes.UndeclaredCount != 0 || len(writes.Undeclared) != 0 || writes.Truncated {
		t.Fatalf("writes = %#v, want checked-clean: both declarations pooled cover every changed path", writes)
	}
}

func TestWritesTwoTasksPoolReportsStrayPathOnce(t *testing.T) {
	// A path outside both declarations is reported once, not once per
	// task: the undeclared set belongs to the run, and pooling is the
	// code that makes that true.
	dir := newGitRepo(t)
	result := runWithWrites(t, byTask(map[int]func(dir string) error{
		1: func(dir string) error {
			if err := os.MkdirAll(filepath.Join(dir, "src", "a"), 0o755); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, "src", "a", "a.txt"), []byte("a\n"), 0o644)
		},
		2: func(dir string) error {
			if err := os.MkdirAll(filepath.Join(dir, "src", "b"), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, "src", "b", "b.txt"), []byte("b\n"), 0o644); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, "src", "stray.txt"), []byte("stray\n"), 0o644)
		},
	}), dir, []string{"a", "b"}, [][]string{declaredPaths("src/a"), declaredPaths("src/b")})
	writes := result.Writes
	if writes == nil || writes.Skipped != "" {
		t.Fatalf("writes = %#v, want a verdict", writes)
	}
	if writes.UndeclaredCount != 1 || len(writes.Undeclared) != 1 || writes.Undeclared[0] != "src/stray.txt" || writes.Truncated {
		t.Fatalf("writes = %#v, want src/stray.txt reported exactly once", writes)
	}
}

func TestFileStampEqualUnchangedIdentity(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	base := fileStamp{size: 10, modTime: now, exec: true, hashed: true, contentHash: sha256.Sum256([]byte("hello")), dir: false, gitMarker: false, descendants: []string{"a", "b"}}
	copy := base
	if !fileStampEqual(base, copy) {
		t.Fatalf("identical stamps must be equal")
	}
	// descendants nil vs nil equal, nil vs empty not equal (collapsed vs tracked empty).
	nilDesc := fileStamp{size: 1, modTime: now, descendants: nil}
	emptyDesc := fileStamp{size: 1, modTime: now, descendants: []string{}}
	if fileStampEqual(nilDesc, emptyDesc) {
		t.Fatalf("nil vs empty descendants must not be equal")
	}
}

func TestFileStampEqualDifferences(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	base := fileStamp{size: 10, modTime: now, exec: false, hashed: true, contentHash: sha256.Sum256([]byte("content-a")), gitMarker: false, dir: false, descendants: []string{"x"}}
	tests := []struct {
		name string
		mut  func(fileStamp) fileStamp
	}{
		{name: "content hash", mut: func(s fileStamp) fileStamp { s.contentHash = sha256.Sum256([]byte("content-b")); return s }},
		{name: "executable bit", mut: func(s fileStamp) fileStamp { s.exec = true; return s }},
		{name: "entry kind absent", mut: func(s fileStamp) fileStamp { s.absent = true; return s }},
		{name: "entry kind dir", mut: func(s fileStamp) fileStamp { s.dir = true; return s }},
		{name: "entry kind symlink", mut: func(s fileStamp) fileStamp { s.kind = os.ModeSymlink; return s }},
		{name: "gitMarker", mut: func(s fileStamp) fileStamp { s.gitMarker = true; return s }},
		{name: "descendants", mut: func(s fileStamp) fileStamp { s.descendants = []string{"y"}; return s }},
		{name: "hashed flag", mut: func(s fileStamp) fileStamp { s.hashed = false; return s }},
		{name: "modTime", mut: func(s fileStamp) fileStamp { s.modTime = now.Add(time.Second); return s }},
		{name: "size", mut: func(s fileStamp) fileStamp { s.size = 99; return s }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			other := tc.mut(base)
			if fileStampEqual(base, other) {
				t.Fatalf("stamps differing by %s must not be equal", tc.name)
			}
			if fileStampEqual(other, base) {
				t.Fatalf("equality must be symmetric for %s", tc.name)
			}
		})
	}
}

func TestDiffProjectedStampsErasedAppearedAndChanged(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	a := fileStamp{size: 1, modTime: now}
	b := fileStamp{size: 2, modTime: now}
	bChanged := fileStamp{size: 99, modTime: now}
	// Erased: present in settled, absent in final.
	diff := diffStamps(map[string]fileStamp{"a": a}, map[string]fileStamp{})
	if len(diff) != 1 || diff[0] != "a" {
		t.Fatalf("erased diff = %v, want [a]", diff)
	}
	// Newly appeared: absent in settled, present in final.
	diff = diffStamps(map[string]fileStamp{}, map[string]fileStamp{"b": b})
	if len(diff) != 1 || diff[0] != "b" {
		t.Fatalf("appeared diff = %v, want [b]", diff)
	}
	// Unchanged identity: no diff.
	diff = diffStamps(map[string]fileStamp{"a": a}, map[string]fileStamp{"a": a})
	if len(diff) != 0 {
		t.Fatalf("unchanged diff = %v, want empty", diff)
	}
	// Content/exec/any field change produces diff.
	diff = diffStamps(map[string]fileStamp{"b": b}, map[string]fileStamp{"b": bChanged})
	if len(diff) != 1 || diff[0] != "b" {
		t.Fatalf("changed diff = %v, want [b]", diff)
	}
	// Sorted output.
	diff = diffStamps(map[string]fileStamp{"z": a, "a": a}, map[string]fileStamp{})
	if len(diff) != 2 || diff[0] != "a" || diff[1] != "z" {
		t.Fatalf("sorted diff = %v, want [a z]", diff)
	}
}

func TestWriteCheckReportsStraysWithAndWithoutAManifest(t *testing.T) {
	claims := [][]string{{"a"}}
	measured := &Changes{allPaths: []string{"z", "a", "b"}}
	got := checkWrites(measured, claims, "", []string{"c", "b", "a"})
	if !slices.Equal(got.Undeclared, []string{"a", "b", "c", "z"}) || got.UndeclaredCount != 4 || got.Truncated {
		t.Fatalf("check = %#v, want [a b c z]", got)
	}
	got = checkWrites(OmittedMeasurementFailed(), claims, "", nil)
	if got.Skipped != reasonManifestUnavailable || got.UndeclaredCount != 0 || got.Undeclared != nil || got.Truncated {
		t.Fatalf("check without a manifest = %#v, want a skip", got)
	}
	got = checkWrites(OmittedMeasurementFailed(), claims, "", []string{"z", "a", "a"})
	if got.Skipped != "" || !slices.Equal(got.Undeclared, []string{"a", "z"}) || got.UndeclaredCount != 2 {
		t.Fatalf("check without a manifest = %#v, want the strays [a z]", got)
	}
}

func TestClaimedByKeepsDeclaredPathsOfOneTask(t *testing.T) {
	stamps := map[string]fileStamp{
		"src/a/b.go": {size: 1},
		"src/ab.go":  {size: 2},
		"src/a":      {size: 3, dir: true},
		"other.txt":  {size: 4},
	}
	baseline := &Baseline{tasks: []taskClaim{{paths: []string{"src/a/b.go"}}, {paths: []string{"src/a"}}, {}}}
	for task, want := range [][]string{{"src/a/b.go"}, {"src/a", "src/a/b.go"}, {}} {
		got := slices.Sorted(maps.Keys(baseline.claimedBy(task, stamps)))
		if !slices.Equal(got, want) {
			t.Fatalf("task %d claims %v, want %v", task+1, got, want)
		}
	}
}

func TestClaimedByReanchorsFromASubdirectory(t *testing.T) {
	root := t.TempDir()
	workspace := filepath.Join(root, "sub")
	if err := os.MkdirAll(workspace, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}
	stamps := map[string]fileStamp{"sub/file.txt": {size: 1}, "file.txt": {size: 2}}
	baseline := &Baseline{root: root, workspace: workspace, tasks: []taskClaim{{paths: []string{"file.txt"}}}}
	got := slices.Sorted(maps.Keys(baseline.claimedBy(0, stamps)))
	if !slices.Equal(got, []string{"sub/file.txt"}) {
		t.Fatalf("claimed = %v, want only sub/file.txt", got)
	}
}

// Task A declares and writes the target. Task B declares nothing and acts
// after A settled. Committing the unchanged file does not move it, and
// rewriting it before the commit does.
func TestCommitDoesNotChangeSettledOutput(t *testing.T) {
	cases := []struct {
		name           string
		target         string
		tamper         bool
		commit         bool
		wantUndeclared []string
	}{
		{name: "none", target: "file.txt"},
		{name: "commit", target: "file.txt", commit: true},
		{name: "edit-commit", target: "file.txt", tamper: true, commit: true, wantUndeclared: []string{"file.txt"}},
		{name: "untracked-commit", target: "new.txt", commit: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := newGitRepo(t)
			report := runWithWrites(t, byTask(map[int]func(string) error{
				1: func(dir string) error {
					return os.WriteFile(filepath.Join(dir, tc.target), []byte("edited\n"), 0o644)
				},
				2: func(dir string) error {
					if tc.tamper {
						if err := os.WriteFile(filepath.Join(dir, tc.target), []byte("tampered\n"), 0o644); err != nil {
							return err
						}
					}
					if tc.commit {
						runGit(t, dir, "add", tc.target)
						runGit(t, dir, "commit", "-qm", "save")
					}
					return nil
				},
			}), dir, []string{"a", "b"}, [][]string{declaredPaths(tc.target), declaredPaths()})
			writes := report.Writes
			if writes == nil || writes.Skipped != "" {
				t.Fatalf("writes = %#v, want a verdict", writes)
			}
			if writes.UndeclaredCount != len(tc.wantUndeclared) || !slices.Equal(writes.Undeclared, tc.wantUndeclared) {
				t.Fatalf("undeclared = %v (%d), want %v", writes.Undeclared, writes.UndeclaredCount, tc.wantUndeclared)
			}
		})
	}
}
