package gitchange

import (
	"context"
	"fmt"
	"strings"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// State is the git state of a workspace at one instant.
type State struct {
	Head    string `json:"head"`
	Branch  string `json:"branch,omitempty"`
	Dirty   bool   `json:"dirty"`
	Stashes int    `json:"stashes"`
	// StashEntries identifies each stash entry as "<sha> <subject>". It is
	// the comparison key and never appears in the result document, which
	// keeps the change additive: the serialized shape of an existing field
	// does not move.
	StashEntries []string `json:"-"`
}

// StashChange names the stash entries a run added and removed. Entries
// are compared by identity, not by position or count, so an index shift is
// not a change and a drop paired with a push is not silence.
type StashChange struct {
	Added   []string `json:"added,omitempty"`
	Removed []string `json:"removed,omitempty"`
}

// StateChange is the workspace git state before and after a run.
type StateChange struct {
	Before State        `json:"before"`
	After  State        `json:"after"`
	Stash  *StashChange `json:"stash,omitempty"`
}

// Inspect returns the git state of dir, or nil and no error when no work
// tree could be confirmed: dir is outside one, git is missing, or the check
// itself failed. An unborn branch leaves Head empty and is not an error.
func Inspect(ctx context.Context, dir string) (*State, error) {
	inside, err := gitexec.Run(ctx, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil || strings.TrimSpace(inside) != "true" {
		return nil, nil
	}
	state := &State{}
	if head, err := gitexec.Run(ctx, dir, "rev-parse", "HEAD"); err == nil {
		state.Head = strings.TrimSpace(head)
	}
	branch, err := gitexec.Run(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		// An unborn branch makes this command fail after printing the
		// literal "HEAD" on stdout, same as a detached HEAD. That is the
		// unborn-HEAD case, not an error; any other failure is.
		if strings.TrimSpace(branch) != "HEAD" {
			return nil, fmt.Errorf("git branch: %w", err)
		}
	} else if trimmed := strings.TrimSpace(branch); trimmed != "HEAD" {
		state.Branch = trimmed
	}
	porcelain, err := gitexec.Run(ctx, dir, "-c", "status.showUntrackedFiles=all", "status", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("git status: %w", err)
	}
	state.Dirty = porcelain != ""
	stash, err := gitexec.Run(ctx, dir, "stash", "list", "--format=%H %gs")
	if err != nil {
		return nil, fmt.Errorf("git stash list: %w", err)
	}
	state.StashEntries = nonEmptyLines(stash)
	state.Stashes = len(state.StashEntries)
	return state, nil
}

// nonEmptyLines returns the non-empty lines of output in order. It
// splits on "\n" rather than scanning with a fixed token buffer, so a
// single line longer than bufio.Scanner's 64 KiB default limit — a
// stash subject, say — neither truncates the list nor stops the walk:
// every following line is still returned.
func nonEmptyLines(output string) []string {
	lines := []string{}
	for _, line := range strings.Split(output, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines
}

// diffState returns nil unless HEAD, the branch or the stash list moved. A
// change of Dirty alone is not reported: modified files are what a run is for.
func diffState(before, after *State) *StateChange {
	stash := stashDiff(before, after)
	if before.Head == after.Head && before.Branch == after.Branch && stash == nil {
		return nil
	}
	return &StateChange{Before: *before, After: *after, Stash: stash}
}

// stashDiff names the stash entries a run added and removed: entries
// present in after but not before are Added, entries present in before
// but not after are Removed, each in git stash list order (newest
// first). The sha makes every entry unique, so a plain set difference is
// correct. It returns nil when nothing appeared and nothing disappeared.
func stashDiff(before, after *State) *StashChange {
	beforeSet := make(map[string]struct{}, len(before.StashEntries))
	for _, entry := range before.StashEntries {
		beforeSet[entry] = struct{}{}
	}
	afterSet := make(map[string]struct{}, len(after.StashEntries))
	for _, entry := range after.StashEntries {
		afterSet[entry] = struct{}{}
	}
	var added, removed []string
	for _, entry := range after.StashEntries {
		if _, seen := beforeSet[entry]; !seen {
			added = append(added, entry)
		}
	}
	for _, entry := range before.StashEntries {
		if _, seen := afterSet[entry]; !seen {
			removed = append(removed, entry)
		}
	}
	if len(added) == 0 && len(removed) == 0 {
		return nil
	}
	return &StashChange{Added: added, Removed: removed}
}
