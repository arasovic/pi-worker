// Package releasenotice renders THIRD_PARTY_NOTICES, the license texts of the
// modules that a release archive bundles.
package releasenotice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Dependency is a module in the release archives and the license files that the
// notices reproduce. Its version is the one the build selects.
type Dependency struct {
	Module       string
	Targets      []string
	LicenseFiles []string
}

var fixedInventory = []Dependency{
	{Module: "github.com/shirou/gopsutil/v4", Targets: []string{"darwin", "linux"}, LicenseFiles: []string{"LICENSE"}},
	{Module: "golang.org/x/sys", Targets: []string{"darwin", "linux"}, LicenseFiles: []string{"LICENSE", "PATENTS"}},
	{Module: "github.com/tklauser/go-sysconf", Targets: []string{"darwin", "linux"}, LicenseFiles: []string{"LICENSE"}},
	{Module: "github.com/ebitengine/purego", Targets: []string{"darwin"}, LicenseFiles: []string{"LICENSE"}},
	{Module: "github.com/tklauser/numcpus", Targets: []string{"linux"}, LicenseFiles: []string{"LICENSE"}},
	{Module: "golang.org/x/term", Targets: []string{"darwin", "linux"}, LicenseFiles: []string{"LICENSE", "PATENTS"}},
}

// Inventory returns a copy of the modules in the release archives.
func Inventory() []Dependency {
	inventory := slices.Clone(fixedInventory)
	for i, dep := range inventory {
		inventory[i].Targets = slices.Clone(dep.Targets)
		inventory[i].LicenseFiles = slices.Clone(dep.LicenseFiles)
	}
	return inventory
}

const preamble = "# Third-Party Notices\n\n" +
	"Pi Worker release archives bundle the modules listed below. Every `###` block\n" +
	"reproduces an upstream license file verbatim. Placeholder text inside those\n" +
	"blocks, such as the `[yyyy] [name of copyright owner]` line in an Apache-2.0\n" +
	"appendix, is part of the upstream file and is intentionally left unchanged.\n\n" +
	"This file is generated. Run `go run ./tools/notices --write THIRD_PARTY_NOTICES`\n" +
	"instead of editing it by hand.\n\n"

// Render returns the notice document, with the license files read from
// moduleCache.
func Render(moduleCache string) ([]byte, error) {
	return render(moduleCache, runGo)
}

func render(moduleCache string, run goCommand) ([]byte, error) {
	versions, err := selectedVersions(context.Background(), run, inventoryModules())
	if err != nil {
		return nil, err
	}
	var sections []string
	for _, dep := range fixedInventory {
		version, err := selectedVersion(versions, dep.Module)
		if err != nil {
			return nil, err
		}
		section, err := renderSection(moduleCache, version, dep)
		if err != nil {
			return nil, err
		}
		sections = append(sections, section)
	}
	return []byte(preamble + strings.Join(sections, "\n")), nil
}

// renderSection renders the heading of one module and its license files.
func renderSection(moduleCache, version string, dep Dependency) (string, error) {
	var blocks []string
	for _, name := range dep.LicenseFiles {
		data, err := os.ReadFile(filepath.Join(moduleCache, filepath.FromSlash(dep.Module+"@"+version), name))
		if err != nil {
			return "", fmt.Errorf("read %s %s %s: %w", dep.Module, version, name, err)
		}
		if !bytes.HasSuffix(data, []byte("\n")) {
			data = append(data, '\n')
		}
		blocks = append(blocks, fmt.Sprintf("### %s\n\n%s", name, data))
	}
	return fmt.Sprintf("## %s %s\nTargets: %s\n\n%s",
		dep.Module, version, strings.Join(dep.Targets, ", "), strings.Join(blocks, "\n")), nil
}

// Verify checks that content is what Render returns.
func Verify(content []byte, moduleCache string) error {
	expected, err := Render(moduleCache)
	if err != nil {
		return err
	}
	if !bytes.Equal(content, expected) {
		return errors.New("third party notices differ from rendered output")
	}
	return nil
}
