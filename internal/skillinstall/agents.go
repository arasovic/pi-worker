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
	// other fields do not count.
	UsesUniversalTarget bool          `json:"usesUniversalTarget"`
	Rule                directoryRule `json:"rule"`
	// The agent is on this machine when one of these paths exists.
	Detector struct {
		Paths []directoryRule `json:"paths"`
	} `json:"detector"`
}

// directoryRule says which directory holds the skills of an agent, or shows that
// the agent is there.
type directoryRule struct {
	Kind       string   `json:"kind"`
	Path       string   `json:"path"`
	Variable   string   `json:"variable"`
	Candidates []string `json:"candidates"`
	Fallback   string   `json:"fallback"`
	Suffix     string   `json:"suffix"`
}

// directory returns the directory, or "" for a rule that names none outside a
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
		if i := slices.IndexFunc(r.Candidates, func(name string) bool { return exists(filepath.Join(home, name)) }); i >= 0 {
			base = r.Candidates[i]
		}
		return filepath.Join(home, base, r.Suffix), nil
	case "absolute":
		return r.Path, nil
	case "no-global-target", "cwd-relative":
		return "", nil
	}
	return "", fmt.Errorf("unknown rule %q", r.Kind)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// place returns where the agent looks for this skill, or "" when that is only in
// projects, and whether the agent is on this machine.
func (a agent) place(home string) (path string, present bool, err error) {
	directory, err := a.Rule.directory(home)
	if err != nil || directory == "" {
		return "", false, err
	}
	for _, rule := range a.Detector.Paths {
		sign, err := rule.directory(home)
		if err != nil {
			return "", false, err
		}
		present = present || sign != "" && exists(sign)
	}
	path, err = filepath.Abs(filepath.Join(directory, skillName))
	return path, present, err
}

// canonicalPlace returns where the skill itself goes. Many agents look there, and
// the others get a link to it.
func canonicalPlace(home string) string {
	return filepath.Join(home, ".agents", "skills", skillName)
}

// skillPlaces returns every path at which a coding agent looks for this skill in
// all projects. The value says whether the skill belongs there, which is so for
// the canonical place and for the agents on this machine.
func skillPlaces(home string) (map[string]bool, error) {
	var list struct {
		Agents []agent `json:"agents"`
	}
	if err := json.Unmarshal(agentsJSON, &list); err != nil {
		return nil, fmt.Errorf("decode the list of coding agents: %w", err)
	}
	places := map[string]bool{canonicalPlace(home): true}
	for _, agent := range list.Agents {
		if agent.UsesUniversalTarget {
			continue
		}
		path, present, err := agent.place(home)
		if err != nil {
			return nil, fmt.Errorf("read the list of coding agents: %w", err)
		}
		if path != "" {
			places[path] = places[path] || present
		}
	}
	return places, nil
}
