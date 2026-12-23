package run

import "github.com/arasovic/pi-worker/internal/gitchange"

// The git sections of Result are measured by gitchange. The names live here
// too because they are part of Result.
type (
	GitState       = gitchange.State
	GitStashChange = gitchange.StashChange
	GitChange      = gitchange.StateChange
	Changes        = gitchange.Changes
	FileChange     = gitchange.FileChange
	WriteCheck     = gitchange.WriteCheck
)

// declaredWrites returns each task's declared write paths, or nil when the run
// declared none. ValidateWrites has already made the declaration all-or-none.
func declaredWrites(tasks []Task) [][]string {
	if !anyWritesDeclared(tasks) {
		return nil
	}
	claims := make([][]string, len(tasks))
	for i, task := range tasks {
		claims[i] = task.Writes.Paths
	}
	return claims
}

// anyWritesDeclared reports whether at least one task declared its writes. A
// declared empty set counts, so this must not test len(Writes.Paths).
func anyWritesDeclared(tasks []Task) bool {
	for _, task := range tasks {
		if task.Writes.Declared {
			return true
		}
	}
	return false
}

// writesDeclaredOnEveryTask reports whether there is at least one task and all
// of them declared their writes.
func writesDeclaredOnEveryTask(tasks []Task) bool {
	for _, task := range tasks {
		if !task.Writes.Declared {
			return false
		}
	}
	return len(tasks) > 0
}
