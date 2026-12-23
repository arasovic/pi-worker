package gitchange

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"os"
	"path/filepath"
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
		return rules, fmt.Errorf("stat %s: %w", rules.excludePath, err)
	}
	if rules.excludesFile, err = gitConfigValue(ctx, root, "core.excludesFile"); err != nil {
		return rules, fmt.Errorf("git config core.excludesFile: %w", err)
	}
	rules.excludesFilePath = resolveExcludesFile(root, rules.excludesFile)
	if rules.excludesFilePath != "" {
		if rules.excludes, err = statMetadata(rules.excludesFilePath); err != nil {
			return rules, fmt.Errorf("stat %s: %w", rules.excludesFilePath, err)
		}
	}
	rules.tree, err = snapshotTreeRules(ctx, root)
	return rules, err
}

// drifted looks at the files chosen before the run, so a changed
// configuration cannot point it elsewhere.
func (r ignoreRules) drifted(ctx context.Context, root string) (bool, error) {
	exclude, err := statMetadata(r.excludePath)
	if err != nil || !exclude.equal(r.exclude) {
		return true, err
	}
	excludesFile, err := gitConfigValue(ctx, root, "core.excludesFile")
	if err != nil || excludesFile != r.excludesFile {
		return true, err
	}
	if r.excludesFilePath != "" {
		excludes, err := statMetadata(r.excludesFilePath)
		if err != nil || !excludes.equal(r.excludes) {
			return true, err
		}
	}
	tree, err := snapshotTreeRules(ctx, root)
	return err != nil || !maps.Equal(tree, r.tree), err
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
	absent      bool
	hashed      bool
	contentHash [sha256.Size]byte
}

// snapshotTreeRules asks git for the .gitignore files instead of walking the
// tree, so nested repositories are never entered. The third listing finds a
// file that ignores itself, whose rules still apply to its neighbours.
func snapshotTreeRules(ctx context.Context, root string) (map[string]ruleStamp, error) {
	listings := [][]string{
		{"ls-files", "-z", "--", ":(glob)**/.gitignore"},
		{"ls-files", "--others", "--exclude-standard", "-z", "--", ":(glob)**/.gitignore"},
		{"ls-files", "--others", "--ignored", "--exclude-standard", "-z", "--", ":(glob)**/.gitignore"},
	}
	rules := map[string]ruleStamp{}
	for _, args := range listings {
		out, err := gitexec.Run(ctx, root, args...)
		if err != nil {
			return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
		}
		for _, path := range nulSplit(out) {
			stamp, err := stampRuleFile(root, path)
			if err != nil {
				return nil, err
			}
			rules[path] = stamp
		}
	}
	return rules, nil
}

func stampRuleFile(root, path string) (ruleStamp, error) {
	info, err := os.Lstat(filepath.Join(root, path))
	if os.IsNotExist(err) {
		return ruleStamp{absent: true}, nil
	}
	if err != nil {
		return ruleStamp{}, fmt.Errorf("stat %s: %w", path, err)
	}
	hash, hashed, err := hashPathContent(root, path, info)
	return ruleStamp{contentHash: hash, hashed: hashed}, err
}

// gitPath resolves a path inside the git directory the way git does.
func gitPath(ctx context.Context, root, name string) (string, error) {
	out, err := gitexec.Run(ctx, root, "rev-parse", "--git-path", name)
	if err != nil {
		return "", fmt.Errorf("git rev-parse --git-path %s: %w", name, err)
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
