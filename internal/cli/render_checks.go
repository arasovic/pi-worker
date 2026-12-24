package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/arasovic/pi-worker/internal/gitchange"
	"github.com/arasovic/pi-worker/internal/run"
)

// How many items the human summary lists before it counts the rest.
const (
	shownFiles        = 5
	shownStashEntries = 3
	shownProcesses    = 10
)

func printVerification(verification *run.Verification, stdout, stderr io.Writer) {
	if verification.ExitCode == 0 {
		fmt.Fprintln(stdout, "verification: ok")
		return
	}
	fmt.Fprintf(stderr, "pi-worker: verification failed with exit code %d\n", verification.ExitCode)
	if verification.Output != "" {
		fmt.Fprint(stderr, verification.Output)
		if !strings.HasSuffix(verification.Output, "\n") {
			fmt.Fprintln(stderr)
		}
	}
	if verification.LogFile != "" {
		fmt.Fprintf(stderr, "pi-worker: verification log: %s\n", verification.LogFile)
	}
}

// printGitChange warns when a run moved HEAD, the branch or the stash, which a
// bounded edit does not normally do. It does not change the run's status.
func printGitChange(change *gitchange.StateChange, stderr io.Writer) {
	var parts []string
	before, after := change.Before, change.After
	if before.Head != after.Head {
		parts = append(parts, fmt.Sprintf("HEAD %s -> %s", gitHead(before.Head), gitHead(after.Head)))
	}
	if before.Branch != after.Branch {
		parts = append(parts, fmt.Sprintf("branch %s -> %s", gitValue(before.Branch), gitValue(after.Branch)))
	}
	if change.Stash != nil {
		if len(change.Stash.Removed) > 0 {
			parts = append(parts, "stash removed: "+stashEntries(change.Stash.Removed))
		}
		if len(change.Stash.Added) > 0 {
			parts = append(parts, "stash added: "+stashEntries(change.Stash.Added))
		}
	}
	if len(parts) == 0 {
		return
	}
	fmt.Fprintf(stderr, "pi-worker: warning: the run changed git state: %s\n", strings.Join(parts, ", "))
}

// stashEntries renders each entry as its short hash and subject.
func stashEntries(entries []string) string {
	parts := make([]string, 0, shownStashEntries+1)
	for _, entry := range entries[:min(len(entries), shownStashEntries)] {
		hash, subject, _ := strings.Cut(entry, " ")
		parts = append(parts, gitHead(hash)+" "+subject)
	}
	if len(entries) > shownStashEntries {
		parts = append(parts, fmt.Sprintf("and %d more", len(entries)-shownStashEntries))
	}
	return strings.Join(parts, "; ")
}

// gitHead abbreviates a commit hash as git does by default.
func gitHead(hash string) string {
	return gitValue(hash[:min(len(hash), 7)])
}

// gitValue shows an empty value as (none): an unborn branch has no HEAD and a
// detached HEAD has no branch.
func gitValue(value string) string {
	if value == "" {
		return "(none)"
	}
	return value
}

// printChanges prints the change manifest: the totals, then the most changed
// paths. The sums and the two parenthesised counts cover the listed entries
// only, which the manifest caps; the file count and "and N more" use the true
// total. A file modified before the run is measured against the last commit, so
// its counts include that earlier work.
func printChanges(changes *gitchange.Changes, stdout io.Writer) {
	if changes.Omitted != "" {
		reason := changes.Omitted
		if changes.Cause != "" {
			reason += ": " + changes.Cause
		}
		fmt.Fprintf(stdout, "changes: omitted: %s\n", reason)
		return
	}
	added, deleted, dirtyBefore, noFinalNewline := 0, 0, 0, 0
	for _, file := range changes.Files {
		added += file.Added
		deleted += file.Deleted
		if file.DirtyBefore {
			dirtyBefore++
		}
		if file.NoFinalNewline {
			noFinalNewline++
		}
	}
	fmt.Fprintf(stdout, "changes: %d %s, +%d/-%d", changes.TotalFiles, plural(changes.TotalFiles, "file"), added, deleted)
	if dirtyBefore > 0 {
		fmt.Fprintf(stdout, " (%d already modified before the run)", dirtyBefore)
	}
	if noFinalNewline > 0 {
		fmt.Fprintf(stdout, " (%d without a final newline)", noFinalNewline)
	}
	fmt.Fprintln(stdout)
	shown := min(len(changes.Files), shownFiles)
	for _, file := range changes.Files[:shown] {
		counts := fmt.Sprintf("+%d/-%d", file.Added, file.Deleted)
		switch {
		case file.Binary:
			counts = "binary"
		case file.Directory:
			counts = "directory"
		}
		fmt.Fprintf(stdout, "  %s  %s\n", file.Path, counts)
	}
	if len(changes.Files) > shown {
		fmt.Fprintf(stdout, "  and %d more\n", changes.TotalFiles-shown)
	}
}

// printWrites prints the verdict of the write check. A clean or skipped check
// still says so, to tell it from a run that never declared. "and N more" counts
// the paths not shown, including those the check itself did not keep.
func printWrites(check *gitchange.WriteCheck, w io.Writer) {
	switch {
	case check == nil:
		return
	case check.Skipped != "":
		fmt.Fprintf(w, "writes: skipped: %s\n", check.Skipped)
		return
	case check.UndeclaredCount == 0:
		fmt.Fprintln(w, "writes: ok")
		return
	}
	fmt.Fprintf(w, "pi-worker: write check failed: %d undeclared %s\n", check.UndeclaredCount, plural(check.UndeclaredCount, "path"))
	shown := min(len(check.Undeclared), shownFiles)
	for _, path := range check.Undeclared[:shown] {
		fmt.Fprintf(w, "  %s\n", path)
	}
	if len(check.Undeclared) > shown {
		fmt.Fprintf(w, "  and %d more\n", check.UndeclaredCount-shown)
	}
}

func plural(count int, noun string) string {
	if count == 1 {
		return noun
	}
	return noun + "s"
}

// printRunLeftovers names the processes the run left running. pi-worker never
// signals or waits for them.
func printRunLeftovers(processes []run.LeftoverProcess, stderr io.Writer) {
	if len(processes) == 0 {
		return
	}
	names := make([]string, len(processes))
	for i, process := range processes {
		names[i] = fmt.Sprintf("pid %d", process.PID)
		if process.Name != "" {
			names[i] = fmt.Sprintf("%s (pid %d)", process.Name, process.PID)
		}
	}
	fmt.Fprintf(stderr, "pi-worker: warning: this run left processes running: %s\n", joinCapped(names, shownProcesses))
}

// joinCapped joins at most limit items and counts the rest, with no comma
// before the count.
func joinCapped(items []string, limit int) string {
	line := strings.Join(items[:min(len(items), limit)], ", ")
	if len(items) > limit {
		line += fmt.Sprintf(" and %d more", len(items)-limit)
	}
	return line
}
