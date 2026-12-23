package releasenotice

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// versionFormat prints a module path and the version the build selects for it.
// A replaced module prints the path and version of its replacement after its
// own path, so the answer has two fields only without a replace directive.
const versionFormat = "{{.Path}} {{if .Replace}}{{.Replace.Path}} {{.Replace.Version}}{{else}}{{.Version}}{{end}}"

// errNoSelectedVersion keeps a blank version out of the notices.
var errNoSelectedVersion = errors.New("no version selected by the go build")

// SelectedVersions returns the version the build selects for every module in
// Inventory. The go command answers for the module of the working directory,
// and a module it does not answer for is an error.
func SelectedVersions() (map[string]string, error) {
	return selectedVersions(context.Background(), runGo, inventoryModules())
}

func inventoryModules() []string {
	modules := make([]string, len(fixedInventory))
	for i, dep := range fixedInventory {
		modules[i] = dep.Module
	}
	return modules
}

func selectedVersions(ctx context.Context, run goCommand, modules []string) (map[string]string, error) {
	versions := make(map[string]string, len(modules))
	if len(modules) == 0 {
		return versions, nil
	}
	root, err := moduleRoot()
	if err != nil {
		return nil, err
	}
	args := append([]string{"list", "-m", "-f", versionFormat}, modules...)
	listed, err := run(ctx, root, args...)
	if err != nil {
		return nil, fmt.Errorf("%w: go %s in %s failed: %v: %s",
			errNoSelectedVersion, strings.Join(args, " "), root, err, goComplaint(listed.stderr))
	}
	selected := parseSelections(listed.stdout)
	for _, module := range modules {
		selection, ok := selected[module]
		if !ok {
			return nil, fmt.Errorf("%w: module %s is not in the build list of %s: go %s answered: %s",
				errNoSelectedVersion, module, root, strings.Join(args, " "), goComplaint(listed.stderr))
		}
		if err := selection.check(module, root); err != nil {
			return nil, err
		}
		versions[module] = selection.version
	}
	return versions, nil
}

// moduleSelection is what the go command answered for one module.
type moduleSelection struct {
	replacementPath string // empty without a replace directive
	version         string
}

// check refuses a selection that the notices cannot describe.
func (s moduleSelection) check(module, root string) error {
	switch {
	case s.replacementPath != "" && s.version == "":
		return fmt.Errorf("%w: module %s is replaced by the local directory %s by a replace directive, for which the go command selects no version",
			errNoSelectedVersion, module, s.replacementPath)
	case s.replacementPath != "" && s.replacementPath != module:
		return fmt.Errorf("%w: module %s is replaced by %s, a different module, by a replace directive, whose license lives under another module's cache directory",
			errNoSelectedVersion, module, s.replacementPath)
	case s.version == "":
		return fmt.Errorf("%w: module %s was reported with an empty version by go in %s",
			errNoSelectedVersion, module, root)
	}
	return nil
}

// parseSelections reads the lines that versionFormat prints. Only the path of a
// local replacement can hold spaces, so every field between the module path and
// the version belongs to it.
func parseSelections(stdout string) map[string]moduleSelection {
	selected := make(map[string]moduleSelection)
	for _, line := range strings.Split(stdout, "\n") {
		fields := strings.Split(line, " ")
		if len(fields) < 2 || fields[0] == "" {
			continue
		}
		selected[fields[0]] = moduleSelection{
			replacementPath: strings.Join(fields[1:len(fields)-1], " "),
			version:         fields[len(fields)-1],
		}
	}
	return selected
}

// selectedVersion returns the resolved version of module.
func selectedVersion(versions map[string]string, module string) (string, error) {
	version, ok := versions[module]
	if !ok || version == "" {
		return "", fmt.Errorf("%w: module %s", errNoSelectedVersion, module)
	}
	return version, nil
}
