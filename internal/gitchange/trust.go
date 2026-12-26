package gitchange

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// trustInputs is what decides whether an empty diff means no change, read before
// a worker could change any of it.
type trustInputs struct {
	// hadFile holds the marked entries of the index and whether each had a file.
	// The key is the hash of its record, because a sparse checkout can leave out
	// hundreds of thousands of files.
	hadFile map[[sha256.Size]byte]bool
	// marked has the entries with a file, which git does not compare. They get a
	// stamp, see snapshotDirtyStamps.
	marked  []rawChange
	ignores ignoreRules
}

func snapshotTrust(ctx context.Context, root string) (*trustInputs, error) {
	entries, err := markedEntries(ctx, root)
	if err != nil {
		return nil, err
	}
	trust := trustInputs{hadFile: make(map[[sha256.Size]byte]bool, len(entries))}
	files := lookup{root: root}
	for _, entry := range entries {
		missing, err := files.missing(entry.path)
		if err != nil {
			return nil, err
		}
		trust.hadFile[entry.id()] = !missing
		if !missing {
			trust.marked = append(trust.marked, rawChange{entry.path, entry.kind, entry.kind})
		}
	}
	if trust.ignores, err = snapshotIgnoreRules(ctx, root); err != nil {
		return nil, err
	}
	return &trust, nil
}

// check returns why an empty diff cannot be taken to mean no change, or nil. A
// file that was marked and an ignore rule that changed during the run can hide
// what the run wrote.
func (t *trustInputs) check(ctx context.Context, root string) error {
	hiding, err := t.hiddenFile(ctx, root)
	if err != nil {
		return err
	}
	if hiding == "" {
		changed, err := t.ignores.changed(ctx, root)
		if err != nil || changed == "" {
			return err
		}
		hiding = changed + " changed during the run"
	}
	return fmt.Errorf("%s, so git may hide changes", hiding)
}

// hiddenFile names the first marked file that has no stamp from before the run,
// or returns "". An entry that had no file and still has none hides nothing. That
// is how a sparse checkout marks what it leaves out. A new entry does count
// without a file, because a worker can delete a file and mark it.
func (t *trustInputs) hiddenFile(ctx context.Context, root string) (string, error) {
	entries, err := markedEntries(ctx, root)
	if err != nil {
		return "", err
	}
	files := lookup{root: root}
	for _, entry := range entries {
		hadFile, known := t.hadFile[entry.id()]
		if hadFile {
			continue
		}
		missing, err := files.missing(entry.path)
		if err != nil {
			return "", err
		}
		if !known || !missing {
			return fmt.Sprintf("%q is marked %s", entry.path, entry.mark), nil
		}
	}
	return "", nil
}

// markedEntries lists the entries of the index that tell git not to compare
// their files.
func markedEntries(ctx context.Context, root string) ([]indexEntry, error) {
	out, err := gitexec.Run(ctx, root, "ls-files", "-v", "-s", "-z", "--")
	if err != nil {
		return nil, err
	}
	var marked []indexEntry
	for _, record := range nulSplit(out) {
		entry, err := parseIndexEntry(record)
		if err != nil {
			return nil, err
		}
		if entry.mark != "" {
			marked = append(marked, entry)
		}
	}
	return marked, nil
}

func (e indexEntry) id() [sha256.Size]byte { return sha256.Sum256([]byte(e.record)) }

// lookup finds out which index entries have no file. git lists the entries of a
// directory in a row, so one that is not there is looked up once.
type lookup struct {
	root       string
	missingDir string // the last one
}

func (l *lookup) missing(path string) (bool, error) {
	dir := filepath.Dir(path)
	if dir == l.missingDir {
		return true, nil
	}
	if _, err := lstat(l.root, dir); os.IsNotExist(err) {
		l.missingDir = dir
		return true, nil
	}
	_, err := lstat(l.root, path)
	if os.IsNotExist(err) {
		return true, nil
	}
	return false, err
}
