// Package pipin keeps the verified Pi version in step with the release pin in
// compat/pi/package.json. The manifest is the source. The VerifiedVersion
// constant of internal/piversion and the mentions in Markdown files are checked
// against it and rewritten from it.
package pipin

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/arasovic/pi-worker/internal/piversion"
)

const (
	piPackage     = "@earendil-works/pi-coding-agent" // the dependency that carries the pin
	pinPath       = "compat/pi/package.json"
	versionGoPath = "internal/piversion/version.go"
)

// ReadPin returns the Pi version that the manifest under root pins.
func ReadPin(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, pinPath))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", pinPath, err)
	}
	var manifest struct {
		Dependencies map[string]string `json:"dependencies"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return "", fmt.Errorf("parse %s: %w", pinPath, err)
	}
	version, ok := manifest.Dependencies[piPackage]
	if !ok {
		return "", fmt.Errorf("%s: dependency %q is missing", pinPath, piPackage)
	}
	if !piversion.ValidSemanticVersion(version) {
		return "", fmt.Errorf("%s: dependency %q is %q, which is not a bare semantic version", pinPath, piPackage, version)
	}
	return version, nil
}

// Check returns one report line for every site that disagrees with the pin.
func Check(root string) ([]string, error) {
	pin, stale, err := staleSites(root)
	if err != nil {
		return nil, err
	}
	var reports []string
	for _, site := range stale {
		reports = append(reports, fmt.Sprintf("%s:%d: version %s, pin is %s", site.Path, site.Line, site.Version, pin))
	}
	return reports, nil
}

// Write sets every stale site to the pin and returns those sites.
func Write(root string) ([]Site, error) {
	pin, stale, err := staleSites(root)
	if err != nil {
		return nil, err
	}
	// The sites of one file are next to each other.
	for rest := stale; len(rest) > 0; {
		path := rest[0].Path
		count := slices.IndexFunc(rest, func(site Site) bool { return site.Path != path })
		if count < 0 {
			count = len(rest)
		}
		if err := rewrite(root, path, rest[:count], pin); err != nil {
			return nil, err
		}
		rest = rest[count:]
	}
	return stale, nil
}

// staleSites returns the pin and the sites that record another version.
func staleSites(root string) (string, []Site, error) {
	pin, err := ReadPin(root)
	if err != nil {
		return "", nil, err
	}
	sites, err := findSites(root)
	if err != nil {
		return "", nil, err
	}
	return pin, slices.DeleteFunc(sites, func(site Site) bool { return site.Version == pin }), nil
}

// rewrite puts pin at the sites of one file and keeps every other byte. The
// sites are in scan order, so going from the last one keeps the offsets of
// those still to do.
func rewrite(root, path string, sites []Site, pin string) error {
	data, err := os.ReadFile(filepath.Join(root, path))
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")
	for _, site := range slices.Backward(sites) {
		if site.Line > len(lines) {
			return fmt.Errorf("%s:%d: line out of range", path, site.Line)
		}
		line := lines[site.Line-1]
		if site.end > len(line) || line[site.start:site.end] != site.Version {
			return fmt.Errorf("%s:%d: line changed since it was scanned; refusing to rewrite", path, site.Line)
		}
		lines[site.Line-1] = line[:site.start] + pin + line[site.end:]
	}
	return os.WriteFile(filepath.Join(root, path), []byte(strings.Join(lines, "\n")), 0o644)
}
