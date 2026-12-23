package run

import (
	"fmt"
	"path/filepath"
	"strings"
)

// MaxDeclaredWritePaths bounds the write paths of one run, because the overlap
// check compares them pairwise. internal/background applies the same limit to
// stored snapshots.
const MaxDeclaredWritePaths = 10000

// validate checks the request before anything starts.
func validate(req Request) error {
	if req.Workspace == "" {
		return fmt.Errorf("workspace is required")
	}
	if len(req.Tasks) == 0 {
		return fmt.Errorf("at least one task is required")
	}
	if len(req.Tasks) > MaxTasks {
		return fmt.Errorf("at most %d tasks are supported, got %d", MaxTasks, len(req.Tasks))
	}
	for i, task := range req.Tasks {
		if task.Model == "" {
			return fmt.Errorf("task %d: model is required", i+1)
		}
		if strings.TrimSpace(task.Prompt) == "" {
			return fmt.Errorf("task %d is empty", i+1)
		}
	}
	return ValidateWrites(req.Tasks)
}

// ValidateWrites checks the write declarations of a run: every task declares
// or none does, each path is usable, and no two tasks declare overlapping
// paths. The CLI calls it to report a usage error before the run starts.
func ValidateWrites(tasks []Task) error {
	// The shape is checked before the paths, so a partial declaration is
	// reported the same way whatever else is wrong with it.
	if anyWritesDeclared(tasks) {
		for i, task := range tasks {
			if !task.Writes.Declared {
				return fmt.Errorf("task %d declared no writes while another task declared: the declaration is all-or-none; declare this task's paths, or declare the empty set if it writes nothing", i+1)
			}
		}
	}
	cleaned := make([][]string, len(tasks))
	total := 0
	for i, task := range tasks {
		if !task.Writes.Declared {
			continue
		}
		total += len(task.Writes.Paths)
		paths, err := cleanWritePaths(i+1, task.Writes.Paths)
		if err != nil {
			return err
		}
		cleaned[i] = paths
	}
	if total > MaxDeclaredWritePaths {
		return fmt.Errorf("the run declares %d write paths; at most %d are allowed", total, MaxDeclaredWritePaths)
	}
	return checkOverlap(cleaned)
}

// cleanWritePaths validates the paths of one task and rejects repeats.
func cleanWritePaths(task int, paths []string) ([]string, error) {
	seen := make(map[string]bool, len(paths))
	cleaned := make([]string, 0, len(paths))
	for _, value := range paths {
		clean, err := validateWritePath(value)
		if err != nil {
			return nil, fmt.Errorf("task %d: %v", task, err)
		}
		if seen[clean] {
			return nil, fmt.Errorf("task %d declares write path %q more than once", task, clean)
		}
		seen[clean] = true
		cleaned = append(cleaned, clean)
	}
	return cleaned, nil
}

// checkOverlap rejects two tasks whose declared paths overlap.
func checkOverlap(perTask [][]string) error {
	for i := range perTask {
		for j := i + 1; j < len(perTask); j++ {
			for _, a := range perTask[i] {
				for _, b := range perTask[j] {
					if PathsOverlap(a, b) {
						return fmt.Errorf("task %d and task %d declare overlapping write paths %q and %q", i+1, j+1, a, b)
					}
				}
			}
		}
	}
	return nil
}

// validateWritePath cleans one declared path. It rejects a blank or absolute
// path, one that leaves the workspace, and the whole workspace.
func validateWritePath(value string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("write path %q is empty or whitespace-only", value)
	}
	if filepath.IsAbs(value) {
		return "", fmt.Errorf("write path %q is absolute; declare paths relative to the workspace", value)
	}
	clean := filepath.Clean(value)
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("write path %q escapes the workspace", value)
	}
	if clean == "." {
		return "", fmt.Errorf("write path %q declares the whole workspace", value)
	}
	return clean, nil
}

// PathsOverlap reports whether two cleaned relative paths are equal or one
// contains the other. "src/a" contains "src/a/b.go" and not "src/ab".
func PathsOverlap(a, b string) bool {
	separator := string(filepath.Separator)
	return a == b || strings.HasPrefix(a, b+separator) || strings.HasPrefix(b, a+separator)
}

// anyWritesDeclared reports whether at least one task declared its writes. A
// declared empty set counts.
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
