// Command agentlist compares the coding agents in internal/skillinstall with the
// table in docs/agents.md of vercel-labs/skills, which it reads from standard
// input. It prints what to change, and nothing when the two match.
package main

import (
	"cmp"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/arasovic/pi-worker/internal/skillinstall"
)

// head is how the table starts.
const head = "| Agent | `--agent` | Project Path | Global Path |\n" +
	"|-------|-----------|--------------|-------------|\n"

// row has the names of the agents and their directory in the home directory. The
// second one is empty for agents that look only in the project.
var row = regexp.MustCompile("^\\| ([^|]+) \\| [^|]+ \\| [^|]+ \\| (?:`(~/[^|]+)/`|N/A \\(project-only\\)) \\|$")

// universal is in the table, but stands for no coding agent.
const universal = "~/.config/agents/skills"

// olderNames has the directories of agents under an older name, with the one
// that is in the table.
var olderNames = map[string]string{
	"~/.clawdbot/skills": "~/.openclaw/skills",
	"~/.moltbot/skills":  "~/.openclaw/skills",
}

func main() {
	document, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read the table: %v\n", err)
		os.Exit(1)
	}
	for _, change := range compare(string(document), skillinstall.AgentDirectories()) {
		fmt.Println("- " + change)
	}
}

// compare returns the changes after which the listed directories match the table
// in the document.
func compare(document string, listed []string) []string {
	_, table, found := strings.Cut(document, head)
	if !found {
		return []string{"Adapt `tools/agentlist`. It does not find the table."}
	}
	var changes, inTable []string
	for line := range strings.SplitSeq(table, "\n") {
		if !strings.HasPrefix(line, "|") {
			break
		}
		cells := row.FindStringSubmatch(line)
		if cells == nil {
			return []string{fmt.Sprintf("Adapt `tools/agentlist`. It cannot read the row ``%s``.", line)}
		}
		names, directory := cells[1], cells[2]
		inTable = append(inTable, directory)
		if directory != "" && directory != universal && !slices.Contains(listed, directory) {
			changes = append(changes, fmt.Sprintf("Add `%s` to `agents`. The table has it for %s.", directory, names))
		}
	}
	for _, directory := range listed {
		if !slices.Contains(inTable, cmp.Or(olderNames[directory], directory)) {
			changes = append(changes, fmt.Sprintf("Move `%s` to `formerAgents`. The table no longer has it.", directory))
		}
	}
	return changes
}
