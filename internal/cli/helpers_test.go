package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background"
	"github.com/arasovic/pi-worker/internal/runlog"
	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
	"github.com/shirou/gopsutil/v4/process"
)

// go build runs with the directory and environment the test process started
// with: a test may already have left the module or replaced HOME.
var (
	buildDir, _ = os.Getwd()
	buildEnv    = os.Environ()
)

// workerBin builds pi-worker once. A supervisor is a fresh process of the
// program that dispatches role tokens, which the test binary is not.
var workerBin = sync.OnceValues(func() (string, error) {
	path := filepath.Join(scratchDir, "pi-worker")
	build := exec.Command("go", "build", "-o", path, "github.com/arasovic/pi-worker/cmd/pi-worker")
	build.Dir, build.Env = buildDir, buildEnv
	if out, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build pi-worker: %v\n%s", err, out)
	}
	return path, nil
})

// happyScript is a fake Pi that offers acme/m-1 and answers with answer.
func happyScript(answer string) *script.Script {
	text, _ := json.Marshal(map[string]string{"text": answer})
	respond := func(data string) []script.Step {
		return []script.Step{{Response: &script.Response{Success: true, Data: json.RawMessage(data)}}}
	}
	prompt := respond("")
	for _, event := range []string{
		`{"type":"agent_start"}`,
		`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}`,
		`{"type":"turn_end","message":{},"toolResults":[]}`,
		`{"type":"agent_end","messages":[],"willRetry":false}`,
		`{"type":"agent_settled"}`,
	} {
		prompt = append(prompt, script.Step{Event: json.RawMessage(event)})
	}
	return &script.Script{Triggers: map[string][]script.Step{
		"get_state":               respond(`{"model":{"provider":"acme","id":"m-1"},"thinkingLevel":"medium","isStreaming":false}`),
		"get_available_models":    respond(`{"models":[{"provider":"acme","id":"m-1"}]}`),
		"set_model":               respond(`{"provider":"acme","id":"m-1"}`),
		"prompt":                  prompt,
		"get_last_assistant_text": respond(string(text)),
	}}
}

// heldScript is happyScript with the answer held back for hold, so the worker
// stays in flight that long.
func heldScript(answer string, hold time.Duration) *script.Script {
	s := happyScript(answer)
	steps := s.Triggers["prompt"]
	s.Triggers["prompt"] = append([]script.Step{steps[0], {SleepMS: int(hold.Milliseconds())}}, steps[1:]...)
	return s
}

// setFakePiScript points the fake Pi at s and at an empty request log.
func setFakePiScript(t *testing.T, s *script.Script) {
	t.Helper()
	dir := t.TempDir()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatalf("marshal script: %v", err)
	}
	writeFile(t, filepath.Join(dir, "script.json"), string(data))
	t.Setenv("FAKEPI_SCRIPT", filepath.Join(dir, "script.json"))
	t.Setenv("FAKEPI_LOG", filepath.Join(dir, "requests.log"))
}

// useFakePi makes the runs of cli go through a real supervisor and the fake Pi
// answering s, with a records directory and a configuration of this test's
// own. The returned manager reads what those runs write.
func (cli *testCLI) useFakePi(t *testing.T, s *script.Script) *background.Manager {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("supervised runs need a platform that can host a role process")
	}
	bin, err := workerBin()
	if err != nil {
		t.Fatal(err)
	}
	setFakePiScript(t, s)
	root := t.TempDir()
	manager, err := background.NewManager(root, "", t.TempDir(), 1)
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	cli.useRecordsDir(t, root)
	cli.useConfigPath(filepath.Join(t.TempDir(), "config.json"))
	cli.env.piExecutable, cli.env.roleExecutable = fakePiBin, bin
	return manager
}

// fakePiLog returns every request the fake Pi processes received, empty when
// none started.
func fakePiLog(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(os.Getenv("FAKEPI_LOG"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read fake Pi log: %v", err)
	}
	return string(data)
}

// fakePiRequestOrder returns the prompts (P) and answer requests (A) of every
// worker in the order the fake Pi got them.
func fakePiRequestOrder(t *testing.T) string {
	t.Helper()
	var order strings.Builder
	for _, match := range regexp.MustCompile(`"type":"(prompt|get_last_assistant_text)"`).FindAllStringSubmatch(fakePiLog(t), -1) {
		order.WriteByte(map[string]byte{"prompt": 'P', "get_last_assistant_text": 'A'}[match[1]])
	}
	return order.String()
}

// waitUntil polls done until it holds, and fails the test after limit.
func waitUntil(t *testing.T, limit time.Duration, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(limit); !done(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not seen within %v", what, limit)
		}
	}
}

// waitForPrompt waits until a worker has been prompted, so it is mid-run.
func waitForPrompt(t *testing.T) {
	t.Helper()
	waitUntil(t, 30*time.Second, "a prompted worker", func() bool { return strings.Contains(fakePiLog(t), `"type":"prompt"`) })
}

// processAlive reports whether the process pid still runs and, when createTime
// is not zero, is still the one created then. A failed lookup counts as alive.
func processAlive(pid int, createTime int64) bool {
	alive, err := process.PidExists(int32(pid))
	if err != nil || !alive {
		return err != nil
	}
	if createTime == 0 {
		return true
	}
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return true
	}
	seen, err := p.CreateTime()
	return err != nil || seen == createTime
}

func waitForProcessGone(t *testing.T, what string, pid int) {
	t.Helper()
	waitUntil(t, 10*time.Second, what+" "+strconv.Itoa(pid)+" gone", func() bool { return !processAlive(pid, 0) })
}

// readPIDFile waits for the pid file the fake Pi writes at startup.
func readPIDFile(t *testing.T, path string) (pid int) {
	t.Helper()
	waitUntil(t, 30*time.Second, "pid file "+path, func() bool {
		data, err := os.ReadFile(path)
		if err == nil {
			pid, err = strconv.Atoi(string(data))
		}
		return err == nil
	})
	return pid
}

// lockedBuffer is a strings.Builder safe to read while a command writes.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// inFlightRun is one command driven from a goroutine, so that a test can act
// while it still waits.
type inFlightRun struct {
	done   chan struct{}
	code   int
	stdout lockedBuffer
	stderr lockedBuffer
}

func (cli *testCLI) startInFlight(ctx context.Context, args []string) *inFlightRun {
	r := &inFlightRun{done: make(chan struct{})}
	go func() {
		defer close(r.done)
		r.code = cli.execute(ctx, args, strings.NewReader(""), &r.stdout, &r.stderr)
	}()
	return r
}

// runID returns the identity the run line names, once it is out.
func (r *inFlightRun) runID(t *testing.T) string {
	t.Helper()
	waitUntil(t, 60*time.Second, "the run line", func() bool { return runLinePattern.MatchString(r.stderr.String()) })
	return runIDFromRunLine(t, r.stderr.String())
}

// finish waits for the command to return and returns what it printed.
func (r *inFlightRun) finish(t *testing.T, limit time.Duration) (int, string, string) {
	t.Helper()
	select {
	case <-r.done:
	case <-time.After(limit):
		t.Fatalf("the command did not return within %v; stderr = %q", limit, r.stderr.String())
	}
	return r.code, r.stdout.String(), r.stderr.String()
}

// runLinePattern matches the stderr line `run` prints once its run is
// accepted.
var runLinePattern = regexp.MustCompile(`(?m)^pi-worker: run ([0-9]{8}T[0-9]{6}Z-[0-9]+)\n`)

func runIDFromRunLine(t *testing.T, stderr string) string {
	t.Helper()
	match := runLinePattern.FindStringSubmatch(stderr)
	if match == nil {
		t.Fatalf("stderr = %q, want a run line", stderr)
	}
	return match[1]
}

// withoutRunLine returns stderr without the run line, which must appear once.
func withoutRunLine(t *testing.T, stderr string) string {
	t.Helper()
	if n := len(runLinePattern.FindAllString(stderr, -1)); n != 1 {
		t.Fatalf("stderr = %q, want exactly one run line, got %d", stderr, n)
	}
	return runLinePattern.ReplaceAllString(stderr, "")
}

// newGitWorkspace makes a repository with one commit the working directory and
// returns its path as git spells it.
func newGitWorkspace(t *testing.T) string {
	t.Helper()
	return newGitWorkspaceAt(t, t.TempDir())
}

func newGitWorkspaceAt(t *testing.T, dir string) string {
	t.Helper()
	// Keep the host user's git configuration and commit signing out.
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HOME", t.TempDir())
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dir, "file.txt"), "one\n")
	for _, args := range [][]string{
		{"init", "-q"},
		{"config", "user.email", "test@pi-worker"},
		{"config", "user.name", "pi-worker test"},
		{"add", "file.txt"},
		{"commit", "-q", "-m", "initial"},
	} {
		gitRun(t, dir, args...)
	}
	t.Chdir(dir)
	return dir
}

func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return strings.TrimSpace(string(output))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// deadPID is above any pid the system hands out.
const deadPID = 1 << 30

// writeRecord writes a flat run record of one task in the workspace /ws. An
// empty outcome leaves it unfinished, so pid decides whether it is running or
// interrupted.
func writeRecord(t *testing.T, dir, runID string, pid int, outcome string) string {
	t.Helper()
	return writeRecordOf(t, dir, "/ws", runID, pid, outcome)
}

func writeRecordOf(t *testing.T, dir, workspace, runID string, pid int, outcome string) string {
	t.Helper()
	startedAt, err := runlog.ParseRunID(runID)
	if err != nil {
		t.Fatal(err)
	}
	at := startedAt.Format(time.RFC3339)
	record := fmt.Sprintf(`{"schemaVersion":1,"event":"start","runId":%q,"startedAt":%q,"workspace":%q,"pid":%d,"tasks":[{"model":"acme/m-1"}]}`+"\n", runID, at, workspace, pid)
	if outcome != "" {
		record += fmt.Sprintf(`{"schemaVersion":1,"event":"finish","runId":%q,"finishedAt":%q,"result":{"schemaVersion":1,"outcome":%q}}`+"\n", runID, at, outcome)
	}
	path := filepath.Join(dir, runID+".jsonl")
	writeFile(t, path, record)
	return path
}

// requireExist fails unless every path exists, or with want false unless none
// does.
func requireExist(t *testing.T, want bool, paths ...string) {
	t.Helper()
	for _, path := range paths {
		if _, err := os.Lstat(path); (err == nil) != want || err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Lstat(%s) = %v, want it to exist: %v", path, err, want)
		}
	}
}

// requireContains fails unless text holds every part.
func requireContains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Fatalf("%q does not contain %q", text, part)
		}
	}
}

// decodeObject decodes the one JSON line a command printed.
func decodeObject(t *testing.T, stdout string) map[string]any {
	t.Helper()
	var document map[string]any
	if err := json.Unmarshal([]byte(stdout), &document); err != nil || strings.Count(stdout, "\n") != 1 {
		t.Fatalf("stdout = %.300q, want one JSON line: %v", stdout, err)
	}
	return document
}

// requireKeys fails unless object is a JSON object with exactly these keys and
// returns it.
func requireKeys(t *testing.T, object any, keys string) map[string]any {
	t.Helper()
	fields, ok := object.(map[string]any)
	if want := slices.Sorted(slices.Values(strings.Fields(keys))); !ok || !slices.Equal(slices.Sorted(maps.Keys(fields)), want) {
		t.Fatalf("object = %v, want the keys %v", object, want)
	}
	return fields
}
