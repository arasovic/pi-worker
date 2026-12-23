package cli

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
)

// "models" sorts by provider and then id, so that "acme" comes before
// "acme-x", and leaves out what no selector can name.
func TestModels(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	one := []pi.ModelProjection{
		{Provider: "zeta", ID: "last"}, {Provider: "acme-x", ID: "a"}, {Provider: "acme", ID: "z/upstream:free"}, {Provider: "a/b", ID: "c"}, {Provider: "acme", ID: "a"},
	}
	two := append([]pi.ModelProjection{{Provider: "d/e", ID: "f"}}, one...)
	const selectors = "acme/a\nacme/z/upstream:free\nacme-x/a\nzeta/last\n"
	const document = `{"schemaVersion":1,"models":[{"provider":"acme","id":"a","selector":"acme/a"},` +
		`{"provider":"acme","id":"z/upstream:free","selector":"acme/z/upstream:free"},` +
		`{"provider":"acme-x","id":"a","selector":"acme-x/a"},{"provider":"zeta","id":"last","selector":"zeta/last"}]}` + "\n"
	for _, test := range []struct {
		args           string
		models         []pi.ModelProjection
		stdout, stderr string
	}{
		{args: "models", models: one, stdout: selectors, stderr: "pi-worker: 1 catalog entry cannot be named and was left out\n"},
		{args: "models --json", models: two, stdout: document, stderr: "pi-worker: 2 catalog entries cannot be named and were left out\n"},
		{args: "models"},
		{args: "models --json", stdout: `{"schemaVersion":1,"models":[]}` + "\n"},
	} {
		cli := newTestCLI()
		catalog := &stubCatalog{models: test.models, during: func(ctx context.Context) {
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < 29*time.Second || time.Until(deadline) > 30*time.Second {
				t.Errorf("catalog deadline = %v (%t), want the 30s default", time.Until(deadline), ok)
			}
		}}
		cli.useCatalog(catalog)
		code, stdout, stderr := cli.run(t, strings.Fields(test.args), "")
		if code != 0 || stdout != test.stdout || stderr != test.stderr {
			t.Errorf("%s = (%d, %q, %q), want (0, %q, %q)", test.args, code, stdout, stderr, test.stdout, test.stderr)
		}
		if len(catalog.asked) != 1 || catalog.asked[0].Workspace != cwd || catalog.asked[0].Debug != nil {
			t.Errorf("%s asked %+v, want one request for %s without debug", test.args, catalog.asked, cwd)
		}
	}
}

func TestModelsDebugStaysOnStderr(t *testing.T) {
	cli := newTestCLI()
	catalog := &stubCatalog{}
	catalog.during = func(context.Context) { catalog.asked[0].Debug.Worker(1).Log("rpc=get_available_models") }
	cli.useCatalog(catalog)
	code, stdout, stderr := cli.run(t, []string{"models", "--json", "--debug"}, "")
	if code != 0 || stdout != `{"schemaVersion":1,"models":[]}`+"\n" || !strings.Contains(stderr, "rpc=get_available_models") {
		t.Errorf("models --debug = (%d, %q, %q), want the debug line on stderr alone", code, stdout, stderr)
	}
}

func TestModelsFailures(t *testing.T) {
	for _, test := range []struct {
		name   string
		args   string
		during func(ctx context.Context, cancel context.CancelFunc)
		err    error
		code   int
		stderr string
	}{
		{name: "timeout", args: "models --timeout 1ms", during: func(ctx context.Context, _ context.CancelFunc) { <-ctx.Done() }, err: errors.New("slow"), code: 7, stderr: "timed out: slow"},
		{name: "cancelled", args: "models", during: func(_ context.Context, cancel context.CancelFunc) { cancel() }, err: errors.New("gone"), code: 8, stderr: "cancelled: gone"},
		{name: "not ready", args: "models", err: &pi.ReadinessError{Message: "pi is not ready"}, code: 3, stderr: "pi not ready: pi is not ready"},
		{name: "broken", args: "models --json", err: errors.New("broken"), code: 9, stderr: "broken"},
	} {
		cli := newTestCLI()
		ctx, cancel := context.WithCancel(context.Background())
		catalog := &stubCatalog{err: test.err}
		if test.during != nil {
			catalog.during = func(ctx context.Context) { test.during(ctx, cancel) }
		}
		cli.useCatalog(catalog)
		code, stdout, stderr := cli.runContext(t, ctx, strings.Fields(test.args), "")
		if want := "pi-worker: " + test.stderr + "\n"; code != test.code || stdout != "" || stderr != want {
			t.Errorf("%s = (%d, %q, %q), want (%d, \"\", %q)", test.name, code, stdout, stderr, test.code, want)
		}
		cancel()
	}
}
