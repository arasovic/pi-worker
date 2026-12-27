package pipin

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/arasovic/pi-worker/internal/piversion"
)

// Site is one place that records a Pi version.
type Site struct {
	Path    string // relative to the repository root
	Line    int    // counted from 1
	Version string

	start, end int // the bytes of Version in the line
}

// findSites returns the site of the Go constant and then those of the Markdown
// files, in walk order. It walks the tree so that it needs no git.
func findSites(root string) ([]Site, error) {
	constant, err := constantSite(root)
	if err != nil {
		return nil, err
	}
	sites := []Site{constant}
	// This file records what probes of the Pi surface observed, including
	// older versions. Rewriting it would falsify that record.
	observations := filepath.Join(root, "docs", "pi-cli-surface.md")
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && skippedDirectory(root, path, entry.Name()):
			return filepath.SkipDir
		case entry.IsDir() || !strings.HasSuffix(entry.Name(), ".md") || path == observations:
			return nil
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		sites = append(sites, markdownSites(relative, strings.Split(string(data), "\n"))...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return sites, nil
}

// skippedDirectory reports whether the walk leaves out a directory. The
// .pi-worker and .worktrees directories at the root hold linked checkouts that
// git ignores. A directory of that name further down is still read.
func skippedDirectory(root, path, name string) bool {
	switch name {
	case ".git", "node_modules", "dist":
		return true
	case ".pi-worker", ".worktrees":
		return path == filepath.Join(root, name)
	}
	return false
}

// constantSite finds the declaration of VerifiedVersion, which is the line with
// that name and a quoted assignment after it.
func constantSite(root string) (Site, error) {
	data, err := os.ReadFile(filepath.Join(root, versionGoPath))
	if err != nil {
		return Site{}, fmt.Errorf("read %s: %w", versionGoPath, err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		_, afterName, named := strings.Cut(line, "VerifiedVersion")
		_, value, assigned := strings.Cut(afterName, `= "`)
		if !named || !assigned {
			continue
		}
		version, _, closed := strings.Cut(value, `"`)
		if !closed {
			return Site{}, fmt.Errorf("%s:%d: VerifiedVersion assignment has no closing quote", versionGoPath, i+1)
		}
		if !piversion.ValidSemanticVersion(version) {
			return Site{}, fmt.Errorf("%s:%d: VerifiedVersion is %q, which is not a bare semantic version", versionGoPath, i+1, version)
		}
		start := len(line) - len(value)
		return Site{Path: versionGoPath, Line: i + 1, Version: version, start: start, end: start + len(version)}, nil
	}
	return Site{}, fmt.Errorf("%s: no VerifiedVersion constant declared", versionGoPath)
}
