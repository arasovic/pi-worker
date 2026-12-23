package cli

import (
	"bytes"
	"context"
	"io"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/background"
	"github.com/arasovic/pi-worker/internal/doctor"
	"github.com/arasovic/pi-worker/internal/pi"
)

// testMachine is the environment every testCLI starts from: a verified Pi
// version and no file of the user's. TestMain builds it once.
var testMachine environment

// testCLI runs command lines against its own copy of the machine, which a
// test changes before it runs them.
type testCLI struct{ env environment }

func newTestCLI() *testCLI { return &testCLI{env: testMachine} }

func (cli *testCLI) app(stdin io.Reader, stdout, stderr io.Writer) *app {
	return &app{stdin: stdin, stdout: stdout, stderr: stderr, env: cli.env}
}

// main runs one command line as Main does.
func (cli *testCLI) main(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	return cli.app(stdin, stdout, stderr).run(args)
}

// execute runs one command line whose work is cancelled by ctx, so that a test
// never sends a signal to its own process.
func (cli *testCLI) execute(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	a := cli.app(stdin, stdout, stderr)
	a.env.signalContext = func() (context.Context, context.CancelFunc) { return ctx, func() {} }
	return a.run(args)
}

func (cli *testCLI) run(t *testing.T, args []string, stdin string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	ran := separateRunSeconds(args)
	code := cli.main(args, strings.NewReader(stdin), &stdout, &stderr)
	ran(code)
	return code, stdout.String(), stderr.String()
}

func (cli *testCLI) runContext(t *testing.T, ctx context.Context, args []string, stdin string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	ran := separateRunSeconds(args)
	code := cli.execute(ctx, args, strings.NewReader(stdin), &stdout, &stderr)
	ran(code)
	return code, stdout.String(), stderr.String()
}

// useRecordsDir keeps runs under dir, with no older background directory.
func (cli *testCLI) useRecordsDir(t *testing.T, dir string) {
	t.Helper()
	cli.env.recordsDir = func() (string, error) { return dir, nil }
	cli.useLegacyRoot(t.TempDir())
}

func (cli *testCLI) useLegacyRoot(root string) {
	cli.env.legacyRoot = func() (string, error) { return root, nil }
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

// useManager starts and reads every run through manager.
func (cli *testCLI) useManager(manager *background.Manager) {
	cli.env.newManager = func(string, string, string, int) (*background.Manager, error) { return manager, nil }
}

func (cli *testCLI) useReceiptPath(path string) {
	cli.env.receiptPath = func() (string, error) { return path, nil }
}
