package gitchange

import (
	"context"
	"errors"
	"strings"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// State is the git state of a workspace at one instant.
type State struct {
	Head    string `json:"head"`
	Branch  string `json:"branch,omitempty"`
	Dirty   bool   `json:"dirty"`
	Stashes int    `json:"stashes"`
	// StashEntries are "<sha> <subject>" lines, used to compare. They are not
	// part of the result document.
	StashEntries []string `json:"-"`
}

// StashChange names the stash entries a run added and removed. Entries are
// compared by identity, so a drop followed by a push shows as both.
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

// NoWorkTreeError is the error of Inspect when no work tree can be confirmed, for
// example outside one, without git or when git refuses the repository.
type NoWorkTreeError struct{ Cause error }

func (e *NoWorkTreeError) Error() string { return e.Cause.Error() }

// Inspect returns the git state of dir, or a *NoWorkTreeError. An unborn branch
// leaves Head empty.
func Inspect(ctx context.Context, dir string) (*State, error) {
	inside, err := gitexec.Run(ctx, dir, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return nil, &NoWorkTreeError{Cause: err}
	}
	if strings.TrimSpace(inside) != "true" {
		return nil, &NoWorkTreeError{Cause: errors.New("the directory is in .git or in a bare repository")}
	}
	state := &State{}
	if head, err := gitexec.Run(ctx, dir, "rev-parse", "HEAD"); err == nil {
		state.Head = strings.TrimSpace(head)
	}
	branch, err := gitexec.Run(ctx, dir, "rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		// On an unborn branch the command prints "HEAD" and fails.
		if strings.TrimSpace(branch) != "HEAD" {
			return nil, err
		}
	} else if trimmed := strings.TrimSpace(branch); trimmed != "HEAD" {
		state.Branch = trimmed
	}
	porcelain, err := gitexec.Run(ctx, dir, "-c", "status.showUntrackedFiles=all", "status", "--porcelain")
	if err != nil {
		return nil, err
	}
	state.Dirty = porcelain != ""
	stash, err := gitexec.Run(ctx, dir, "stash", "list", "--format=%H %gs")
	if err != nil {
		return nil, err
	}
	state.StashEntries = nonEmptyLines(stash)
	state.Stashes = len(state.StashEntries)
	return state, nil
}

// diffState returns nil unless HEAD, the branch or the stash list moved. A
// change of Dirty alone is not reported, because a run is expected to modify files.
func diffState(before, after *State) *StateChange {
	stash := stashDiff(before, after)
	if before.Head == after.Head && before.Branch == after.Branch && stash == nil {
		return nil
	}
	return &StateChange{Before: *before, After: *after, Stash: stash}
}

// stashDiff returns the stash entries a run added and removed, newest first,
// or nil when there are none.
func stashDiff(before, after *State) *StashChange {
	change := StashChange{
		Added:   missingFrom(after.StashEntries, before.StashEntries),
		Removed: missingFrom(before.StashEntries, after.StashEntries),
	}
	if change.Added == nil && change.Removed == nil {
		return nil
	}
	return &change
}

// missingFrom returns the entries that others does not have, in order.
func missingFrom(entries, others []string) []string {
	known := make(map[string]bool, len(others))
	for _, entry := range others {
		known[entry] = true
	}
	var missing []string
	for _, entry := range entries {
		if !known[entry] {
			missing = append(missing, entry)
		}
	}
	return missing
}
