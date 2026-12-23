package history

import (
	"fmt"
	"os"
	"path/filepath"
)

// pruneParent names the directory whose opened root an artifact is
// removed through: the records directory for a flat record — whose own
// path removeRunRecord checks — and, for a run directory, the
// directory it sits in, which must be the records directory or the
// legacy background root. Any other parent names nothing, and the
// removal refuses the artifact.
func pruneParent(dir, bgRoot string, art runArtifact) string {
	if !art.dir {
		return filepath.Clean(dir)
	}
	parent := filepath.Dir(art.Path)
	if parent == filepath.Clean(dir) || parent == filepath.Clean(bgRoot) {
		return parent
	}
	return ""
}

// removePruneRun deletes every artifact of one run, run directories
// first and the flat record last, each through its parent's root. The
// first artifact spared or refused stops the run there: a run
// directory whose owner lock is held now keeps the run's flat record
// too, and the run is reported once — spared, failed, or deleted —
// never once per artifact.
func removePruneRun(roots map[string]*os.Root, dir, bgRoot string, arts []runArtifact, listed map[string]os.FileInfo) (spared string, err error) {
	for _, art := range arts {
		root := roots[pruneParent(dir, bgRoot, art)]
		if root == nil {
			return "", fmt.Errorf("refusing to delete %q: outside the records directory and the background directory", art.Path)
		}
		if art.dir {
			spared, err = removeRunDir(root, art.Run, listed[art.Path])
		} else {
			var unreadable bool
			unreadable, err = removeRunRecord(root, dir, art.Run, listed[art.Path])
			if unreadable {
				spared = "unreadable"
			}
		}
		if err != nil || spared != "" {
			return spared, err
		}
	}
	return "", nil
}
