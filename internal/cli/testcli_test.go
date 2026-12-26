package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/doctor"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/piversion"
	"github.com/arasovic/pi-worker/internal/testutil/gitenv"
)

var (
	// testMachine is the environment every testCLI starts from: a verified Pi
	// version and no file of the user's.
	testMachine environment
	// scratchDir holds what the test binary builds and writes.
	scratchDir, fakePiBin string
)

const (
	interruptHelperEnv = "PI_WORKER_INTERRUPT_HELPER"
	// With piStubEnv set the test binary is a `pi` that prints no version.
	piStubEnv = "PI_WORKER_CLI_PI_STUB"
)

func TestMain(m *testing.M) {
	if os.Getenv(piStubEnv) == "1" {
		fmt.Println("secret-token")
		fmt.Fprintln(os.Stderr, "secret-token")
		os.Exit(0)
	}
	// The interrupt helper runs with an almost empty environment, where the
	// fake Pi cannot be built, and never reaches a worker.
	if os.Getenv(interruptHelperEnv) == "1" {
		os.Exit(m.Run())
	}
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	gitenv.UnsetRepository()
	dir, err := os.MkdirTemp("", "pi-worker-cli-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "create scratch directory: %v\n", err)
		return 1
	}
	defer os.RemoveAll(dir)
	scratchDir, fakePiBin = dir, filepath.Join(dir, "fakepi")
	if out, err := exec.Command("go", "build", "-o", fakePiBin, "github.com/arasovic/pi-worker/internal/testutil/fakepi").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build fakepi: %v\n%s", err, out)
		return 1
	}
	// "skill install" would change the home directory of the user.
	os.Setenv("HOME", "/nonexistent")
	os.Unsetenv("XDG_CONFIG_HOME")
	testMachine = systemEnvironment()
	testMachine.probeVersion = func(context.Context) (string, error) { return piversion.VerifiedVersion, nil }
	// A fresh records directory per command line, because run ids from one
	// second would collide.
	testMachine.recordsDir = func() (string, error) { return os.MkdirTemp(dir, "records-*") }
	testMachine.configPath = func() (string, error) { return filepath.Join(dir, "config.json"), nil }
	testMachine.legacyRoot = func() (string, error) { return filepath.Join(dir, "background"), nil }
	return m.Run()
}

// testCLI runs command lines against its own copy of the machine, which a
// test changes before it runs them.
type testCLI struct {
	env environment
	// lastRunSecond is the second the latest `run` that may have started a
	// run returned in.
	lastRunSecond time.Time
}

func newTestCLI() *testCLI { return &testCLI{env: testMachine} }

func (cli *testCLI) app(stdin io.Reader, stdout, stderr io.Writer) *app {
	return &app{stdin: stdin, stdout: stdout, stderr: stderr, env: cli.env}
}

// execute runs one command line whose work is cancelled by ctx, so that a test
// never sends a signal to its own process.
func (cli *testCLI) execute(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	a := cli.app(stdin, stdout, stderr)
	a.env.signalContext = func() (context.Context, context.CancelFunc) { return ctx, func() {} }
	return cli.runApp(a, args)
}

func (cli *testCLI) runApp(a *app, args []string) int {
	ran := cli.separateRunSeconds(args)
	code := a.run(args)
	ran(code)
	return code
}

func (cli *testCLI) run(t *testing.T, args []string, stdin string) (int, string, string) {
	t.Helper()
	return cli.runReader(t, args, strings.NewReader(stdin))
}

func (cli *testCLI) runContext(t *testing.T, ctx context.Context, args []string, stdin string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := cli.execute(ctx, args, strings.NewReader(stdin), &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func (cli *testCLI) runReader(t *testing.T, args []string, stdin io.Reader) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := cli.runApp(cli.app(stdin, &stdout, &stderr), args)
	return code, stdout.String(), stderr.String()
}

// separateRunSeconds keeps the runs of one testCLI in distinct seconds: a run
// id is the start second plus the pid, which all in-process runs share.
func (cli *testCLI) separateRunSeconds(args []string) (ran func(code int)) {
	if len(args) == 0 || args[0] != "run" {
		return func(int) {}
	}
	if !time.Now().Truncate(time.Second).After(cli.lastRunSecond) {
		time.Sleep(time.Until(cli.lastRunSecond.Add(time.Second)))
	}
	return func(code int) {
		if code != exitUsage {
			cli.lastRunSecond = time.Now().Truncate(time.Second)
		}
	}
}

// useRecordsDir keeps runs under dir, with no older background directory.
func (cli *testCLI) useRecordsDir(t *testing.T, dir string) {
	t.Helper()
	cli.env.recordsDir = func() (string, error) { return dir, nil }
	legacy := filepath.Join(t.TempDir(), "background")
	cli.env.legacyRoot = func() (string, error) { return legacy, nil }
}

func (cli *testCLI) useTerminal(answers bool) {
	cli.env.isTerminal = func() bool { return answers }
}

func (cli *testCLI) useConfigPath(path string) {
	cli.env.configPath = func() (string, error) { return path, nil }
}

func (cli *testCLI) useCatalog(catalog pi.ModelCatalog) {
	cli.env.catalog = func() pi.ModelCatalog { return catalog }
}

func (cli *testCLI) useDoctor(deps doctor.Dependencies) {
	cli.env.doctorDependencies = func(debug *pi.DebugSink) doctor.Dependencies {
		deps.Debug = debug
		return deps
	}
}

func (cli *testCLI) useReceiptPath(path string) {
	cli.env.receiptPath = func() (string, error) { return path, nil }
}

// stubCatalog answers a catalog query with models and err, after during.
type stubCatalog struct {
	models []pi.ModelProjection
	err    error
	during func(context.Context)
	asked  []pi.CatalogRequest
}

func (c *stubCatalog) List(ctx context.Context, request pi.CatalogRequest) ([]pi.ModelProjection, error) {
	c.asked = append(c.asked, request)
	if c.during != nil {
		c.during(ctx)
	}
	return slices.Clone(c.models), c.err
}

// unreadableInput fails every read and remembers that one was tried.
type unreadableInput struct{ read bool }

func (r *unreadableInput) Read([]byte) (int, error) {
	r.read = true
	return 0, errors.New("stdin was read")
}
