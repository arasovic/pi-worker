package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/config"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/skillinstall"
	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

func decodeJSONObject(t *testing.T, text string) map[string]any {
	t.Helper()
	if strings.TrimSpace(text) == "" || strings.Count(strings.TrimSpace(text), "\n") != 0 {
		t.Fatalf("stdout is not one JSON document: %q", text)
	}
	var document map[string]any
	if err := json.Unmarshal([]byte(text), &document); err != nil {
		t.Fatalf("decode JSON %q: %v", text, err)
	}
	return document
}

func assertExactJSONKeys(t *testing.T, document map[string]any, keys ...string) {
	t.Helper()
	actual := make([]string, 0, len(document))
	for key := range document {
		actual = append(actual, key)
	}
	sort.Strings(actual)
	sort.Strings(keys)
	if len(actual) != len(keys) {
		t.Fatalf("JSON keys = %v, want %v", actual, keys)
	}
	for i := range keys {
		if actual[i] != keys[i] {
			t.Fatalf("JSON keys = %v, want %v", actual, keys)
		}
	}
}

func requireJSONArray(t *testing.T, value any, name string) []any {
	t.Helper()
	items, ok := value.([]any)
	if !ok {
		t.Fatalf("%s = %#v, want non-null array", name, value)
	}
	return items
}

func TestPublicJSONDocumentShapes(t *testing.T) {
	cli := newTestCLI()
	t.Run("version", func(t *testing.T) {
		code, stdout, stderr := cli.run(t, []string{"version", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("version = (%d, %q, %q)", code, stdout, stderr)
		}
		assertExactJSONKeys(t, decodeJSONObject(t, stdout), "schemaVersion", "version", "commit", "buildDate")
	})

	t.Run("models", func(t *testing.T) {
		cli := newTestCLI()
		cli.useCatalog(&fakeCatalog{models: []pi.ModelProjection{{Provider: "acme", ID: "model"}}})
		code, stdout, stderr := cli.run(t, []string{"models", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("models = (%d, %q, %q)", code, stdout, stderr)
		}
		document := decodeJSONObject(t, stdout)
		assertExactJSONKeys(t, document, "schemaVersion", "models")
		models := requireJSONArray(t, document["models"], "models")
		assertExactJSONKeys(t, models[0].(map[string]any), "provider", "id", "selector")
	})

	t.Run("doctor", func(t *testing.T) {
		cli := newTestCLI()
		cli.useDoctor(readyDoctorDependencies())
		code, stdout, stderr := cli.run(t, []string{"doctor", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("doctor = (%d, %q, %q)", code, stdout, stderr)
		}
		document := decodeJSONObject(t, stdout)
		assertExactJSONKeys(t, document, "schemaVersion", "ready", "checks")
		checks := requireJSONArray(t, document["checks"], "checks")
		assertExactJSONKeys(t, checks[0].(map[string]any), "name", "status", "message")
	})

	t.Run("config show", func(t *testing.T) {
		cli := newTestCLI()
		path := filepath.Join(t.TempDir(), "config.json")
		if err := config.Save(path, config.Config{SchemaVersion: 2, MaxModelWorkers: 3}); err != nil {
			t.Fatal(err)
		}
		cli.useConfigPath(path)
		code, stdout, stderr := cli.run(t, []string{"config", "show", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("config show = (%d, %q, %q)", code, stdout, stderr)
		}
		assertExactJSONKeys(t, decodeJSONObject(t, stdout), "schemaVersion", "defaultModel", "maxModelWorkers")
	})

	t.Run("skill receipt path", func(t *testing.T) {
		cli := newTestCLI()
		cli.useReceiptPath(filepath.Join(t.TempDir(), "skill-install.json"))
		code, stdout, stderr := cli.run(t, []string{"skill", "receipt-path", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("skill receipt-path = (%d, %q, %q)", code, stdout, stderr)
		}
		assertExactJSONKeys(t, decodeJSONObject(t, stdout), "schemaVersion", "receiptPath")
	})

	t.Run("skill status", func(t *testing.T) {
		cli := newTestCLI()
		cli.useReceiptPath(filepath.Join(t.TempDir(), "skill-install.json"))
		code, stdout, stderr := cli.run(t, []string{"skill", "status", "--json"}, "")
		if code != 3 || stderr != "" {
			t.Fatalf("skill status = (%d, %q, %q)", code, stdout, stderr)
		}
		document := decodeJSONObject(t, stdout)
		assertExactJSONKeys(t, document, "schemaVersion", "receiptPath", "status", "verifiedTargets", "trackedTargets", "affectedTargets", "recovery", "externalInspection")
		requireJSONArray(t, document["verifiedTargets"], "verifiedTargets")
		requireJSONArray(t, document["trackedTargets"], "trackedTargets")
		requireJSONArray(t, document["affectedTargets"], "affectedTargets")
		requireJSONArray(t, document["recovery"], "recovery")
		external := document["externalInspection"].(map[string]any)
		assertExactJSONKeys(t, external, "state", "targets")
		requireJSONArray(t, external["targets"], "externalInspection.targets")

		cli.env.inspectReceipt = func(string) (skillinstall.Inspection, error) {
			return skillinstall.Inspection{
				SchemaVersion:    skillinstall.SchemaVersion,
				ReceiptPath:      "/receipt.json",
				Status:           skillinstall.StatusStale,
				InstallerVersion: "0.5.0",
				ProgramVersion:   "0.6.0",
				VerifiedTargets:  []string{},
				TrackedTargets:   []string{},
				AffectedTargets:  []skillinstall.AffectedTarget{},
				Recovery:         []string{skillinstall.SafeRecoveryCommand},
				ExternalInspection: skillinstall.ExternalInspection{
					State:   skillinstall.ExternalInspectionUnavailable,
					Targets: []skillinstall.ExternalTarget{},
				},
			}, nil
		}
		code, stdout, stderr = cli.run(t, []string{"skill", "status", "--json"}, "")
		if code != 3 || stderr != "" {
			t.Fatalf("skill status with versions = (%d, %q, %q)", code, stdout, stderr)
		}
		versioned := decodeJSONObject(t, stdout)
		assertExactJSONKeys(t, versioned, "schemaVersion", "receiptPath", "status", "installerVersion", "programVersion", "verifiedTargets", "trackedTargets", "affectedTargets", "recovery", "externalInspection")
	})

	t.Run("runs list", func(t *testing.T) {
		cli := newTestCLI()
		dir := t.TempDir()
		cli.useRecordsDir(t, dir)
		writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws", 1, true, "completed", "")
		code, stdout, stderr := cli.run(t, []string{"runs", "list", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("runs list = (%d, %q, %q)", code, stdout, stderr)
		}
		document := decodeJSONObject(t, stdout)
		assertExactJSONKeys(t, document, "schemaVersion", "runs")
		runs := requireJSONArray(t, document["runs"], "runs")
		assertExactJSONKeys(t, runs[0].(map[string]any), "runId", "startedAt", "workspace", "tasks", "models", "outcome", "path")
	})

	t.Run("runs prune", func(t *testing.T) {
		cli := newTestCLI()
		dir := t.TempDir()
		cli.useRecordsDir(t, dir)
		writeListRecord(t, dir, "20260830T101500Z-1", deadPID, "2026-08-30T10:15:00Z", "/ws", 1, true, "completed", "")
		code, stdout, stderr := cli.run(t, []string{"runs", "prune", "--keep", "0", "--yes", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("runs prune = (%d, %q, %q)", code, stdout, stderr)
		}
		document := decodeJSONObject(t, stdout)
		assertExactJSONKeys(t, document, "schemaVersion", "deleted", "keptNewest", "keptRunning", "keptUnreadable")
		requireJSONArray(t, document["deleted"], "deleted")
		requireJSONArray(t, document["keptRunning"], "keptRunning")
		requireJSONArray(t, document["keptUnreadable"], "keptUnreadable")
	})

	t.Run("run", func(t *testing.T) {
		cli := newTestCLI()
		newGitWorkspace(t)
		// The fake Pi offers no max thinking level but does offer high, so the
		// worker falls back to the nearest available level and warns, and it
		// writes a session file: every optional worker key is present.
		fakePi := backgroundHappyScript("done")
		fakePi.TriggerSequences = map[string][][]script.Step{
			"get_state": {
				{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium","isStreaming":false}`)}}},
				{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"high","isStreaming":false}`)}}},
			},
		}
		fakePi.Triggers["get_available_thinking_levels"] = []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(`{"levels":["off","medium","high"]}`)}}}
		fakePi.Triggers["set_thinking_level"] = []script.Step{{Response: &script.Response{Success: true}}}
		cli.useFakePi(t, fakePi)
		code, stdout, stderr := cli.run(t, []string{"run", "--model", "acme/m-1", "--thinking", "max", "--task", "work", "--json"}, "")
		if code != 0 || withoutRunLine(t, stderr) != "pi-worker: worker 1: requested thinking=max unavailable; continuing with nearest available thinking=high\n" {
			t.Fatalf("run = (%d, %q, %q)", code, stdout, stderr)
		}
		document := decodeJSONObject(t, stdout)
		assertExactJSONKeys(t, document, "changes", "outcome", "schemaVersion", "status", "workers")
		if document["outcome"] != "completed" {
			t.Fatalf("outcome = %v, want completed", document["outcome"])
		}
		workers := requireJSONArray(t, document["workers"], "workers")
		assertExactJSONKeys(t, workers[0].(map[string]any), "model", "requestedThinkingLevel", "thinkingLevel", "thinkingFallback", "warning", "explanation", "status", "acceptedAt", "startedAt", "finishedAt", "executionTimeout", "transcript")
	})

	t.Run("worktrees list", func(t *testing.T) {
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
		code, stdout, stderr := cli.run(t, []string{"worktrees", "list", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("worktrees list = (%d, %q, %q)", code, stdout, stderr)
		}
		document := decodeJSONObject(t, stdout)
		assertExactJSONKeys(t, document, "schemaVersion", "worktrees")
		worktrees := requireJSONArray(t, document["worktrees"], "worktrees")
		if len(worktrees) != 2 {
			t.Fatalf("worktrees len = %d, want 2", len(worktrees))
		}
		first := worktrees[0].(map[string]any)
		second := worktrees[1].(map[string]any)
		assertExactJSONKeys(t, first, "name", "path", "branch", "dirty", "merged")
		assertExactJSONKeys(t, second, "name", "path", "branch", "dirty", "merged")
		if first["name"] != "alpha" || second["name"] != "bravo" {
			t.Fatalf("worktrees order = %v %v, want alpha bravo", first["name"], second["name"])
		}
		if first["path"] != alphaPath || second["path"] != bravoPath {
			t.Fatalf("worktrees paths = %v %v, want %q %q", first["path"], second["path"], alphaPath, bravoPath)
		}
	})

	t.Run("worktrees remove", func(t *testing.T) {
		repo := canonicalRepo(t, newGitWorkspace(t))
		wtPath, branch, err := prepareWorktree(context.Background(), repo, "probe")
		if err != nil {
			t.Fatalf("prepareWorktree: %v", err)
		}
		code, stdout, stderr := cli.run(t, []string{"worktrees", "remove", "probe", "--yes", "--json"}, "")
		if code != 0 || stderr != "" {
			t.Fatalf("worktrees remove = (%d, %q, %q)", code, stdout, stderr)
		}
		document := decodeJSONObject(t, stdout)
		assertExactJSONKeys(t, document, "schemaVersion", "removed")
		removed, ok := document["removed"].(map[string]any)
		if !ok {
			t.Fatalf("removed = %#v, want object", document["removed"])
		}
		assertExactJSONKeys(t, removed, "name", "path", "branch")
		if removed["name"] != "probe" || removed["path"] != wtPath || removed["branch"] != branch {
			t.Fatalf("removed = %#v, want name probe path %q branch %q", removed, wtPath, branch)
		}
		_ = repo
	})
}

// runWhileFakePiHolds runs args against a fake Pi that holds its prompt,
// calls during once the worker is in flight, and returns what the run
// printed: during changes the workspace the way a worker's tools would.
func (cli *testCLI) runWhileFakePiHolds(t *testing.T, args []string, during func()) (int, string, string) {
	t.Helper()
	cli.useFakePi(t, heldHappyScript("done", 2000))
	var code int
	var stdout, stderr string
	done := make(chan struct{})
	go func() {
		defer close(done)
		code, stdout, stderr = cli.run(t, args, "")
	}()
	waitForRequestLog(t, os.Getenv("FAKEPI_LOG"), "prompt")
	during()
	<-done
	return code, stdout, stderr
}

func TestRunJSONGitObjectExactKeysWithBranchAndStash(t *testing.T) {
	cli := newTestCLI()
	repo := newGitWorkspace(t)
	code, stdout, stderr := cli.runWhileFakePiHolds(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--json"}, func() {
		gitRun(t, repo, "checkout", "-q", "-b", "feature")
		if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("stashed\n"), 0o644); err != nil {
			t.Errorf("write file: %v", err)
			return
		}
		gitRun(t, repo, "stash", "push", "-q", "-m", "saved")
	})
	if code != 0 || withoutRunLine(t, stderr) != "" {
		t.Fatalf("run = (%d, %q, %q)", code, stdout, stderr)
	}
	document := decodeJSONObject(t, stdout)
	assertExactJSONKeys(t, document, "changes", "git", "outcome", "schemaVersion", "status", "workers")
	git, ok := document["git"].(map[string]any)
	if !ok {
		t.Fatalf("git = %#v, want object", document["git"])
	}
	assertExactJSONKeys(t, git, "before", "after", "stash")
	before, ok := git["before"].(map[string]any)
	if !ok {
		t.Fatalf("git.before = %#v, want object", git["before"])
	}
	after, ok := git["after"].(map[string]any)
	if !ok {
		t.Fatalf("git.after = %#v, want object", git["after"])
	}
	assertExactJSONKeys(t, before, "head", "branch", "dirty", "stashes")
	assertExactJSONKeys(t, after, "head", "branch", "dirty", "stashes")
	if branch, ok := before["branch"].(string); !ok || branch == "" {
		t.Fatalf("git.before.branch = %v, want the fixture's initial branch", before["branch"])
	}
	if after["branch"] != "feature" {
		t.Fatalf("git.after.branch = %v, want feature", after["branch"])
	}
	if before["stashes"] != float64(0) {
		t.Fatalf("git.before.stashes = %v, want 0", before["stashes"])
	}
	if after["stashes"] != float64(1) {
		t.Fatalf("git.after.stashes = %v, want 1", after["stashes"])
	}
	stash, ok := git["stash"].(map[string]any)
	if !ok {
		t.Fatalf("git.stash = %#v, want object", git["stash"])
	}
	assertExactJSONKeys(t, stash, "added")
	if len(requireJSONArray(t, stash["added"], "git.stash.added")) != 1 {
		t.Fatalf("git.stash.added = %v, want one entry", stash["added"])
	}
}

func TestRunJSONGitObjectExactKeysOmitsDetachedBranch(t *testing.T) {
	cli := newTestCLI()
	repo := newGitWorkspace(t)
	gitRun(t, repo, "checkout", "--detach", "HEAD")
	code, stdout, stderr := cli.runWhileFakePiHolds(t, []string{"run", "--model", "acme/m-1", "--task", "work", "--json"}, func() {
		if err := os.WriteFile(filepath.Join(repo, "file.txt"), []byte("two\n"), 0o644); err != nil {
			t.Errorf("write file: %v", err)
			return
		}
		gitRun(t, repo, "add", "file.txt")
		gitRun(t, repo, "commit", "-q", "-m", "detached")
	})
	if code != 0 || withoutRunLine(t, stderr) != "" {
		t.Fatalf("run = (%d, %q, %q)", code, stdout, stderr)
	}
	document := decodeJSONObject(t, stdout)
	assertExactJSONKeys(t, document, "changes", "git", "outcome", "schemaVersion", "status", "workers")
	git, ok := document["git"].(map[string]any)
	if !ok {
		t.Fatalf("git = %#v, want object", document["git"])
	}
	assertExactJSONKeys(t, git, "before", "after")
	before, ok := git["before"].(map[string]any)
	if !ok {
		t.Fatalf("git.before = %#v, want object", git["before"])
	}
	after, ok := git["after"].(map[string]any)
	if !ok {
		t.Fatalf("git.after = %#v, want object", git["after"])
	}
	assertExactJSONKeys(t, before, "head", "dirty", "stashes")
	assertExactJSONKeys(t, after, "head", "dirty", "stashes")
	if _, present := before["branch"]; present {
		t.Fatalf("git.before unexpectedly carries branch: %v", before)
	}
	if _, present := after["branch"]; present {
		t.Fatalf("git.after unexpectedly carries branch: %v", after)
	}
}

func TestDurableReceiptJSONShape(t *testing.T) {
	receipt := skillinstall.Receipt{
		SchemaVersion:    skillinstall.SchemaVersion,
		InstallerVersion: "0.1.0",
		SkillsVersion:    skillinstall.PinnedSkillsVersion,
		Outcome:          skillinstall.OutcomeSkipped,
		Targets:          []skillinstall.Target{},
		AffectedTargets:  []skillinstall.AffectedTarget{},
		Recovery:         []string{},
	}
	data, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	document := decodeJSONObject(t, string(data))
	assertExactJSONKeys(t, document, "schemaVersion", "installerVersion", "skillsVersion", "outcome", "targets", "affectedTargets", "recovery")
	requireJSONArray(t, document["targets"], "targets")
	requireJSONArray(t, document["affectedTargets"], "affectedTargets")
	requireJSONArray(t, document["recovery"], "recovery")

	path := filepath.Join(t.TempDir(), "receipt.json")
	if err := os.WriteFile(path, append(data, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := skillinstall.Load(path); err != nil {
		t.Fatalf("load durable receipt: %v", err)
	}
}
