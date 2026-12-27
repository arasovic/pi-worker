package main

import (
	"slices"
	"strings"
	"testing"
)

func TestCompare(t *testing.T) {
	const document = "# Supported agents\n\n" +
		"| Agent | `--agent` | Project Path | Global Path |\n" +
		"|-------|-----------|--------------|-------------|\n" +
		"| Codex, Pi | `codex`, `pi` | `.agents/skills/` | `~/.agents/skills/` |\n" +
		"| OpenClaw | `openclaw` | `.agents/skills/` | `~/.openclaw/skills/` |\n" +
		"| Eve | `eve` | `agent/skills/` | N/A (project-only) |\n" +
		"| AdaL | `adal` | `.adal/skills/` | `~/.adal/skills/` |\n" +
		"| Universal | `universal` | `.agents/skills/` | `~/.config/agents/skills/` |\n" +
		"\n| Feature | Codex |\n| --- | --- |\n| Hooks | No |\n"
	listed := []string{"~/.adal/skills", "~/.agents/skills", "~/.clawdbot/skills", "~/.openclaw/skills"}
	for _, test := range []struct {
		name     string
		old, new string // old becomes new in the document
		want     []string
	}{
		{name: "nothing changed"},
		{"an agent got a directory", "N/A (project-only)", "`~/.eve/skills/`", []string{
			"Add `~/.eve/skills` to `agents`. The table has it for Eve.",
		}},
		{"an agent moved", "`~/.adal/skills/`", "`~/.config/adal/skills/`", []string{
			"Add `~/.config/adal/skills` to `agents`. The table has it for AdaL.",
			"Move `~/.adal/skills` to `formerAgents`. The table no longer has it.",
		}},
		{"an agent with an older name moved", "`~/.openclaw/skills/`", "`~/.agents/skills/`", []string{
			"Move `~/.clawdbot/skills` to `formerAgents`. The table no longer has it.",
			"Move `~/.openclaw/skills` to `formerAgents`. The table no longer has it.",
		}},
		{"the table has another column", "| Global Path |", "| Global Path | Status |", []string{
			"Adapt `tools/agentlist`. It does not find the table.",
		}},
		{"a path has another form", "`~/.adal/skills/`", "`$HOME/.adal/skills/`", []string{
			"Adapt `tools/agentlist`. It cannot read the row ``| AdaL | `adal` | `.adal/skills/` | `$HOME/.adal/skills/` |``.",
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got := compare(strings.Replace(document, test.old, test.new, 1), listed)
			if !slices.Equal(got, test.want) {
				t.Errorf("compare() = %q, want %q", got, test.want)
			}
		})
	}
}
