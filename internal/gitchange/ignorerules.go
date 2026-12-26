package gitchange

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/arasovic/pi-worker/internal/gitexec"
)

// ignoreRules identifies every file whose rules decide which untracked paths
// git lists. A run that changes one could hide what it wrote.
type ignoreRules struct {
	excludePath string // the repository's info/exclude
	exclude     metadataStamp

	excludesFile     string // core.excludesFile, empty when unset
	excludesFilePath string // the file it resolves to, empty when none
	excludes         metadataStamp

	tree map[string]ruleStamp // the .gitignore files in the work tree
}

func snapshotIgnoreRules(ctx context.Context, root string) (ignoreRules, error) {
	var rules ignoreRules
	var err error
	if rules.excludePath, err = gitPath(ctx, root, "info/exclude"); err != nil {
		return rules, err
	}
	if rules.exclude, err = statMetadata(rules.excludePath); err != nil {
		return rules, err
	}
	if rules.excludesFile, err = excludesFileSetting(ctx, root); err != nil {
		return rules, err
	}
	rules.excludesFilePath = resolveExcludesFile(root, rules.excludesFile)
	if rules.excludesFilePath != "" {
		if rules.excludes, err = statMetadata(rules.excludesFilePath); err != nil {
			return rules, err
		}
	}
	rules.tree, err = snapshotTreeRules(ctx, root)
	return rules, err
}

// changed names the first input that is not what it was before the run, or
// returns "". It looks at the files chosen before the run, so a changed
// configuration cannot point it elsewhere.
func (r ignoreRules) changed(ctx context.Context, root string) (string, error) {
	if exclude, err := statMetadata(r.excludePath); err != nil || !exclude.equal(r.exclude) {
		return "info/exclude", err
	}
	if value, err := excludesFileSetting(ctx, root); err != nil || value != r.excludesFile {
		return "core.excludesFile", err
	}
	if r.excludesFilePath != "" {
		if excludes, err := statMetadata(r.excludesFilePath); err != nil || !excludes.equal(r.excludes) {
			return strconv.Quote(r.excludesFilePath), err
		}
	}
	tree, err := snapshotTreeRules(ctx, root)
	if err != nil {
		return "", err
	}
	if moved := movedPaths(r.tree, tree); len(moved) > 0 {
		return strconv.Quote(moved[0]), nil
	}
	return "", nil
}

// metadataStamp identifies a file outside the work tree without reading it.
// The change time catches a rewrite with a restored modification time, on the
// platforms that have one.
type metadataStamp struct {
	absent     bool
	size       int64
	modTime    time.Time
	mode       os.FileMode
	changeTime time.Time
}

func statMetadata(path string) (metadataStamp, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return metadataStamp{absent: true}, nil
	}
	if err != nil {
		return metadataStamp{}, err
	}
	return metadataStamp{size: info.Size(), modTime: info.ModTime(), mode: info.Mode(), changeTime: statusChangeTime(info)}, nil
}

func (s metadataStamp) equal(o metadataStamp) bool {
	return s.absent == o.absent && s.size == o.size && s.modTime.Equal(o.modTime) && s.mode == o.mode && s.changeTime.Equal(o.changeTime)
}

// ruleStamp identifies a .gitignore by its content, which is its rules, so a
// file that was only touched does not count as changed.
type ruleStamp struct {
	absent bool
	hash   [sha256.Size]byte
}

// snapshotTreeRules asks git which .gitignore files it reads. A file that is
// itself ignored is one of them, because its rules apply to its neighbours. A
// file in an ignored directory is not. git status tells the two apart, while
// ls-files --directory misses some of the first kind with git 2.25 and older.
//
// On a file system that ignores case git reads a .GITIGNORE too. A hook of
// git --literal-pathspecs has that option in its environment, and the pattern
// would then be the name of a file, so both commands turn the option off.
func snapshotTreeRules(ctx context.Context, root string) (map[string]ruleStamp, error) {
	const ruleFiles = ":(glob,icase)**/.gitignore"
	tracked, err := gitexec.Run(ctx, root, "--no-literal-pathspecs", "ls-files", "-z", "--", ruleFiles)
	if err != nil {
		return nil, err
	}
	others, err := gitexec.Run(ctx, root, "--no-literal-pathspecs", "status",
		"--porcelain", "-z", "--untracked-files=all", "--ignored=matching", "--", ruleFiles)
	if err != nil {
		return nil, err
	}
	rules := map[string]ruleStamp{}
	for _, path := range append(nulSplit(tracked), parseOthers(others)...) {
		if rules[path], err = stampRuleFile(root, path); err != nil {
			return nil, err
		}
	}
	return rules, nil
}

func stampRuleFile(root, path string) (ruleStamp, error) {
	info, err := lstat(root, path)
	if os.IsNotExist(err) {
		return ruleStamp{absent: true}, nil
	}
	if err != nil {
		return ruleStamp{}, err
	}
	hash, err := hashPathContent(root, path, info)
	return ruleStamp{hash: hash}, err
}

// gitPath resolves a path inside the git directory the way git does.
func gitPath(ctx context.Context, root, name string) (string, error) {
	out, err := gitexec.Run(ctx, root, "rev-parse", "--git-path", name)
	if err != nil {
		return "", err
	}
	path := strings.TrimSpace(out)
	if path == "" {
		return "", fmt.Errorf("git rev-parse --git-path %s: empty path", name)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	return path, nil
}

// excludesFileSetting returns core.excludesFile, or "" when it is unset.
func excludesFileSetting(ctx context.Context, root string) (string, error) {
	out, err := gitexec.Run(ctx, root, "config", "--get", "core.excludesFile")
	value := strings.TrimSpace(out)
	if value == "" && exitedOne(err) {
		return "", nil
	}
	return value, err
}

// resolveExcludesFile returns the file git reads for core.excludesFile, or its
// default when unset, and "" when neither can be named.
func resolveExcludesFile(root, value string) string {
	home := os.Getenv("HOME")
	if rest, underHome := strings.CutPrefix(value, "~/"); underHome {
		if home == "" {
			return ""
		}
		return filepath.Join(home, rest)
	}
	switch {
	case filepath.IsAbs(value):
		return filepath.Clean(value)
	case value != "":
		return filepath.Join(root, value)
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(xdg, "git", "ignore")
	}
	if home != "" {
		return filepath.Join(home, ".config", "git", "ignore")
	}
	return ""
}
