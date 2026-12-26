package gitchange

import (
	"context"
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/arasovic/pi-worker/internal/gitexec"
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

// gitSpelling returns declared paths as git lists them. On macOS git composes the
// accents of a name, and the name on disk can have them apart. "check-attr" is a
// git command that does so with its arguments and prints them.
func gitSpelling(ctx context.Context, dir string, paths []string) ([]string, error) {
	accented := func(path string) bool {
		return strings.ContainsFunc(path, func(r rune) bool { return r > unicode.MaxASCII })
	}
	if !slices.ContainsFunc(paths, accented) {
		return paths, nil
	}
	var spelled []string
	for some := range slices.Chunk(paths, 200) { // a command line has a limit
		out, err := gitexec.Run(ctx, dir, append([]string{"check-attr", "-z", "text", "--"}, some...)...)
		if err != nil {
			return nil, err
		}
		// The attribute and its value come after each path.
		for fields := range slices.Chunk(strings.Split(strings.TrimSuffix(out, "\x00"), "\x00"), 3) {
			spelled = append(spelled, fields[0])
		}
	}
	return spelled, nil
}
