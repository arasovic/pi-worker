package gitchange

import (
	"cmp"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
)

// Changes is the manifest of paths a run changed, measured against the commit
// the run started from. Paths that were already dirty and did not move are
// left out. JSON field names and order are part of the result document.
type Changes struct {
	// Omitted says why nothing was measured, and Cause what went wrong when the
	// measurement failed. The other fields mean something only without them.
	Omitted    string       `json:"omitted,omitempty"`
	Cause      string       `json:"cause,omitempty"`
	Files      []FileChange `json:"files,omitempty"` // at most maxChangeFiles
	TotalFiles int          `json:"totalFiles"`
	Truncated  bool         `json:"truncated,omitempty"`
	// allPaths is every changed path, past the cap too, relative to root. The
	// write check works on it.
	allPaths []string
	root     string
}

// FileChange is one changed path.
type FileChange struct {
	Path    string `json:"path"`
	Status  string `json:"status"` // added, modified or deleted
	Added   int    `json:"added"`
	Deleted int    `json:"deleted"`
	// Directory marks a repository, which is one entry with no counts.
	Directory bool `json:"directory,omitempty"`
	Binary    bool `json:"binary,omitempty"`
	// DirtyBefore means the counts include work that was there before the run.
	DirtyBefore bool `json:"dirtyBefore,omitempty"`
	// NoFinalNewline describes the file as it is now, whoever made it so.
	NoFinalNewline bool `json:"noFinalNewline,omitempty"`
}

const (
	statusAdded    = "added"
	statusModified = "modified"
	statusDeleted  = "deleted"
)

// The reasons a manifest is omitted. "work tree not confirmed" covers a
// directory outside a repository, a missing git and a failed check, which
// cannot be told apart.
const (
	reasonUnbornHead          = "unborn head"
	reasonContextDone         = "context already done"
	reasonMeasurementFail     = "measurement failed"
	reasonWorkTreeUnconfirmed = "work tree not confirmed"
)

// maxChangeFiles caps the listed files. TotalFiles keeps the true count.
const maxChangeFiles = 100

// OmittedMeasurementFailed is the manifest of a run that could not be measured
// because of err, also for a caller that has no result to measure.
func OmittedMeasurementFailed(err error) *Changes {
	return &Changes{Omitted: reasonMeasurementFail, Cause: err.Error()}
}

// measureChanges measures from root, the repository root captured before the
// run. The paths are the same whichever directory of the repository the run
// started in, and whether or not that directory still exists.
func measureChanges(ctx context.Context, root, base string, dirty map[string]fileStamp, trust *trustInputs) (*Changes, error) {
	if err := trust.check(ctx, root); err != nil {
		return nil, err
	}
	return compareWithBase(ctx, root, base, dirty)
}

// compareWithBase lists what differs from the commit base and drops what was
// already so before the run. Any failure fails the whole measurement, because a
// partial manifest presented as complete is worse than none.
func compareWithBase(ctx context.Context, root, base string, dirty map[string]fileStamp) (*Changes, error) {
	found, err := listWorkspace(ctx, root, base)
	if err != nil {
		return nil, err
	}
	unchanged, err := unchangedSince(root, dirty, found)
	if err != nil {
		return nil, err
	}
	m := manifest{root: root, files: []FileChange{}, index: map[string]int{}}
	if err := m.addTracked(found, unchanged); err != nil {
		return nil, err
	}
	if err := m.addUntracked(ctx, found.untracked, unchanged); err != nil {
		return nil, err
	}
	if err := m.addReverted(found, dirty, unchanged); err != nil {
		return nil, err
	}
	m.markDirtyBefore(dirty)
	return m.changes(), nil
}

// manifest collects the changed paths, one entry per path.
type manifest struct {
	root       string
	files      []FileChange
	index      map[string]int // path to position in files
	unmeasured []string       // untracked paths past the cap
}

// add merges a second report of a path into its entry. That happens when a
// deleted tracked file was replaced by an untracked one.
func (m *manifest) add(f FileChange) {
	i, seen := m.index[f.Path]
	if !seen {
		m.index[f.Path] = len(m.files)
		m.files = append(m.files, f)
		return
	}
	entry := &m.files[i]
	entry.Added += f.Added
	entry.Deleted += f.Deleted
	entry.Binary = entry.Binary || f.Binary
	if entry.Status == statusDeleted {
		entry.Status = statusModified
	}
}

// addTracked takes the status from the base commit and the workspace, because
// line counts cannot tell a new file from a longer one. A repository that was
// added or deleted has no counts, although git counts it as one line.
func (m *manifest) addTracked(found listing, unchanged map[string]bool) error {
	for _, f := range found.tracked {
		if unchanged[f.Path] {
			continue
		}
		present, err := filePresent(m.root, f.Path)
		if err != nil {
			return err
		}
		base := found.changes[f.Path].from
		switch {
		case base == entryNone:
			f.Status = statusAdded
		case present:
			f.Status = statusModified
		default:
			f.Status = statusDeleted
		}
		if !present && base != entryFile {
			f = FileChange{Path: f.Path, Status: f.Status, Directory: true}
		}
		m.add(f)
	}
	return nil
}

// addUntracked reads the line counts of the first maxChangeFiles paths, at one
// git command each, and only counts the rest.
func (m *manifest) addUntracked(ctx context.Context, paths []string, unchanged map[string]bool) error {
	measured := 0
	for _, path := range paths {
		if unchanged[path] {
			continue
		}
		if measured == maxChangeFiles {
			m.unmeasured = append(m.unmeasured, path)
			continue
		}
		measured++
		f, err := measureUntracked(ctx, m.root, path)
		if err != nil {
			return err
		}
		m.add(f)
	}
	return nil
}

// addReverted covers dirty paths that git no longer lists although they moved:
// the run put them back to the committed content, or removed them. Leaving
// them out would hide that uncommitted work was destroyed.
func (m *manifest) addReverted(found listing, dirty map[string]fileStamp, unchanged map[string]bool) error {
	listed := make(map[string]bool, len(found.tracked)+len(found.untracked))
	for _, f := range found.tracked {
		listed[f.Path] = true
	}
	for _, path := range found.untracked {
		listed[path] = true
	}
	for path, stamp := range dirty {
		if unchanged[path] || listed[path] {
			continue
		}
		present, err := filePresent(m.root, path)
		if err != nil {
			return err
		}
		f := FileChange{Path: path, Status: statusModified}
		switch {
		case stamp.base != entryNone: // as in the commit again
			f.Directory = stamp.base == entrySubmodule
		case present:
			f.Status = statusAdded
		default:
			f.Status, f.Directory = statusDeleted, stamp.repository
		}
		m.add(f)
	}
	return nil
}

func (m *manifest) markDirtyBefore(dirty map[string]fileStamp) {
	for path := range dirty {
		if i, seen := m.index[path]; seen {
			m.files[i].DirtyBefore = true
		}
	}
}

// changes orders the entries by changed lines, then path, and applies the cap.
// An untracked path past the cap was never read, so it is not listed however
// large it is.
func (m *manifest) changes() *Changes {
	all := make([]string, 0, len(m.files)+len(m.unmeasured))
	for _, f := range m.files {
		all = append(all, f.Path)
	}
	for _, path := range m.unmeasured {
		if _, seen := m.index[path]; !seen {
			all = append(all, path)
		}
	}
	slices.SortFunc(m.files, func(a, b FileChange) int {
		return cmp.Or(cmp.Compare(b.Added+b.Deleted, a.Added+a.Deleted), cmp.Compare(a.Path, b.Path))
	})
	changes := &Changes{Files: m.files, TotalFiles: len(all), allPaths: all, root: m.root}
	if len(all) > maxChangeFiles {
		changes.Files = changes.Files[:maxChangeFiles]
		changes.Truncated = true
	}
	for i := range changes.Files {
		measureNoFinalNewline(m.root, &changes.Files[i])
	}
	return changes
}

// measureNoFinalNewline reads the last byte of a listed text file. It is best
// effort, so an unreadable file gets no flag. A symlink is skipped because
// reading it would measure its target.
func measureNoFinalNewline(root string, f *FileChange) {
	if f.Binary {
		return
	}
	info, err := os.Lstat(filepath.Join(root, f.Path))
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return
	}
	file, err := os.Open(filepath.Join(root, f.Path))
	if err != nil {
		return
	}
	defer file.Close()
	if _, err := file.Seek(-1, io.SeekEnd); err != nil {
		return
	}
	var last [1]byte
	if _, err := io.ReadFull(file, last[:]); err != nil {
		return
	}
	f.NoFinalNewline = last[0] != '\n'
}
