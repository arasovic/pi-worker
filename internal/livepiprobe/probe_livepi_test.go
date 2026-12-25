//go:build livepi

package livepiprobe

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/testutil/gitenv"
	"github.com/arasovic/pi-worker/internal/testutil/livepi"
)

// A live model can take minutes for a prompt with several tool calls.
const probeTimeout = 15 * time.Minute

// The paths are relative, so the tools resolve them against whatever directory
// pi treats as its working directory, which is what is under test.
const probePrompt = `You are being probed. Using RELATIVE paths only, and only the read, ` +
	`list, find, and grep tools — never edit, write, or run shell commands — do the following: ` +
	`1) read the file probe/marker.txt; ` +
	`2) list the contents of the probe directory; ` +
	`3) find or grep for files whose name begins with "found-". ` +
	`Then report, verbatim, every file path you saw and every line of file content you saw. ` +
	`Report exactly what the tools returned; do not summarize, paraphrase, or invent anything.`

func TestMain(m *testing.M) {
	gitenv.UnsetRepository()
	os.Exit(m.Run())
}

// A model cannot invent 16 random hex characters, so a reported nonce proves
// that a tool read the file holding it.
func nonce(t *testing.T) string {
	t.Helper()
	raw := make([]byte, 8)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("generate nonce: %v", err)
	}
	return hex.EncodeToString(raw)
}

func writeFixture(t *testing.T, repo, value string) {
	t.Helper()
	dir := filepath.Join(repo, "probe")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir probe: %v", err)
	}
	for _, name := range []string{"marker.txt", "found-" + value + ".txt"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value+"\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+t.TempDir())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// With --worktree the workspace and the inherited working directory differ. The
// worktree holds the committed nonce, and the repository root a decoy under the
// same paths, so a pi that ignored the workspace would report the decoy.
func TestProbeManagedWorktreeIsWorkspace(t *testing.T) {
	gate := livepi.Gate(t)
	bin := filepath.Join(t.TempDir(), "pi-worker")
	if out, err := exec.Command("go", "build", "-o", bin, "github.com/arasovic/pi-worker/cmd/pi-worker").CombinedOutput(); err != nil {
		t.Fatalf("build pi-worker: %v\n%s", err, out)
	}

	repo := t.TempDir()
	git(t, repo, "init", "-q")
	git(t, repo, "config", "user.email", "probe@pi-worker")
	git(t, repo, "config", "user.name", "livepiprobe")
	selected, decoy := nonce(t), nonce(t)
	writeFixture(t, repo, selected)
	git(t, repo, "add", "probe")
	git(t, repo, "commit", "-q", "-m", "probe fixture")
	writeFixture(t, repo, decoy) // uncommitted, so no new worktree has it

	name := "probe-" + nonce(t)
	worktree := filepath.Join(repo, ".pi-worker", "worktrees", name)
	t.Chdir(repo)
	cmd := exec.Command(bin, "run", "--worktree", name, "--model", gate.Model, "--thinking", "off",
		"--timeout", probeTimeout.String(), "--json", "--task", probePrompt)
	var stdout, stderr strings.Builder
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("run pi-worker: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	t.Cleanup(func() {
		git(t, repo, "worktree", "remove", "--force", worktree)
		git(t, repo, "branch", "-D", "run/"+name)
	})

	// Without the committed nonce in the worktree the probe proves nothing.
	if marker, err := os.ReadFile(filepath.Join(worktree, "probe", "marker.txt")); err != nil || string(marker) != selected+"\n" {
		t.Fatalf("worktree marker = %q, %v, want %q", marker, err, selected)
	}
	var doc struct {
		Status  string `json:"status"`
		Error   string `json:"error"`
		Workers []struct {
			Status             string `json:"status"`
			Error              string `json:"error"`
			Explanation        string `json:"explanation"`
			PartialExplanation string `json:"partialExplanation"`
		} `json:"workers"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(stdout.String())), &doc); err != nil {
		t.Fatalf("parse run document: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	if doc.Status != "completed" || len(doc.Workers) != 1 || doc.Workers[0].Status != "completed" {
		t.Fatalf("run = %+v, want one completed worker", doc)
	}
	text := doc.Workers[0].Explanation
	if text == "" {
		text = doc.Workers[0].PartialExplanation
	}
	// Known limit: a text-level proof misses a decoy the model read and left out. A
	// raw tool-result observer in package pi would close that gap.
	if !strings.Contains(text, selected) || strings.Contains(text, decoy) {
		t.Errorf("reported text = %q, want nonce %s and not %s", text, selected, decoy)
	}
}
