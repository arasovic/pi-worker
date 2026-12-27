package skillinstall

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const skillName = "pi-worker"

// agent is a coding agent with a directory of its own for skills.
type agent struct {
	home     string // the directory of the agent, below the home directory
	suffix   string // the environment variable whose value is appended to home
	variable string // the environment variable that names another one
	skills   string // the directory for skills below it, "skills" when empty
	sign     string // what below it shows that the agent is there, itself when empty
}

// agents are the coding agents that do not look in ~/.agents/skills. One with
// older names, several signs or several variables has several entries. The list
// follows https://github.com/vercel-labs/skills/blob/main/docs/agents.md, and
// the workflow agent-list.yml reports a difference.
var agents = []agent{
	{home: ".adal"},
	{home: ".aider-desk"},
	{home: ".astrbot", variable: "ASTRBOT_ROOT", skills: "data/skills"},
	{home: ".bob"},
	{home: ".claude", variable: "CLAUDE_CONFIG_DIR"},
	{home: ".clawdbot"},
	{home: ".codeartsdoer"},
	{home: ".codebuddy"},
	{home: ".codemaker"},
	{home: ".continue"},
	{home: ".gemini", skills: "config/skills", sign: "antigravity"},
	{home: ".gemini", skills: "config/skills", sign: "antigravity-ide"},
	{home: ".gemini", skills: "config/skills", sign: "config/config.json"},
	{home: ".gemini", skills: "config/skills", sign: "config/skills"},
	{home: ".hermes", suffix: "HERMES_DATA_DIR_SUFFIX", variable: "HERMES_HOME"},
	{home: ".inferencesh"},
	{home: ".kode"},
	{home: ".lingma"},
	{home: ".moltbot"},
	{home: ".moxby"},
	{home: ".neovate"},
	{home: ".ona"},
	{home: ".openclaw", variable: "OPENCLAW_STATE_DIR"},
	{variable: "OPENCLAW_HOME", skills: ".openclaw/skills", sign: ".openclaw"},
	{home: ".snowflake/cortex"},
	{home: ".terramind"},
	{home: ".tinycloud"},
	{home: ".trae"},
	{home: ".trae-cn"},
}

// formerAgents are discontinued or look in ~/.agents/skills now. Versions up to
// 1.4.0 made a link in their own directories, or a copy, which gets old there.
var formerAgents = []agent{
	{home: ".augment"},
	{home: ".autohand", variable: "AUTOHAND_HOME"},
	{home: ".codeium/windsurf"},
	{home: ".codestudio"},
	{home: ".commandcode"},
	{home: ".config", variable: "XDG_CONFIG_HOME", skills: "devin/skills"},
	{home: ".config", variable: "XDG_CONFIG_HOME", skills: "goose/skills"},
	{home: ".config/crush"},
	{home: ".config/kimchi/harness"},
	{home: ".factory"},
	{home: ".forge"},
	{home: ".fx"},
	{home: ".grok", variable: "GROK_HOME"},
	{home: ".iflow"},
	{home: ".jazz"},
	{home: ".junie"},
	{home: ".kilocode"},
	{home: ".kiro"},
	{home: ".mcpjam"},
	{home: ".minimax"},
	{home: ".mux"},
	{home: ".openhands"},
	{home: ".pi/agent"},
	{home: ".pochi"},
	{home: ".posit/assistant"},
	{home: ".qoder"},
	{home: ".qoder-cn"},
	{home: ".qwen"},
	{home: ".reasonix"},
	{home: ".roo"},
	{home: ".rovodev"},
	{home: ".tabnine/agent"},
	{home: ".vibe", variable: "VIBE_HOME"},
	{home: ".zcode"},
	{home: ".zencoder"},
}

// directory returns the directory of the agent. OpenClaw and Hermes accept a
// value that starts with ~/, which a shell does not expand in quotes.
func (a agent) directory(home string) string {
	moved := strings.TrimSpace(os.Getenv(a.variable))
	if below, found := strings.CutPrefix(moved, "~/"); found {
		return filepath.Join(home, below)
	}
	if filepath.IsAbs(moved) {
		return moved
	}
	return filepath.Join(home, a.home+os.Getenv(a.suffix))
}

// place returns where the agent looks for this skill.
func (a agent) place(home string) string {
	return filepath.Join(a.directory(home), cmp.Or(a.skills, "skills"), skillName)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// canonicalPlace returns where the skill itself goes. Many agents look there, and
// the others get a link to it.
func canonicalPlace(home string) string {
	return filepath.Join(home, ".agents", "skills", skillName)
}

// AgentDirectories returns every directory in which a coding agent looks for
// skills, such as ~/.agents/skills, without the variables that move one.
func AgentDirectories() []string {
	directories := []string{filepath.Dir(canonicalPlace("~"))}
	for _, agent := range agents {
		agent.suffix, agent.variable = "", ""
		directories = append(directories, filepath.Dir(agent.place("~")))
	}
	slices.Sort(directories)
	return slices.Compact(directories)
}

// skillPlaces returns every path at which a coding agent looks for this skill in
// all projects. The value says whether the skill has to be there, which is so for
// the canonical place and for the agents on this machine that look only there.
func skillPlaces(home string) map[string]bool {
	places := map[string]bool{}
	for _, former := range formerAgents {
		places[former.place(home)] = false
	}
	for _, agent := range agents {
		place := agent.place(home)
		present := exists(filepath.Join(agent.directory(home), agent.sign))
		places[place] = places[place] || present
	}
	places[canonicalPlace(home)] = true
	return places
}
