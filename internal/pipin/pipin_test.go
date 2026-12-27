package pipin

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for path, content := range files {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func manifest(dependency, version string) string {
	return `{"dependencies": {"` + dependency + `": "` + version + `"}}`
}

func TestReadPin(t *testing.T) {
	tests := []struct {
		name, manifest string
		want, wantErr  string
	}{
		{name: "pinned", manifest: manifest("@earendil-works/pi-coding-agent", "1.2.3"), want: "1.2.3"},
		{name: "no manifest", wantErr: "compat/pi/package.json"},
		{name: "not JSON", manifest: "{", wantErr: "parse compat/pi/package.json"},
		{name: "no pi dependency", manifest: manifest("other", "1.2.3"), wantErr: `"@earendil-works/pi-coding-agent" is missing`},
		{name: "a tag", manifest: manifest("@earendil-works/pi-coding-agent", "latest"), wantErr: "not a bare semantic version"},
		{name: "a range", manifest: manifest("@earendil-works/pi-coding-agent", "^1.2.3"), wantErr: "not a bare semantic version"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := map[string]string{}
			if tt.manifest != "" {
				files["compat/pi/package.json"] = tt.manifest
			}
			got, err := readPin(writeTree(t, files))
			if tt.wantErr == "" {
				if err != nil || got != tt.want {
					t.Errorf("readPin = %q, %v, want %q", got, err, tt.want)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("readPin error = %v, want one containing %q", err, tt.wantErr)
			}
		})
	}
}

// Check reports exactly the stale sites, and Write sets those to the pin and
// leaves every other byte.
func TestCheckAndWrite(t *testing.T) {
	const goFile = "package piversion\n\n// VerifiedVersion is the only Pi version verified by pi-worker.\nconst VerifiedVersion = "
	const guide = "# Pi compatibility guide\n" +
		"Pi 1.2.3 is the verified pin and matches.\n" +
		"Pi %s is stale.\n" +
		"Node.js 22.20.0 or newer and a [Pi](https://pi.dev/) CLI.\n" +
		"Pi **%s** in bold.\n" +
		"The unmarked **9.9.9** is not a site.\n" +
		"Pi `%s` in backticks.\n" +
		"Pi %s and %s are both stale.\n" +
		"To be verified with Pi\n" +
		"%s and nothing else.\n"
	fill := func(versions ...string) string {
		text := guide
		for _, version := range versions {
			text = strings.Replace(text, "%s", version, 1)
		}
		return text
	}
	files := []struct{ path, before, after string }{
		{"compat/pi/package.json", manifest("@earendil-works/pi-coding-agent", "1.2.3"), ""},
		{"internal/piversion/version.go", goFile + "\"1.2.4\"\n", goFile + "\"1.2.3\"\n"},
		{"docs/guide.md", fill("9.9.9", "6.6.6", "7.7.7", "1.2.40", "1.2.5", "1.2.4"), fill("1.2.3", "1.2.3", "1.2.3", "1.2.3", "1.2.3", "1.2.3")},
		{"docs/deep/notes.md", "Pi 1.2.7 deep in the tree.\n", "Pi 1.2.3 deep in the tree.\n"},
		// Only at the root do .pi-worker and .worktrees hold other checkouts.
		{"nested/.pi-worker/notes.md", "Pi 1.2.8\n", "Pi 1.2.3\n"},
		{".pi-worker/worktrees/stale/guide.md", "Pi 9.9.9\n", ""},
		{".worktrees/stale/guide.md", "Pi 9.9.9\n", ""},
		{"node_modules/dep/README.md", "Pi 5.5.5\n", ""},
		{"dist/out.md", "Pi 5.5.5\n", ""},
		// The record of what probes observed keeps its old versions.
		{"docs/pi-cli-surface.md", "Pi 9.9.9 was observed.\n", ""},
	}
	tree := map[string]string{}
	for _, file := range files {
		tree[file.path] = file.before
	}
	root := writeTree(t, tree)

	want := []string{
		"internal/piversion/version.go:4: version 1.2.4, pin is 1.2.3",
		"docs/deep/notes.md:1: version 1.2.7, pin is 1.2.3",
		"docs/guide.md:3: version 9.9.9, pin is 1.2.3",
		"docs/guide.md:5: version 6.6.6, pin is 1.2.3",
		"docs/guide.md:7: version 7.7.7, pin is 1.2.3",
		"docs/guide.md:8: version 1.2.40, pin is 1.2.3",
		"docs/guide.md:8: version 1.2.5, pin is 1.2.3",
		"docs/guide.md:10: version 1.2.4, pin is 1.2.3",
		"nested/.pi-worker/notes.md:1: version 1.2.8, pin is 1.2.3",
	}
	reports, err := Check(root)
	if err != nil || !slices.Equal(reports, want) {
		t.Fatalf("Check = %q, %v, want %q", reports, err, want)
	}
	for _, sites := range []int{len(want), 0} { // a second Write finds nothing
		changed, err := Write(root)
		if err != nil || len(changed) != sites {
			t.Fatalf("Write = %v, %v, want %d sites", changed, err, sites)
		}
		for _, file := range files {
			after := file.after
			if after == "" {
				after = file.before
			}
			if got, err := os.ReadFile(filepath.Join(root, file.path)); err != nil || string(got) != after {
				t.Errorf("%s after Write = %q, %v, want %q", file.path, got, err, after)
			}
		}
	}
	if reports, err := Check(root); err != nil || len(reports) != 0 {
		t.Errorf("Check after Write = %q, %v, want none", reports, err)
	}
}
