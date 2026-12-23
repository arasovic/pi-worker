package gitchange

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInspectNotARepositoryReturnsNil(t *testing.T) {
	state, err := Inspect(context.Background(), t.TempDir())
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if state != nil {
		t.Fatalf("state = %#v, want nil outside a git work tree", state)
	}
}

func TestInspectCleanRepository(t *testing.T) {
	dir := newGitRepo(t)
	state, err := Inspect(context.Background(), dir)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if state == nil {
		t.Fatalf("inspect returned nil inside a git work tree")
	}
	if want := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD")); state.Head != want {
		t.Fatalf("head = %q, want %q", state.Head, want)
	}
	if want := strings.TrimSpace(runGit(t, dir, "rev-parse", "--abbrev-ref", "HEAD")); state.Branch != want || state.Branch == "" {
		t.Fatalf("branch = %q, want %q", state.Branch, want)
	}
	if state.Dirty {
		t.Fatalf("clean repository reported dirty")
	}
	if state.Stashes != 0 {
		t.Fatalf("stashes = %d, want 0", state.Stashes)
	}
}

func TestInspectDirtyWorkingTree(t *testing.T) {
	dir := newGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	state, err := Inspect(context.Background(), dir)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if state == nil || !state.Dirty {
		t.Fatalf("modified working tree not reported dirty: %#v", state)
	}
}

func TestInspectUnbornBranchLeavesHeadEmpty(t *testing.T) {
	dir := t.TempDir()
	isolateGitConfig(t)
	runGit(t, dir, "init", "-q")
	state, err := Inspect(context.Background(), dir)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if state == nil {
		t.Fatalf("inspect returned nil inside a git work tree")
	}
	if state.Head != "" {
		t.Fatalf("head = %q, want empty on an unborn branch", state.Head)
	}
	// An unborn branch never reports HEAD as a branch name; newer git
	// versions leave Branch empty too, older ones report the default
	// branch name.
	if state.Branch == "HEAD" {
		t.Fatalf("branch = %q, want empty (HEAD is unborn)", state.Branch)
	}
	if state.Dirty {
		t.Fatalf("empty unborn repository reported dirty")
	}
	if state.Stashes != 0 {
		t.Fatalf("stashes = %d, want 0", state.Stashes)
	}
}

func TestInspectDetachedHEADLeavesBranchEmpty(t *testing.T) {
	dir := newGitRepo(t)
	head := strings.TrimSpace(runGit(t, dir, "rev-parse", "HEAD"))
	runGit(t, dir, "checkout", "-q", "--detach", head)
	state, err := Inspect(context.Background(), dir)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if state == nil {
		t.Fatalf("inspect returned nil inside a git work tree")
	}
	if state.Head != head {
		t.Fatalf("head = %q, want %q", state.Head, head)
	}
	if state.Branch != "" {
		t.Fatalf("branch = %q, want empty when detached", state.Branch)
	}
}

func TestInspectCountsStashEntries(t *testing.T) {
	dir := newGitRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	runGit(t, dir, "stash", "push", "-q", "-m", "probe")
	state, err := Inspect(context.Background(), dir)
	if err != nil {
		t.Fatalf("inspect: %v", err)
	}
	if state == nil || state.Stashes != 1 {
		t.Fatalf("stashes = %#v, want 1 after one stash push", state)
	}
	if len(state.StashEntries) != 1 {
		t.Fatalf("stash entries = %#v, want one \"<sha> <subject>\" entry", state.StashEntries)
	}
	sha, subject, found := strings.Cut(state.StashEntries[0], " ")
	if !found || len(sha) != 40 || subject == "" {
		t.Fatalf("stash entry = %q, want \"<40-char sha> <subject>\"", state.StashEntries[0])
	}
	runGit(t, dir, "stash", "drop", "-q")
	state, err = Inspect(context.Background(), dir)
	if err != nil {
		t.Fatalf("inspect after drop: %v", err)
	}
	if state == nil || state.Stashes != 0 {
		t.Fatalf("stashes = %#v, want 0 after a stash drop", state)
	}
	if len(state.StashEntries) != 0 {
		t.Fatalf("stash entries = %#v, want none after a stash drop", state.StashEntries)
	}
}

func TestNonEmptyLinesHandlesLineOverScannerLimit(t *testing.T) {
	// Regression for #451: bufio.Scanner's default 64 KiB token limit
	// stopped the scan at the first oversized line and ignored the error,
	// so a stash subject longer than that emptied the entire list. The
	// split-based walk must return the long line and every line after it,
	// in order.
	long := strings.Repeat("a", 70000)
	got := nonEmptyLines(long + "\nshort\n")
	if len(got) != 2 {
		t.Fatalf("nonEmptyLines returned %d entries, want 2", len(got))
	}
	if got[0] != long || got[1] != "short" {
		t.Fatalf("nonEmptyLines entries out of order or truncated (first len %d, second %q)", len(got[0]), got[1])
	}
}

// stashPush modifies the tracked file and pushes one stash entry,
// returning its "<sha> <subject>" identity as git stash list prints it.
func stashPush(t *testing.T, dir, content string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte(content), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	runGit(t, dir, "stash", "push", "-q")
	return stashList(t, dir)[0]
}

// stashList returns the current stash entries in git's order (newest
// first) as "<sha> <subject>" lines.
func stashList(t *testing.T, dir string) []string {
	t.Helper()
	output := runGit(t, dir, "stash", "list", "--format=%H %gs")
	var lines []string
	for _, line := range strings.Split(output, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines
}

func TestGitReportsBalancedStashDropAndPush(t *testing.T) {
	// A run that drops one entry and pushes another leaves the count
	// unchanged; the count comparison this feature used to make reported
	// nothing while an unrelated entry was gone for good. The identity
	// comparison must report both moves.
	dir := newGitRepo(t)
	beforeEntry := stashPush(t, dir, "modified one\n")
	worker := mutate(func(dir string) error {
		drop := exec.Command("git", "stash", "drop", "-q")
		drop.Dir = dir
		if err := drop.Run(); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("balanced\n"), 0o644); err != nil {
			return err
		}
		push := exec.Command("git", "stash", "push", "-q")
		push.Dir = dir
		return push.Run()
	})

	result := runWithChanges(t, worker, dir)
	if result.Git == nil {
		t.Fatalf("balanced stash drop and push carried no git change")
	}
	if result.Git.Before.Stashes != 1 || result.Git.After.Stashes != 1 {
		t.Fatalf("stash counts = %d -> %d, want 1 -> 1", result.Git.Before.Stashes, result.Git.After.Stashes)
	}
	if result.Git.Stash == nil {
		t.Fatalf("balanced stash drop and push carried no stash diff")
	}
	if len(result.Git.Stash.Removed) != 1 || result.Git.Stash.Removed[0] != beforeEntry {
		t.Fatalf("stash removed = %#v, want [%q]", result.Git.Stash.Removed, beforeEntry)
	}
	afterEntries := stashList(t, dir)
	if len(afterEntries) != 1 || len(result.Git.Stash.Added) != 1 || result.Git.Stash.Added[0] != afterEntries[0] {
		t.Fatalf("stash added = %#v, want [%q]", result.Git.Stash.Added, afterEntries[0])
	}
}

func TestGitStashIndexShiftIsNotAChange(t *testing.T) {
	// Dropping stash@{0} of two entries leaves the surviving entry's sha
	// unchanged; only the stash@{N} index shifts, which must not be a
	// change. The dropped entry must be the one removal.
	dir := newGitRepo(t)
	first := stashPush(t, dir, "modified one\n")
	second := stashPush(t, dir, "modified two\n")
	worker := mutate(func(dir string) error {
		drop := exec.Command("git", "stash", "drop", "-q")
		drop.Dir = dir
		return drop.Run()
	})

	result := runWithChanges(t, worker, dir)
	if result.Git == nil || result.Git.Stash == nil {
		t.Fatalf("stash drop carried no git change: %#v", result.Git)
	}
	if len(result.Git.Stash.Removed) != 1 || result.Git.Stash.Removed[0] != second {
		t.Fatalf("stash removed = %#v, want [%q]", result.Git.Stash.Removed, second)
	}
	if len(result.Git.Stash.Added) != 0 {
		t.Fatalf("stash added = %#v, want none", result.Git.Stash.Added)
	}
	afterEntries := stashList(t, dir)
	if len(afterEntries) != 1 || afterEntries[0] != first {
		t.Fatalf("surviving entry = %#v, want [%q]", afterEntries, first)
	}
	for _, entry := range append(append([]string(nil), result.Git.Stash.Added...), result.Git.Stash.Removed...) {
		if entry == first {
			t.Fatalf("surviving entry %q reported as a change", entry)
		}
	}
}

func TestGitStashIdenticalSubjectsDistinguished(t *testing.T) {
	// Two stashes taken from the same commit have byte-identical
	// subjects; only the sha distinguishes them. A run that drops one
	// must report exactly one removal, which fails if identity is the
	// subject alone.
	dir := newGitRepo(t)
	first := stashPush(t, dir, "modified one\n")
	second := stashPush(t, dir, "modified two\n")
	_, firstSubject, _ := strings.Cut(first, " ")
	_, secondSubject, _ := strings.Cut(second, " ")
	if firstSubject != secondSubject || first == second {
		t.Fatalf("test setup: entries %q and %q must share a subject but differ in sha", first, second)
	}
	worker := mutate(func(dir string) error {
		drop := exec.Command("git", "stash", "drop", "-q")
		drop.Dir = dir
		return drop.Run()
	})

	result := runWithChanges(t, worker, dir)
	if result.Git == nil || result.Git.Stash == nil {
		t.Fatalf("stash drop carried no git change: %#v", result.Git)
	}
	if len(result.Git.Stash.Removed) != 1 || result.Git.Stash.Removed[0] != second {
		t.Fatalf("stash removed = %#v, want exactly [%q]", result.Git.Stash.Removed, second)
	}
	if len(result.Git.Stash.Added) != 0 {
		t.Fatalf("stash added = %#v, want none", result.Git.Stash.Added)
	}
}

func TestGitNilWhenStashUntouchedOrDirtyOnly(t *testing.T) {
	t.Run("untouched stash", func(t *testing.T) {
		dir := newGitRepo(t)
		stashPush(t, dir, "modified one\n")
		result := runWithChanges(t, idle, dir)
		if result.Git != nil {
			t.Fatalf("untouched stash carried git change: %#v", result.Git)
		}
	})
	t.Run("dirty only", func(t *testing.T) {
		dir := newGitRepo(t)
		worker := mutate(func(dir string) error {
			return os.WriteFile(filepath.Join(dir, "file.txt"), []byte("dirty\n"), 0o644)
		})

		result := runWithChanges(t, worker, dir)
		if result.Git != nil {
			t.Fatalf("dirty-only difference carried git change: %#v", result.Git)
		}
	})
}

func TestDiffStateReportsOnlyMoves(t *testing.T) {
	stash := []string{"e3a12fa54f8deacc23254771d8235abc1b5d9497 WIP on main: 4ae275a init"}
	for _, test := range []struct {
		name          string
		before, after State
		moved         bool
	}{
		{name: "head", before: State{Head: "old", Branch: "main"}, after: State{Head: "new", Branch: "main"}, moved: true},
		{name: "branch", before: State{Head: "same", Branch: "main"}, after: State{Head: "same", Branch: "feature"}, moved: true},
		{name: "stash", before: State{Head: "same", Stashes: 1, StashEntries: stash}, after: State{Head: "same"}, moved: true},
		{name: "dirty only", before: State{Head: "same"}, after: State{Head: "same", Dirty: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			change := diffState(&test.before, &test.after)
			if (change != nil) != test.moved {
				t.Fatalf("change = %#v, want moved = %v", change, test.moved)
			}
			if change != nil && (change.Before.Head != test.before.Head || change.After.Head != test.after.Head || change.After.Branch != test.after.Branch) {
				t.Fatalf("change = %#v, want before %#v after %#v", change, test.before, test.after)
			}
		})
	}
}

func TestReportOutsideAWorkTreeHasNoGitChange(t *testing.T) {
	report := runWithChanges(t, idle, t.TempDir())
	if report.Git != nil {
		t.Fatalf("git = %#v, want nil outside a work tree", report.Git)
	}
}

// corruptIndex makes git status fail while the work tree check still passes.
func corruptIndex(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, ".git", "index"), []byte("not an index"), 0o644); err != nil {
		t.Fatalf("corrupt index: %v", err)
	}
}

func TestFailedInspectionBeforeTheRunReportsNoGitChange(t *testing.T) {
	dir := newGitRepo(t)
	corruptIndex(t, dir)
	report := runWithChanges(t, mutate(func(dir string) error {
		return os.Remove(filepath.Join(dir, ".git", "index"))
	}), dir)
	if report.Git != nil {
		t.Fatalf("git = %#v, want nil when the first inspection failed", report.Git)
	}
	if report.Changes.Omitted != reasonMeasurementFail || report.Changes.Files != nil {
		t.Fatalf("changes = %#v, want the measurement-failed omission", report.Changes)
	}
}

func TestFailedInspectionAfterTheRunReportsNoGitChange(t *testing.T) {
	dir := newGitRepo(t)
	report := runWithChanges(t, mutate(func(dir string) error {
		stashPush(t, dir, "stashed\n")
		corruptIndex(t, dir)
		return nil
	}), dir)
	if report.Git != nil {
		t.Fatalf("git = %#v, want nil when the second inspection failed", report.Git)
	}
}

func TestReportMeasuresAfterTheRunContextEnded(t *testing.T) {
	dir := newGitRepo(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	report := measure(t, ctx, dir, nil, 1, mutate(func(dir string) error {
		stashPush(t, dir, "stashed\n")
		cancel()
		return os.WriteFile(filepath.Join(dir, "new.txt"), []byte("left behind\n"), 0o644)
	}))
	if report.Git == nil || report.Git.After.Stashes != 1 {
		t.Fatalf("git = %#v, want the new stash entry", report.Git)
	}
	if report.Changes.Omitted != "" || report.Changes.TotalFiles != 1 {
		t.Fatalf("changes = %#v, want new.txt measured", report.Changes)
	}
}
