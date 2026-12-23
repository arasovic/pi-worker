package run

import "github.com/arasovic/pi-worker/internal/gitchange"

// The git sections of Result are measured by gitchange. The names are kept
// here because the types are part of Result.
type (
	GitState       = gitchange.State
	GitStashChange = gitchange.StashChange
	GitChange      = gitchange.StateChange
	Changes        = gitchange.Changes
	FileChange     = gitchange.FileChange
	WriteCheck     = gitchange.WriteCheck
)

// declaredWrites returns each task's declared paths, or nil when the run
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
