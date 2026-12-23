package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/worktree"
)

// TestParseWorktreesArgsAccepted asserts the accepted forms and the
// options they parse into: list with optional --json, and remove with
// exactly one valid name followed by optional --yes and --json in
// either order.
func TestParseWorktreesArgsAccepted(t *testing.T) {
	for _, test := range []struct {
		args []string
		want worktreesOptions
	}{
		{args: []string{"list"}, want: worktreesOptions{command: "list"}},
		{args: []string{"list", "--json"}, want: worktreesOptions{command: "list", format: jsonOutput}},
		{args: []string{"remove", "alpha"}, want: worktreesOptions{command: "remove", name: "alpha"}},
		{args: []string{"remove", "alpha", "--yes"}, want: worktreesOptions{command: "remove", name: "alpha", yes: true}},
		{args: []string{"remove", "alpha", "--json"}, want: worktreesOptions{command: "remove", name: "alpha", format: jsonOutput}},
		{args: []string{"remove", "alpha", "--yes", "--json"}, want: worktreesOptions{command: "remove", name: "alpha", yes: true, format: jsonOutput}},
		{args: []string{"remove", "alpha", "--json", "--yes"}, want: worktreesOptions{command: "remove", name: "alpha", yes: true, format: jsonOutput}},
	} {
		opts, err := parseWorktreesArgs(test.args)
		if err != nil {
			t.Fatalf("parseWorktreesArgs(%q): %v, want acceptance", test.args, err)
		}
		if opts != test.want {
			t.Fatalf("parseWorktreesArgs(%q) = %#v, want %#v", test.args, opts, test.want)
		}
	}
}

// TestParseWorktreesArgsRejected asserts every rejected form fails
// with a descriptive error: a missing subcommand, an unknown
// subcommand (including flag-before-subcommand), an unknown flag, an
// extra positional argument, a --json flag given a value, a repeated
// flag, an invalid or missing worktree name, a flag in place of the
// name, valued boolean flags, and remove-only --yes on list.
func TestParseWorktreesArgsRejected(t *testing.T) {
	for _, test := range []struct {
		args []string
		want string // a substring every error must carry; empty means any error
	}{
		{args: []string{}, want: "worktrees requires a subcommand"},
		{args: []string{"list", "--json", "--json"}, want: "specified more than once"},
		{args: []string{"list", "--json=1"}, want: "does not take a value"},
		{args: []string{"list", "--bogus"}, want: "unknown flag"},
		{args: []string{"list", "--json", "--bogus"}, want: "unknown flag"},
		{args: []string{"list", "extra"}, want: "unexpected argument"},
		{args: []string{"list", "--json", "extra"}, want: "unexpected argument"},
		{args: []string{"list", "extra", "--json"}, want: "unexpected argument"},
		{args: []string{"list", "--yes"}, want: "not valid with"},
		{args: []string{"list", "--yes", "--json"}, want: "not valid with"},
		{args: []string{"prune"}, want: "unknown worktrees command"},
		{args: []string{"--json", "list"}, want: "unknown worktrees command"},
		{args: []string{"--json", "--json", "list"}, want: "unknown worktrees command"},
		{args: []string{"remove"}, want: "worktrees remove requires a name"},
		{args: []string{"remove", "--yes"}, want: "worktrees remove requires a name"},
		{args: []string{"remove", "--json"}, want: "worktrees remove requires a name"},
		{args: []string{"remove", "Bad"}, want: "invalid worktree name"},
		{args: []string{"remove", "alpha", "extra"}, want: "unexpected argument"},
		{args: []string{"remove", "alpha", "--yes", "extra"}, want: "unexpected argument"},
		{args: []string{"remove", "alpha", "--yes=1"}, want: "does not take a value"},
		{args: []string{"remove", "alpha", "--json=1"}, want: "does not take a value"},
		{args: []string{"remove", "alpha", "--yes", "--yes"}, want: "specified more than once"},
		{args: []string{"remove", "alpha", "--json", "--json"}, want: "specified more than once"},
		{args: []string{"remove", "alpha", "--bogus"}, want: "unknown flag"},
		{args: []string{"remove", "alpha", "--yes", "--bogus"}, want: "unknown flag"},
	} {
		t.Run(strings.Join(test.args, " "), func(t *testing.T) {
			_, err := parseWorktreesArgs(test.args)
			if err == nil {
				t.Fatalf("parseWorktreesArgs(%q) = nil error, want rejection", test.args)
			}
			if test.want != "" && !strings.Contains(err.Error(), test.want) {
				t.Fatalf("parseWorktreesArgs(%q) error = %q, want it to contain %q", test.args, err, test.want)
			}
		})
	}
}

func TestWorktreesListHuman(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	bravoPath, _, err := prepareWorktree(context.Background(), repo, "bravo")
	if err != nil {
		t.Fatalf("prepareWorktree bravo: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bravoPath, "file.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatalf("dirty bravo: %v", err)
	}
	alphaPath, _, err := prepareWorktree(context.Background(), repo, "alpha")
	if err != nil {
		t.Fatalf("prepareWorktree alpha: %v", err)
	}
	if err := os.WriteFile(filepath.Join(alphaPath, "file.txt"), []byte("alpha\n"), 0o644); err != nil {
		t.Fatalf("write alpha: %v", err)
	}
	gitRun(t, alphaPath, "add", "file.txt")
	gitRun(t, alphaPath, "commit", "-q", "-m", "advance alpha")
	var stdout, stderr bytes.Buffer
	code := cli.app(nil, &stdout, &stderr).listWorktrees(context.Background(), humanOutput)
	if code != 0 {
		t.Fatalf("listWorktrees = %d, want 0; stderr %q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "NAME") || !strings.Contains(out, "PATH") || !strings.Contains(out, "BRANCH") || !strings.Contains(out, "DIRTY") || !strings.Contains(out, "MERGED") {
		t.Fatalf("human output missing header: %q", out)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 3 {
		t.Fatalf("human output lines = %d, want 3 (header plus 2 entries): %q", len(lines), out)
	}
	if !strings.Contains(lines[1], "alpha") || !strings.Contains(lines[2], "bravo") {
		t.Fatalf("human output not sorted by name: %q", out)
	}
	if !strings.Contains(lines[1], "false") || !strings.Contains(lines[1], "run/alpha") {
		t.Fatalf("alpha line = %q, want dirty false and branch run/alpha", lines[1])
	}
	if !strings.Contains(lines[2], "true") || !strings.Contains(lines[2], "run/bravo") {
		t.Fatalf("bravo line = %q, want dirty true and branch run/bravo", lines[2])
	}
	if !strings.Contains(out, bravoPath) || !strings.Contains(out, alphaPath) {
		t.Fatalf("human output missing paths: %q", out)
	}
}

func TestWorktreesListJSON(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	bravoPath, _, err := prepareWorktree(context.Background(), repo, "bravo")
	if err != nil {
		t.Fatalf("prepareWorktree bravo: %v", err)
	}
	if err := os.WriteFile(filepath.Join(bravoPath, "file.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatalf("dirty bravo: %v", err)
	}
	alphaPath, _, err := prepareWorktree(context.Background(), repo, "alpha")
	if err != nil {
		t.Fatalf("prepareWorktree alpha: %v", err)
	}
	if err := os.WriteFile(filepath.Join(alphaPath, "file.txt"), []byte("alpha\n"), 0o644); err != nil {
		t.Fatalf("write alpha: %v", err)
	}
	gitRun(t, alphaPath, "add", "file.txt")
	gitRun(t, alphaPath, "commit", "-q", "-m", "advance alpha")
	var stdout, stderr bytes.Buffer
	code := cli.app(nil, &stdout, &stderr).listWorktrees(context.Background(), jsonOutput)
	if code != 0 {
		t.Fatalf("listWorktrees = %d, want 0; stderr %q", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("stderr = %q, want empty", stderr.String())
	}
	raw := strings.TrimSpace(stdout.String())
	if strings.Count(raw, "\n") != 0 {
		t.Fatalf("json output has multiple lines: %q", stdout.String())
	}
	var doc struct {
		SchemaVersion int `json:"schemaVersion"`
		Worktrees     []struct {
			Name   string `json:"name"`
			Path   string `json:"path"`
			Branch string `json:"branch"`
			Dirty  bool   `json:"dirty"`
			Merged bool   `json:"merged"`
		} `json:"worktrees"`
	}
	dec := json.NewDecoder(strings.NewReader(stdout.String()))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode json: %v (%q)", err, stdout.String())
	}
	if doc.SchemaVersion != 1 {
		t.Fatalf("schemaVersion = %d, want 1", doc.SchemaVersion)
	}
	if len(doc.Worktrees) != 2 {
		t.Fatalf("worktrees len = %d, want 2", len(doc.Worktrees))
	}
	if doc.Worktrees[0].Name != "alpha" || doc.Worktrees[1].Name != "bravo" {
		t.Fatalf("worktrees order = %q %q, want alpha bravo", doc.Worktrees[0].Name, doc.Worktrees[1].Name)
	}
	if doc.Worktrees[0].Path != alphaPath || doc.Worktrees[1].Path != bravoPath {
		t.Fatalf("worktrees paths = %q %q, want %q %q", doc.Worktrees[0].Path, doc.Worktrees[1].Path, alphaPath, bravoPath)
	}
	if doc.Worktrees[0].Branch != "run/alpha" || doc.Worktrees[1].Branch != "run/bravo" {
		t.Fatalf("worktrees branches = %q %q", doc.Worktrees[0].Branch, doc.Worktrees[1].Branch)
	}
	if doc.Worktrees[0].Dirty != false || doc.Worktrees[1].Dirty != true {
		t.Fatalf("worktrees dirty = %v %v, want false true", doc.Worktrees[0].Dirty, doc.Worktrees[1].Dirty)
	}
	if doc.Worktrees[0].Merged != false || doc.Worktrees[1].Merged != true {
		t.Fatalf("worktrees merged = %v %v, want false true", doc.Worktrees[0].Merged, doc.Worktrees[1].Merged)
	}
	// Exact shape: one line, known keys only, [] not null for non-empty.
	if strings.Contains(stdout.String(), "\"worktrees\":null") {
		t.Fatalf("json contains null worktrees: %q", stdout.String())
	}
}

func TestWorktreesListEmpty(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	_ = repo
	var stdout, stderr bytes.Buffer
	code := cli.app(nil, &stdout, &stderr).listWorktrees(context.Background(), humanOutput)
	if code != 0 || stdout.String() != "no managed worktrees\n" || stderr.Len() != 0 {
		t.Fatalf("empty human = (%d, %q, %q), want (0, \"no managed worktrees\\n\", \"\")", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	code = cli.app(nil, &stdout, &stderr).listWorktrees(context.Background(), jsonOutput)
	if code != 0 || stderr.Len() != 0 {
		t.Fatalf("empty json = (%d, %q, %q), want exit 0", code, stdout.String(), stderr.String())
	}
	if stdout.String() != "{\"schemaVersion\":1,\"worktrees\":[]}\n" {
		t.Fatalf("empty json = %q, want %q", stdout.String(), "{\"schemaVersion\":1,\"worktrees\":[]}\n")
	}
}

func TestWorktreesListInventoryFailure(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	cli.env.worktrees = func(context.Context, string) ([]worktree.Entry, error) {
		return nil, os.ErrInvalid
	}
	_ = repo
	var stdout, stderr bytes.Buffer
	code := cli.app(nil, &stdout, &stderr).listWorktrees(context.Background(), humanOutput)
	if code != 9 {
		t.Fatalf("inventory failure = %d, want 9; stdout %q stderr %q", code, stdout.String(), stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty on inventory failure", stdout.String())
	}
	if !strings.Contains(stderr.String(), "pi-worker:") {
		t.Fatalf("stderr = %q, want it to contain pi-worker:", stderr.String())
	}
}

func TestWorktreesListPreservesSpaces(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspaceAt(t, filepath.Join(t.TempDir(), "repo with spaces")))
	if _, _, err := prepareWorktree(context.Background(), repo, "spacey"); err != nil {
		t.Fatalf("prepareWorktree: %v", err)
	}
	var stdout bytes.Buffer
	var stderr bytes.Buffer
	code := cli.app(nil, &stdout, &stderr).listWorktrees(context.Background(), jsonOutput)
	if code != 0 {
		t.Fatalf("listWorktrees = %d, want 0; stderr %q", code, stderr.String())
	}
	var doc struct {
		Worktrees []struct {
			Path string `json:"path"`
		} `json:"worktrees"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &doc); err != nil {
		t.Fatalf("decode json: %v", err)
	}
	if len(doc.Worktrees) != 1 || !strings.Contains(doc.Worktrees[0].Path, "repo with spaces") {
		t.Fatalf("worktrees path = %#v, want it to contain spaces", doc.Worktrees)
	}
	stdout.Reset()
	stderr.Reset()
	code = cli.app(nil, &stdout, &stderr).listWorktrees(context.Background(), humanOutput)
	if code != 0 {
		t.Fatalf("human listWorktrees = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "repo with spaces") {
		t.Fatalf("human output = %q, want it to contain spaced path", stdout.String())
	}
}

func TestWorktreesListDispatchedViaMain(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	if _, _, err := prepareWorktree(context.Background(), repo, "alpha"); err != nil {
		t.Fatalf("prepareWorktree: %v", err)
	}
	code, stdout, stderr := cli.run(t, []string{"worktrees", "list"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("worktrees list = (%d, %q, %q), want exit 0", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "NAME") || !strings.Contains(stdout, "alpha") {
		t.Fatalf("human stdout = %q, want header and alpha", stdout)
	}
	code, stdout, stderr = cli.run(t, []string{"worktrees", "list", "--json"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("worktrees list --json = (%d, %q, %q)", code, stdout, stderr)
	}
	if strings.Count(strings.TrimSpace(stdout), "\n") != 0 {
		t.Fatalf("json output has multiple lines: %q", stdout)
	}
	var doc struct {
		SchemaVersion int `json:"schemaVersion"`
		Worktrees     []struct {
			Name string `json:"name"`
		} `json:"worktrees"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("decode json %q: %v", stdout, err)
	}
	if doc.SchemaVersion != 1 || len(doc.Worktrees) != 1 || doc.Worktrees[0].Name != "alpha" {
		t.Fatalf("document = %#v", doc)
	}
}

func TestWorktreesListUsageErrorsViaMain(t *testing.T) {
	cli := newTestCLI()
	for _, args := range [][]string{
		{"worktrees"},
		{"worktrees", "prune"},
		{"worktrees", "list", "--json=1"},
		{"worktrees", "list", "--bogus"},
		{"worktrees", "list", "extra"},
		{"worktrees", "--json", "list"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			code, stdout, stderr := cli.run(t, args, "")
			if code != 2 || stdout != "" || !strings.Contains(stderr, "pi-worker:") {
				t.Fatalf("%v = (%d, %q, %q), want exit 2 with pi-worker: on stderr and no stdout", args, code, stdout, stderr)
			}
			if !strings.Contains(stderr, "usage:") {
				t.Fatalf("stderr = %q, want usage text", stderr)
			}
		})
	}
}

func TestWorktreesListWiredIntoMainWithContext(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	if _, _, err := prepareWorktree(context.Background(), repo, "alpha"); err != nil {
		t.Fatalf("prepareWorktree: %v", err)
	}
	code, stdout, stderr := cli.runContext(t, context.Background(), []string{"worktrees", "list", "--json"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("mainWithContext worktrees list = (%d, %q, %q)", code, stdout, stderr)
	}
	var doc struct {
		SchemaVersion int `json:"schemaVersion"`
		Worktrees     []struct {
			Name string `json:"name"`
		} `json:"worktrees"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	if doc.SchemaVersion != 1 || len(doc.Worktrees) != 1 || doc.Worktrees[0].Name != "alpha" {
		t.Fatalf("document = %#v", doc)
	}
}

func TestMainUsageIncludesWorktreesCommand(t *testing.T) {
	cli := newTestCLI()
	code, stdout, stderr := cli.run(t, []string{}, "")
	if code != 2 || stdout != "" {
		t.Fatalf("empty argv = (%d, %q)", code, stdout)
	}
	if !strings.Contains(stderr, "pi-worker worktrees list [--json]") {
		t.Fatalf("usage missing worktrees list: %q", stderr)
	}
	if !strings.Contains(stderr, "pi-worker worktrees remove <name> [--yes] [--json]") {
		t.Fatalf("usage missing worktrees remove: %q", stderr)
	}
}

func TestWorktreesRemoveYesHuman(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	wtPath, branch, err := prepareWorktree(context.Background(), repo, "probe")
	if err != nil {
		t.Fatalf("prepareWorktree: %v", err)
	}
	code, stdout, stderr := cli.run(t, []string{"worktrees", "remove", "probe", "--yes"}, "")
	if code != 0 {
		t.Fatalf("remove = %d, want 0; stderr %q", code, stderr)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	if strings.Contains(stderr, "files git ignores") {
		t.Fatalf("stderr = %q, want no ignored-files notice with --yes", stderr)
	}
	want := "removed worktree \"probe\" on branch \"" + branch + "\"\n"
	if stdout != want {
		t.Fatalf("stdout = %q, want %q", stdout, want)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("checkout %q still exists: %v", wtPath, err)
	}
	if gitRefExists(t, repo, "refs/heads/"+branch) {
		t.Fatalf("branch %q still exists", branch)
	}
}

func TestWorktreesRemoveYesJSON(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	wtPath, branch, err := prepareWorktree(context.Background(), repo, "probe")
	if err != nil {
		t.Fatalf("prepareWorktree: %v", err)
	}
	code, stdout, stderr := cli.run(t, []string{"worktrees", "remove", "probe", "--yes", "--json"}, "")
	if code != 0 {
		t.Fatalf("remove --json = %d, want 0; stderr %q", code, stderr)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	raw := strings.TrimSpace(stdout)
	if strings.Count(raw, "\n") != 0 {
		t.Fatalf("json has multiple lines: %q", stdout)
	}
	var doc struct {
		SchemaVersion int `json:"schemaVersion"`
		Removed       struct {
			Name   string `json:"name"`
			Path   string `json:"path"`
			Branch string `json:"branch"`
		} `json:"removed"`
	}
	dec := json.NewDecoder(strings.NewReader(stdout))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	if doc.SchemaVersion != 1 || doc.Removed.Name != "probe" || doc.Removed.Path != wtPath || doc.Removed.Branch != branch {
		t.Fatalf("doc = %#v, want name probe path %q branch %q", doc, wtPath, branch)
	}
	if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
		t.Fatalf("checkout still exists: %v", err)
	}
	if gitRefExists(t, repo, "refs/heads/"+branch) {
		t.Fatalf("branch still exists")
	}
	// Exact shape: no extra keys, one line.
	expected := fmt.Sprintf("{\"schemaVersion\":1,\"removed\":{\"name\":\"probe\",\"path\":%q,\"branch\":%q}}\n", wtPath, branch)
	if stdout != expected {
		t.Fatalf("json output = %q, want %q", stdout, expected)
	}
}

func TestWorktreesRemoveYesSelectedOnly(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	alphaPath, alphaBranch, err := prepareWorktree(context.Background(), repo, "alpha")
	if err != nil {
		t.Fatalf("prepare alpha: %v", err)
	}
	bravoPath, bravoBranch, err := prepareWorktree(context.Background(), repo, "bravo")
	if err != nil {
		t.Fatalf("prepare bravo: %v", err)
	}
	code, stdout, stderr := cli.run(t, []string{"worktrees", "remove", "alpha", "--yes"}, "")
	if code != 0 || stderr != "" {
		t.Fatalf("remove alpha = (%d, %q, %q)", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "alpha") || !strings.Contains(stdout, alphaBranch) {
		t.Fatalf("stdout = %q, want alpha and %q", stdout, alphaBranch)
	}
	if _, err := os.Stat(alphaPath); !os.IsNotExist(err) {
		t.Fatalf("alpha checkout still exists")
	}
	if gitRefExists(t, repo, "refs/heads/"+alphaBranch) {
		t.Fatalf("alpha branch still exists")
	}
	if _, err := os.Stat(bravoPath); err != nil {
		t.Fatalf("bravo checkout missing: %v", err)
	}
	if !gitRefExists(t, repo, "refs/heads/"+bravoBranch) {
		t.Fatalf("bravo branch missing")
	}
	got, err := worktree.List(context.Background(), repo)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(got) != 1 || got[0].Name != "bravo" {
		t.Fatalf("remaining = %#v, want only bravo", got)
	}
}

func TestWorktreesRemoveYesMissing(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	if _, _, err := prepareWorktree(context.Background(), repo, "alpha"); err != nil {
		t.Fatalf("prepare alpha: %v", err)
	}
	before := repoSnapshot(t, repo)
	code, stdout, stderr := cli.run(t, []string{"worktrees", "remove", "ghost", "--yes"}, "")
	if code != 2 || stdout != "" {
		t.Fatalf("missing = (%d, %q, %q), want (2, \"\", pi-worker:)", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "pi-worker:") || strings.Contains(stderr, "usage:") {
		t.Fatalf("stderr = %q, want pi-worker: without usage", stderr)
	}
	if after := repoSnapshot(t, repo); after != before {
		t.Fatalf("repository changed:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	_ = repo
}

func TestWorktreesRemoveYesDirty(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	wtPath, _, err := prepareWorktree(context.Background(), repo, "probe")
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtPath, "file.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatalf("dirty: %v", err)
	}
	before := repoSnapshot(t, repo)
	code, stdout, stderr := cli.run(t, []string{"worktrees", "remove", "probe", "--yes"}, "")
	if code != 2 || stdout != "" {
		t.Fatalf("dirty = (%d, %q, %q), want (2, \"\", pi-worker:)", code, stdout, stderr)
	}
	if !strings.Contains(strings.ToLower(stderr), "dirty") || strings.Contains(stderr, "usage:") {
		t.Fatalf("stderr = %q, want dirty without usage", stderr)
	}
	if after := repoSnapshot(t, repo); after != before {
		t.Fatalf("repository changed")
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("checkout missing after dirty refusal: %v", err)
	}
	if !gitRefExists(t, repo, "refs/heads/run/probe") {
		t.Fatalf("branch missing after dirty refusal")
	}
}

func TestWorktreesRemoveYesUnmerged(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	wtPath, _, err := prepareWorktree(context.Background(), repo, "probe")
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wtPath, "file.txt"), []byte("advance\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	gitRun(t, wtPath, "add", "file.txt")
	gitRun(t, wtPath, "commit", "-q", "-m", "advance")
	before := repoSnapshot(t, repo)
	code, stdout, stderr := cli.run(t, []string{"worktrees", "remove", "probe", "--yes"}, "")
	if code != 2 || stdout != "" {
		t.Fatalf("unmerged = (%d, %q, %q), want (2, \"\", pi-worker:)", code, stdout, stderr)
	}
	if !strings.Contains(strings.ToLower(stderr), "merged") || strings.Contains(stderr, "usage:") {
		t.Fatalf("stderr = %q, want merged without usage", stderr)
	}
	if after := repoSnapshot(t, repo); after != before {
		t.Fatalf("repository changed")
	}
	if _, err := os.Stat(wtPath); err != nil {
		t.Fatalf("checkout missing after unmerged refusal: %v", err)
	}
}

func TestWorktreesRemoveYesNoYes(t *testing.T) {
	cli := newTestCLI()
	repo := canonicalRepo(t, newGitWorkspace(t))
	if _, _, err := prepareWorktree(context.Background(), repo, "probe"); err != nil {
		t.Fatalf("prepare: %v", err)
	}
	called := false
	cli.env.worktrees = func(ctx context.Context, cwd string) ([]worktree.Entry, error) {
		called = true
		return nil, os.ErrInvalid
	}
	_ = repo
	code, stdout, stderr := cli.run(t, []string{"worktrees", "remove", "probe"}, "")
	if called {
		t.Fatalf("inventory was called without --yes")
	}
	if code != 2 || stdout != "" {
		t.Fatalf("no-yes = (%d, %q, %q), want (2, \"\", exact)", code, stdout, stderr)
	}
	want := "pi-worker: worktrees remove needs --yes when it cannot ask\n"
	if stderr != want {
		t.Fatalf("stderr = %q, want %q", stderr, want)
	}
	// With --json but without --yes, same refusal and no inventory.
	called = false
	code, stdout, stderr = cli.run(t, []string{"worktrees", "remove", "probe", "--json"}, "")
	if called {
		t.Fatalf("inventory was called without --yes (json)")
	}
	if code != 2 || stdout != "" || stderr != want {
		t.Fatalf("no-yes json = (%d, %q, %q), want (2, \"\", %q)", code, stdout, stderr, want)
	}
}

func TestWorktreesRemoveInteractiveAnswerSuccess(t *testing.T) {
	for _, tc := range []struct {
		name  string
		input string
	}{
		{name: "y", input: "y\n"},
		{name: "YES", input: "YES\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli := newTestCLI()
			repo := canonicalRepo(t, newGitWorkspace(t))
			wtPath, branch, err := prepareWorktree(context.Background(), repo, "probe")
			if err != nil {
				t.Fatalf("prepareWorktree: %v", err)
			}
			cli.useTerminal(true)
			code, stdout, stderr := cli.run(t, []string{"worktrees", "remove", "probe"}, tc.input)
			if code != 0 {
				t.Fatalf("remove probe with %q = %d, want 0; stderr %q stdout %q", tc.input, code, stderr, stdout)
			}
			wantOut := fmt.Sprintf("removed worktree %q on branch %q\n", "probe", branch)
			if stdout != wantOut {
				t.Fatalf("stdout = %q, want %q", stdout, wantOut)
			}
			if strings.Contains(stdout, "[y/N]") || strings.Contains(stdout, "NAME") {
				t.Fatalf("stdout = %q, want no table or prompt", stdout)
			}
			if !strings.Contains(stderr, "NAME") || !strings.Contains(stderr, "DIRTY") || !strings.Contains(stderr, "MERGED") {
				t.Fatalf("stderr = %q, want table header", stderr)
			}
			if !strings.Contains(stderr, "probe") || !strings.Contains(stderr, branch) || !strings.Contains(stderr, wtPath) {
				t.Fatalf("stderr = %q, want selected row probe %q %q", stderr, branch, wtPath)
			}
			wantQ := fmt.Sprintf("remove worktree %q on branch %q at %q? [y/N] ", "probe", branch, wtPath)
			if !strings.Contains(stderr, wantQ) {
				t.Fatalf("stderr = %q, want question %q", stderr, wantQ)
			}
			wantNotice := "files git ignores in this checkout (for example build output, dependencies or local environment files) are deleted with it\n"
			if !strings.Contains(stderr, wantNotice) {
				t.Fatalf("stderr = %q, want ignored-files notice %q", stderr, wantNotice)
			}
			if strings.Index(stderr, wantNotice) > strings.Index(stderr, wantQ) {
				t.Fatalf("stderr = %q, want ignored-files notice before the question", stderr)
			}
			if _, err := os.Stat(wtPath); !os.IsNotExist(err) {
				t.Fatalf("checkout %q still exists: %v", wtPath, err)
			}
			if gitRefExists(t, repo, "refs/heads/"+branch) {
				t.Fatalf("branch %q still exists", branch)
			}
		})
	}
}

func TestWorktreesRemoveInteractiveAnswerDecline(t *testing.T) {
	for _, tc := range []struct {
		name  string
		stdin io.Reader
	}{
		{name: "n", stdin: strings.NewReader("n\n")},
		{name: "blank", stdin: strings.NewReader("\n")},
		{name: "EOF", stdin: strings.NewReader("")},
		{name: "unreadable", stdin: failingReader{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cli := newTestCLI()
			repo := canonicalRepo(t, newGitWorkspace(t))
			wtPath, branch, err := prepareWorktree(context.Background(), repo, "probe")
			if err != nil {
				t.Fatalf("prepareWorktree: %v", err)
			}
			cli.useTerminal(true)
			code, stdout, stderr := cli.runReader(t, []string{"worktrees", "remove", "probe"}, tc.stdin)
			if code != 0 {
				t.Fatalf("decline %s = %d, want 0; stderr %q stdout %q", tc.name, code, stderr, stdout)
			}
			if stdout != "nothing removed\n" {
				t.Fatalf("stdout = %q, want %q", stdout, "nothing removed\n")
			}
			if strings.Contains(stdout, "[y/N]") || strings.Contains(stdout, "NAME") {
				t.Fatalf("stdout = %q, want no table or prompt", stdout)
			}
			if !strings.Contains(stderr, "NAME") || !strings.Contains(stderr, "DIRTY") || !strings.Contains(stderr, "MERGED") {
				t.Fatalf("stderr = %q, want table header", stderr)
			}
			if !strings.Contains(stderr, "probe") || !strings.Contains(stderr, branch) || !strings.Contains(stderr, wtPath) {
				t.Fatalf("stderr = %q, want selected row probe %q %q", stderr, branch, wtPath)
			}
			wantQ := fmt.Sprintf("remove worktree %q on branch %q at %q? [y/N] ", "probe", branch, wtPath)
			if !strings.Contains(stderr, wantQ) {
				t.Fatalf("stderr = %q, want question %q", stderr, wantQ)
			}
			if _, err := os.Stat(wtPath); err != nil {
				t.Fatalf("checkout %q missing after decline: %v", wtPath, err)
			}
			if !gitRefExists(t, repo, "refs/heads/"+branch) {
				t.Fatalf("branch %q missing after decline", branch)
			}
		})
	}
}

type worktreeChangingReader struct {
	wtPath string
	done   bool
}

func (r *worktreeChangingReader) Read(p []byte) (int, error) {
	if !r.done {
		r.done = true
		if err := os.WriteFile(filepath.Join(r.wtPath, "file.txt"), []byte("dirty during prompt\n"), 0o644); err != nil {
			return 0, err
		}
	}
	return copy(p, "y\n"), io.EOF
}

func TestWorktreesRemoveInteractiveSafety(t *testing.T) {
	t.Run("changed checkout during prompt", func(t *testing.T) {
		cli := newTestCLI()
		repo := canonicalRepo(t, newGitWorkspace(t))
		wtPath, branch, err := prepareWorktree(context.Background(), repo, "probe")
		if err != nil {
			t.Fatalf("prepareWorktree: %v", err)
		}
		cli.useTerminal(true)
		reader := &worktreeChangingReader{wtPath: wtPath}
		code, stdout, stderr := cli.runReader(t, []string{"worktrees", "remove", "probe"}, reader)
		if code != 9 {
			t.Fatalf("changed checkout = %d, want 9; stdout %q stderr %q", code, stdout, stderr)
		}
		if stdout != "" {
			t.Fatalf("stdout = %q, want empty", stdout)
		}
		if !strings.Contains(strings.ToLower(stderr), "retry") && !strings.Contains(strings.ToLower(stderr), "changed") {
			t.Fatalf("stderr = %q, want it to contain retry/change", stderr)
		}
		if _, err := os.Stat(wtPath); err != nil {
			t.Fatalf("checkout %q missing after changed-state retry: %v", wtPath, err)
		}
		if !gitRefExists(t, repo, "refs/heads/"+branch) {
			t.Fatalf("branch %q missing after changed-state retry", branch)
		}
	})
	t.Run("cancelled while prompt blocked", func(t *testing.T) {
		cli := newTestCLI()
		repo := canonicalRepo(t, newGitWorkspace(t))
		wtPath, branch, err := prepareWorktree(context.Background(), repo, "probe")
		if err != nil {
			t.Fatalf("prepareWorktree: %v", err)
		}
		cli.useTerminal(true)
		pr, pw := io.Pipe()
		t.Cleanup(func() { pw.Close() })
		question := fmt.Sprintf("remove worktree %q on branch %q at %q? [y/N] ", "probe", branch, wtPath)
		recorder := &promptRecorder{question: question, seen: make(chan struct{})}
		var stdout bytes.Buffer
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan int, 1)
		go func() {
			done <- cli.execute(ctx, []string{"worktrees", "remove", "probe"}, pr, &stdout, recorder)
		}()
		select {
		case <-recorder.seen:
		case <-time.After(10 * time.Second):
			t.Fatal("worktrees remove question never appeared on stderr")
		}
		cancel()
		var code int
		select {
		case code = <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("worktrees remove did not return after cancellation while prompt was blocked")
		}
		if code != 9 {
			t.Fatalf("exit = %d, want 9; stdout %q stderr %q", code, stdout.String(), recorder.String())
		}
		if stdout.String() != "" {
			t.Fatalf("stdout = %q, want empty", stdout.String())
		}
		const suffix = "pi-worker: worktrees remove cancelled\n"
		if !strings.HasSuffix(recorder.String(), suffix) {
			t.Fatalf("stderr = %q, want suffix %q", recorder.String(), suffix)
		}
		if _, err := os.Stat(wtPath); err != nil {
			t.Fatalf("checkout %q missing after cancelled prompt: %v", wtPath, err)
		}
		if !gitRefExists(t, repo, "refs/heads/"+branch) {
			t.Fatalf("branch %q missing after cancelled prompt", branch)
		}
	})
}
