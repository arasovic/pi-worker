package gitchange

import (
	"fmt"
	"strconv"
	"strings"
)

// nulSplit returns the fields of git's -z output, which carries paths
// literally.
func nulSplit(out string) []string {
	var parts []string
	for _, part := range strings.Split(out, "\x00") {
		if part != "" {
			parts = append(parts, part)
		}
	}
	return parts
}

// nonEmptyLines splits on newlines without a line length limit, so a very long
// stash subject does not cut the list short.
func nonEmptyLines(out string) []string {
	lines := []string{}
	for _, line := range strings.Split(out, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines
}

// entryKind is what git has at a path, in a commit or in the work tree.
type entryKind int

const (
	entryNone entryKind = iota
	entryFile           // or a symbolic link
	entrySubmodule
)

// entryKindOf reads a file mode as git prints it.
func entryKindOf(mode string) entryKind {
	switch mode {
	case "000000":
		return entryNone
	case "160000":
		return entrySubmodule
	default:
		return entryFile
	}
}

// rawChange is one path of git diff --raw, from the commit to the work tree.
type rawChange struct {
	path     string
	from, to entryKind
}

// parseRaw reads git diff --raw -z, which has two fields per path, ":mode mode
// object object status" and the path. rest is the output of a second format,
// which git prints after all of them.
func parseRaw(out string) (changes []rawChange, rest string, err error) {
	for strings.HasPrefix(out, ":") {
		info, tail, _ := strings.Cut(out[1:], "\x00")
		path, tail, _ := strings.Cut(tail, "\x00")
		modes := strings.Fields(info)
		if len(modes) != 5 || path == "" {
			return nil, "", fmt.Errorf("malformed raw diff record %q", info)
		}
		changes = append(changes, rawChange{path, entryKindOf(modes[0]), entryKindOf(modes[1])})
		out = tail
	}
	return changes, out, nil
}

// parseNumstatTracked reads git diff --numstat --no-renames -z, one
// "added TAB deleted TAB path" record per path.
func parseNumstatTracked(out string) ([]FileChange, error) {
	tracked := []FileChange{}
	for _, record := range nulSplit(out) {
		f, err := parseNumstatRecord(record)
		if err != nil {
			return nil, fmt.Errorf("diff record %q: %w", record, err)
		}
		if f.Path == "" {
			return nil, fmt.Errorf("diff record %q: missing path", record)
		}
		tracked = append(tracked, f)
	}
	return tracked, nil
}

// parseNumstatNoIndex reads the two-path form. The counts come first, then the
// two compared paths as fields of their own. The second is the file.
func parseNumstatNoIndex(out string) (FileChange, error) {
	fields := strings.Split(out, "\x00")
	if len(fields) < 3 || fields[0] == "" {
		return FileChange{}, fmt.Errorf("unparseable no-index record")
	}
	f, err := parseNumstatRecord(fields[0])
	if err != nil {
		return FileChange{}, err
	}
	if f.Path != "" {
		return FileChange{}, fmt.Errorf("unexpected count tail %q", f.Path)
	}
	if f.Path = fields[len(fields)-2]; f.Path == "" {
		return FileChange{}, fmt.Errorf("missing compared path")
	}
	return f, nil
}

// parseNumstatRecord splits one record. git prints "-" for both counts of a
// binary file.
func parseNumstatRecord(record string) (FileChange, error) {
	added, rest, ok := strings.Cut(record, "\t")
	if !ok {
		return FileChange{}, fmt.Errorf("missing added count")
	}
	deleted, path, ok := strings.Cut(rest, "\t")
	if !ok {
		return FileChange{}, fmt.Errorf("missing deleted count")
	}
	f := FileChange{Path: path}
	if added == "-" && deleted == "-" {
		f.Binary = true
		return f, nil
	}
	var err error
	if f.Added, err = strconv.Atoi(added); err != nil {
		return FileChange{}, fmt.Errorf("added count %q", added)
	}
	if f.Deleted, err = strconv.Atoi(deleted); err != nil {
		return FileChange{}, fmt.Errorf("deleted count %q", deleted)
	}
	return f, nil
}

// parseOthers returns the untracked and the ignored files of git status
// --porcelain -z. An entry that ends in a slash is a directory that git did
// not look into.
func parseOthers(out string) []string {
	var files []string
	for _, entry := range nulSplit(out) {
		code, path, _ := strings.Cut(entry, " ")
		if (code == "??" || code == "!!") && !strings.HasSuffix(path, "/") {
			files = append(files, path)
		}
	}
	return files
}

// indexEntry is one entry of the index.
type indexEntry struct {
	record string // as git prints it
	path   string
	kind   entryKind
	mark   string // skip-worktree or assume-unchanged, else empty
}

// parseIndexEntry reads "tag mode object stage TAB path" from git ls-files -v
// -s. The tag is S for an entry marked skip-worktree, and a lower case letter
// for one marked assume-unchanged. An s is both.
func parseIndexEntry(record string) (indexEntry, error) {
	info, path, _ := strings.Cut(record, "\t")
	fields := strings.Fields(info)
	if len(fields) != 4 || path == "" {
		return indexEntry{}, fmt.Errorf("malformed ls-files record %q", record)
	}
	entry := indexEntry{record: record, path: path, kind: entryKindOf(fields[1])}
	switch tag := fields[0]; {
	case tag == "S", tag == "s":
		entry.mark = "skip-worktree"
	case tag != strings.ToUpper(tag):
		entry.mark = "assume-unchanged"
	}
	return entry, nil
}
