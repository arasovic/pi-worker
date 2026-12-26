package skillinstall

import (
	"path/filepath"
	"testing"
)

func TestSkillPlaces(t *testing.T) {
	home := newHome(t)
	t.Setenv("CLAUDE_CONFIG_DIR", " "+filepath.Join(home, "claude")+" ")
	t.Setenv("HERMES_HOME", "hermes")
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	for _, directory := range []string{".astrbot", ".claude", ".gemini", ".hermes", "claude", "config", "config/goose"} {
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
		{".hermes/skills", true, true},         // a relative path in the variable does not count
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
