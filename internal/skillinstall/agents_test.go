package skillinstall

import (
	"path/filepath"
	"testing"
)

func TestSkillPlaces(t *testing.T) {
	home := newHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", " "+filepath.Join(home, "claude")+" ")
	t.Setenv("HERMES_DATA_DIR_SUFFIX", "-two")
	t.Setenv("HERMES_HOME", "hermes")
	t.Setenv("OPENCLAW_HOME", "~/claw")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	for _, directory := range []string{".astrbot", ".claude", ".gemini", ".hermes-two", "claude", "claw", "claw/.openclaw", "config", "config/goose"} {
		makeDir(t, filepath.Join(home, directory))
	}
	places := skillPlaces(home)
	for _, test := range []struct {
		directory      string
		listed, needed bool
	}{
		{".agents/skills", true, true},
		{".astrbot/data/skills", true, true},
		{".claude/skills", false, false},
		{"claude/skills", true, true},          // moved by a variable
		{"claw/.openclaw/skills", true, true},  // moved by a variable that starts with ~/
		{".hermes-two/skills", true, true},     // a relative path in the variable does not count, a suffix does
		{".bob/skills", true, false},           // not on this machine
		{".gemini/config/skills", true, false}, // Gemini CLI alone does not look there
		{"config/goose/skills", true, false},   // Goose looks in .agents/skills
	} {
		needed, listed := places[filepath.Join(home, test.directory, skillName)]
		if listed != test.listed || needed != test.needed {
			t.Errorf("%s: listed = %v, needed = %v, want %v, %v", test.directory, listed, needed, test.listed, test.needed)
		}
	}
	makeDir(t, filepath.Join(home, ".gemini", "antigravity"))
	if !skillPlaces(home)[filepath.Join(home, ".gemini", "config", "skills", skillName)] {
		t.Error("Antigravity does not get the skill")
	}
}

func TestAgentDirectories(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/claude")
	t.Setenv("HERMES_DATA_DIR_SUFFIX", "-two")
	times := map[string]int{}
	for _, directory := range AgentDirectories() {
		times[directory]++
	}
	for directory, want := range map[string]int{
		"~/.agents/skills":        1,
		"~/.claude/skills":        1,
		"~/.gemini/config/skills": 1, // of an agent with several signs
		"~/.hermes/skills":        1,
		"~/.zencoder/skills":      0, // of an agent that looks in ~/.agents/skills now
	} {
		if times[directory] != want {
			t.Errorf("%s is there %d times, want %d", directory, times[directory], want)
		}
	}
}
