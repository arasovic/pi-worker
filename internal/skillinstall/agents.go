package skillinstall

import (
	"cmp"
	_ "embed" // for agentsJSON
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const skillName = "pi-worker"

// agentsJSON lists the coding agents that the skills tool knows, and where each
// one looks for skills. npm/scripts/extract-skills-rules.mjs writes it.
//
//go:embed agents.json
var agentsJSON []byte

// agent is one coding agent.
type agent struct {
	// UsesUniversalTarget is set for an agent that reads ~/.agents/skills. Its
	// Rule does not count.
	UsesUniversalTarget bool          `json:"usesUniversalTarget"`
	Rule                directoryRule `json:"rule"`
}

// directoryRule says which directory holds the skills of an agent.
type directoryRule struct {
	Kind       string   `json:"kind"`
	Path       string   `json:"path"`
	Variable   string   `json:"variable"`
	Candidates []string `json:"candidates"`
	Fallback   string   `json:"fallback"`
	Suffix     string   `json:"suffix"`
}

// directory returns the directory, or "" for an agent that has none outside a
// project.
func (r directoryRule) directory(home string) (string, error) {
	switch r.Kind {
	case "home-relative":
		return filepath.Join(home, r.Path), nil
	case "config-home-relative":
		return filepath.Join(cmp.Or(os.Getenv("XDG_CONFIG_HOME"), filepath.Join(home, ".config")), r.Path), nil
	case "environment-or-home":
		base := cmp.Or(strings.TrimSpace(os.Getenv(r.Variable)), filepath.Join(home, r.Fallback))
		return filepath.Join(base, r.Suffix), nil
	case "first-existing-home-relative":
		base := r.Fallback
		if i := slices.IndexFunc(r.Candidates, func(name string) bool {
			_, err := os.Stat(filepath.Join(home, name))
			return err == nil
		}); i >= 0 {
			base = r.Candidates[i]
		}
		return filepath.Join(home, base, r.Suffix), nil
	case "no-global-target":
		return "", nil
	}
	return "", fmt.Errorf("unknown rule %q", r.Kind)
}

// skillPlaces returns every path at which a coding agent can find this skill in
// all projects, sorted.
func skillPlaces() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	var list struct {
		Agents []agent `json:"agents"`
	}
	if err := json.Unmarshal(agentsJSON, &list); err != nil {
		return nil, fmt.Errorf("decode the list of coding agents: %w", err)
	}
	directories := []string{filepath.Join(home, ".agents", "skills")}
	for _, agent := range list.Agents {
		if agent.UsesUniversalTarget {
			continue
		}
		directory, err := agent.Rule.directory(home)
		if err != nil {
			return nil, fmt.Errorf("read the list of coding agents: %w", err)
		}
		if directory != "" {
			directories = append(directories, directory)
		}
	}
	places := make([]string, 0, len(directories))
	for _, directory := range directories {
		place, err := filepath.Abs(filepath.Join(directory, skillName))
		if err != nil {
			return nil, err
		}
		places = append(places, place)
	}
	slices.Sort(places)
	return slices.Compact(places), nil
}
