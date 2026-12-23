package gitchange

import (
	"path/filepath"
	"slices"
	"strings"
)

// WriteCheck names the changed paths that no task declared it would write. It
// reports after the fact and blocks nothing.
type WriteCheck struct {
	// Skipped says why there was nothing to compare. The other fields mean
	// something only when it is empty.
	Skipped    string   `json:"skipped,omitempty"`
	Undeclared []string `json:"undeclared,omitempty"` // at most maxChangeFiles
	// UndeclaredCount is never omitted, so a clean check reads as zero.
	UndeclaredCount int  `json:"undeclaredCount"`
	Truncated       bool `json:"truncated,omitempty"`
}

const reasonManifestUnavailable = "change manifest unavailable"

// SkippedManifestUnavailable is the write check of a run whose changes are not
// known, also for a caller that has no result to check.
func SkippedManifestUnavailable() *WriteCheck {
	return &WriteCheck{Skipped: reasonManifestUnavailable}
}

// checkWrites compares the changed paths with what all tasks declared
// together. The declared paths are relative to workspace. strays are paths
// already known to be undeclared, reported even without a manifest.
func checkWrites(changes *Changes, claims [][]string, workspace string, strays []string) *WriteCheck {
	var undeclared []string
	if changes.Omitted == "" {
		declared := reanchor(changes.root, workspace, slices.Concat(claims...))
		for _, path := range changes.allPaths {
			if !pathDeclared(declared, path) {
				undeclared = append(undeclared, path)
			}
		}
	} else if len(strays) == 0 {
		return SkippedManifestUnavailable()
	}
	undeclared = append(undeclared, strays...)
	slices.Sort(undeclared)
	return writeCheckFromPaths(slices.Compact(undeclared))
}

// writeCheckFromPaths expects sorted, distinct paths.
func writeCheckFromPaths(paths []string) *WriteCheck {
	check := &WriteCheck{UndeclaredCount: len(paths)}
	if len(paths) > maxChangeFiles {
		check.Undeclared, check.Truncated = paths[:maxChangeFiles], true
	} else if len(paths) > 0 {
		check.Undeclared = paths
	}
	return check
}

// reanchor rewrites workspace-relative paths as repository-root-relative
// ones, which is how git names files. A path it cannot rewrite is kept.
func reanchor(root, workspace string, paths []string) []string {
	anchored := make([]string, len(paths))
	for i, path := range paths {
		anchored[i] = reanchorWritePath(root, workspace, path)
	}
	return anchored
}

func reanchorWritePath(root, workspace, path string) string {
	if root == "" || workspace == "" {
		return path
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return path
	}
	if workspace, err = filepath.Abs(workspace); err != nil {
		return path
	}
	if workspace, err = filepath.EvalSymlinks(workspace); err != nil {
		return path
	}
	anchored, err := filepath.Rel(root, filepath.Join(workspace, filepath.Clean(path)))
	if err != nil {
		return path
	}
	return filepath.Clean(anchored)
}

// pathDeclared reports whether a declared path is changed or contains it:
// "src/a" covers "src/a/b.go" and not "src/ab.go".
func pathDeclared(declared []string, changed string) bool {
	changed = filepath.ToSlash(changed)
	return slices.ContainsFunc(declared, func(path string) bool {
		path = filepath.ToSlash(filepath.Clean(path))
		return changed == path || strings.HasPrefix(changed, path+"/")
	})
}
