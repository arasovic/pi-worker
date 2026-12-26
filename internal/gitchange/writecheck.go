package gitchange

import (
	"encoding/json"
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
	// UndeclaredCount is there in every check that ran, so a clean one reads as
	// zero.
	UndeclaredCount int  `json:"undeclaredCount"`
	Truncated       bool `json:"truncated,omitempty"`
}

// MarshalJSON leaves the count out of a check that was skipped, because its
// zero reads like a clean check.
func (c WriteCheck) MarshalJSON() ([]byte, error) {
	if c.Skipped != "" {
		return json.Marshal(struct {
			Skipped string `json:"skipped"`
		}{c.Skipped})
	}
	type verdict WriteCheck
	return json.Marshal(verdict(c))
}

const reasonManifestUnavailable = "change manifest unavailable"

// SkippedManifestUnavailable is the write check of a run whose changes are not
// known, also for a caller that has no result to check.
func SkippedManifestUnavailable() *WriteCheck {
	return &WriteCheck{Skipped: reasonManifestUnavailable}
}

// checkWrites compares the changed paths with what all tasks declared
// together. strays are paths already known to be undeclared, reported even
// without a manifest.
func checkWrites(changes *Changes, declared, strays []string) *WriteCheck {
	var undeclared []string
	if changes.Omitted == "" {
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

// pathDeclared reports whether a declared path is changed or contains it:
// "src/a" covers "src/a/b.go" and not "src/ab.go".
func pathDeclared(declared []string, changed string) bool {
	changed = filepath.ToSlash(changed)
	return slices.ContainsFunc(declared, func(path string) bool {
		path = filepath.ToSlash(filepath.Clean(path))
		return changed == path || strings.HasPrefix(changed, path+"/")
	})
}
