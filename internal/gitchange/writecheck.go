package gitchange

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// WriteCheck is the post-hoc comparison of the paths a run actually
// changed against the paths its tasks declared they would write: the
// changed paths no task declared, reported after a terminal status. It
// is accounting, not enforcement: nothing was blocked, rolled back, or
// stopped, and the comparison runs only after the run has ended.
//
// Skipped carries the reason the check could not run; when it is
// present the other three fields carry no meaning. Otherwise
// UndeclaredCount is the true number of changed paths no task declared
// — never absent, so a checked run that wrote nothing undeclared
// carries a present zero and stays distinguishable from a run that was
// never checked — and Undeclared lists those paths capped at
// maxChangeFiles entries, with Truncated true only when the cap dropped
// entries.
type WriteCheck struct {
	Skipped         string   `json:"skipped,omitempty"`
	Undeclared      []string `json:"undeclared,omitempty"`
	UndeclaredCount int      `json:"undeclaredCount"`
	Truncated       bool     `json:"truncated,omitempty"`
}

// The write-check skip reason, a short lowercase phrase in the style of
// the change-manifest omission reasons. Only one reason remains: a
// partial declaration is rejected before the run ever starts, so a
// check that runs can only be skipped by a manifest it never got to
// compare against.
const (
	reasonManifestUnavailable = "change manifest unavailable"
)

// SkippedManifestUnavailable returns the write check in the skipped
// form for a manifest that could not be measured. A run that ended
// without a controller result reports exactly what a checked run
// reports when its manifest is unavailable; the reason string lives in
// one place so the two can never drift apart.
func SkippedManifestUnavailable() *WriteCheck {
	return &WriteCheck{Skipped: reasonManifestUnavailable}
}

// checkWrites names the changed paths that no task declared. claims holds the
// declared paths per task and workspace is the directory they are relative to.
// strays are paths already known to be undeclared, and they are reported even
// when the manifest is not available.
func checkWrites(changes *Changes, claims [][]string, workspace string, strays []string) *WriteCheck {
	var undeclared []string
	if changes.Omitted == "" {
		var declared []string
		for _, paths := range claims {
			declared = append(declared, reanchorAll(changes.root, workspace, paths)...)
		}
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

func writeCheckFromPaths(paths []string) *WriteCheck {
	check := &WriteCheck{UndeclaredCount: len(paths)}
	if len(paths) > maxChangeFiles {
		check.Undeclared = paths[:maxChangeFiles]
		check.Truncated = true
	} else if len(paths) > 0 {
		check.Undeclared = paths
	}
	return check
}

// claimedBy keeps the stamps of the paths that task declared it writes.
func (b *Baseline) claimedBy(task int, stamps map[string]fileStamp) map[string]fileStamp {
	declared := reanchorAll(b.root, b.workspace, b.claims[task])
	claimed := make(map[string]fileStamp, len(stamps))
	for path, stamp := range stamps {
		if pathDeclared(declared, path) {
			claimed[path] = stamp
		}
	}
	return claimed
}

func fileStampEqual(a, b fileStamp) bool {
	if a.size != b.size || a.exec != b.exec || a.absent != b.absent || a.kind != b.kind || a.dir != b.dir || a.gitMarker != b.gitMarker || a.hashed != b.hashed {
		return false
	}
	if !a.modTime.Equal(b.modTime) {
		return false
	}
	if a.hashed && a.contentHash != b.contentHash {
		return false
	}
	if (a.descendants == nil) != (b.descendants == nil) {
		return false
	}
	if len(a.descendants) != len(b.descendants) {
		return false
	}
	for i := range a.descendants {
		if a.descendants[i] != b.descendants[i] {
			return false
		}
	}
	return true
}

func diffStamps(settled, final map[string]fileStamp) []string {
	keys := make(map[string]bool, len(settled)+len(final))
	for k := range settled {
		keys[k] = true
	}
	for k := range final {
		keys[k] = true
	}
	var diff []string
	for path := range keys {
		a, aOk := settled[path]
		b, bOk := final[path]
		if !aOk || !bOk {
			diff = append(diff, path)
			continue
		}
		if !fileStampEqual(a, b) {
			diff = append(diff, path)
		}
	}
	sort.Strings(diff)
	return diff
}

// reanchorWritePath translates one workspace-relative declaration into
// a repository-root-relative path, the coordinate system used by the
// change manifest. It is deliberately done at the shared write-check
// boundary so validation and the public workspace-relative contract stay
// unchanged.
func reanchorWritePath(root, workspace, path string) string {
	if root == "" || workspace == "" {
		return path
	}
	var err error
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return path
	}
	workspace, err = filepath.Abs(workspace)
	if err != nil {
		return path
	}
	workspace, err = filepath.EvalSymlinks(workspace)
	if err != nil {
		return path
	}
	anchored, err := filepath.Rel(root, filepath.Join(workspace, filepath.Clean(path)))
	if err != nil {
		return path
	}
	return filepath.Clean(anchored)
}

func reanchorAll(root, workspace string, paths []string) []string {
	anchored := make([]string, 0, len(paths))
	for _, path := range paths {
		anchored = append(anchored, reanchorWritePath(root, workspace, path))
	}
	return anchored
}

// pathDeclared reports whether any declared path covers changed: the
// directional form of the declaration, a declared path covering a
// changed path, which is the shape of the check rather than the
// symmetric overlap validation uses. Both sides are normalised to
// forward slashes before comparing, because manifest paths come from
// git already in that form while declared paths went through
// filepath.Clean and use the platform separator.
func pathDeclared(declared []string, changed string) bool {
	changed = filepath.ToSlash(changed)
	for _, d := range declared {
		if declaredPathCovers(filepath.ToSlash(filepath.Clean(d)), changed) {
			return true
		}
	}
	return false
}

// declaredPathCovers reports whether declared is equal to changed or a
// path-prefix of changed on a segment boundary: "src/a" covers
// "src/a/b.go" and does not cover "src/ab.go". Both sides are already
// normalised to forward slashes.
func declaredPathCovers(declared, changed string) bool {
	if declared == changed {
		return true
	}
	dseg := strings.Split(declared, "/")
	cseg := strings.Split(changed, "/")
	if len(dseg) > len(cseg) {
		return false
	}
	for i := range dseg {
		if dseg[i] != cseg[i] {
			return false
		}
	}
	return true
}
