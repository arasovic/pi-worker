package cli

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/config"
	"github.com/arasovic/pi-worker/internal/doctor"
	"github.com/arasovic/pi-worker/internal/gitchange"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/piversion"
)

// readyDoctor is a machine that passes every check, listing its models from
// catalog.
func readyDoctor(catalog *stubCatalog) doctor.Dependencies {
	catalog.models = []pi.ModelProjection{{Provider: "acme", ID: "model"}}
	return doctor.Dependencies{
		Lookup:  func(string) (string, error) { return "pi", nil },
		Version: func(context.Context, string) (string, error) { return piversion.VerifiedVersion, nil },
		LoadConfig: func() (config.Config, error) {
			return config.Config{SchemaVersion: 1, DefaultModel: "acme/model"}, nil
		},
		CatalogFactory: func(string) pi.ModelCatalog { return catalog },
		Workspace:      func() (string, error) { return ".", nil },
		InspectGit: func(context.Context, string) (*gitchange.State, error) {
			return &gitchange.State{Head: "deadbeef", Branch: "main"}, nil
		},
	}
}

func TestDoctorReport(t *testing.T) {
	cli := newTestCLI()
	catalog := &stubCatalog{}
	cli.useDoctor(readyDoctor(catalog))
	catalog.during = func(ctx context.Context) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) < 29*time.Second || time.Until(deadline) > 30*time.Second {
			t.Errorf("catalog deadline = %v (%t), want the 30s default", time.Until(deadline), ok)
		}
		catalog.asked[len(catalog.asked)-1].Debug.Worker(1).Log("rpc=get_available_models")
	}
	supported := "Pi version " + piversion.VerifiedVersion + " is supported"
	code, stdout, stderr := cli.run(t, []string{"doctor"}, "")
	want := "pi-executable: ok - Pi executable found\n" +
		"pi-version: ok - " + supported + "\n" +
		"config: ok - Pi-worker configuration is valid\n" +
		"model-catalog: ok - Pi model catalog is available\n" +
		"default-model: ok - Configured default model is available\n" +
		"workspace: ok - Workspace is inside a confirmed git work tree\n" +
		"ready: yes\n"
	if code != 0 || stdout != want || stderr != "" {
		t.Errorf("doctor = (%d, %q, %q), want %q", code, stdout, stderr, want)
	}

	// Debug lines stay off the document.
	code, stdout, stderr = cli.run(t, []string{"doctor", "--json", "--debug"}, "")
	check := func(name, message string) string {
		return `{"name":"` + name + `","status":"ok","message":"` + message + `"}`
	}
	want = `{"schemaVersion":1,"ready":true,"checks":[` + strings.Join([]string{
		check("pi-executable", "Pi executable found"),
		check("pi-version", supported),
		check("config", "Pi-worker configuration is valid"),
		check("model-catalog", "Pi model catalog is available"),
		check("default-model", "Configured default model is available"),
		check("workspace", "Workspace is inside a confirmed git work tree"),
	}, ",") + "]}\n"
	if code != 0 || stdout != want || !strings.Contains(stderr, "rpc=get_available_models") {
		t.Errorf("doctor --json --debug = (%d, %q, %q), want %q and the debug line", code, stdout, stderr, want)
	}

	deps := readyDoctor(&stubCatalog{})
	deps.Lookup = func(string) (string, error) { return "", errors.New("missing") }
	cli.useDoctor(deps)
	code, stdout, stderr = cli.run(t, []string{"doctor"}, "")
	if code != 3 || !strings.HasPrefix(stdout, "pi-executable: failed - ") || !strings.HasSuffix(stdout, "ready: no\n") || stderr != "" {
		t.Errorf("doctor without Pi = (%d, %q, %q), want exit 3 and a report that is not ready", code, stdout, stderr)
	}
}

// An inspection that did not finish prints no report, which could claim a
// readiness the remaining checks never established. The cause is not printed
// either, as it may carry text that is not safe to show.
func TestDoctorAborted(t *testing.T) {
	for _, format := range []string{"doctor", "doctor --json"} {
		for _, test := range []struct {
			name   string
			change func(*doctor.Dependencies, *stubCatalog, context.CancelFunc)
			flags  []string
			code   int
			stderr string
		}{
			{
				name: "broken catalog",
				change: func(_ *doctor.Dependencies, catalog *stubCatalog, _ context.CancelFunc) {
					catalog.err = &pi.ProtocolError{Message: "bad secret-token"}
				},
				code:   9,
				stderr: "the model catalog could not be inspected; run `pi-worker models` for the detailed error",
			},
			{
				name: "timeout",
				change: func(deps *doctor.Dependencies, _ *stubCatalog, _ context.CancelFunc) {
					deps.Version = func(ctx context.Context, _ string) (string, error) {
						<-ctx.Done()
						return "", ctx.Err()
					}
				},
				flags:  []string{"--timeout", "1ms"},
				code:   7,
				stderr: "doctor timed out",
			},
			{
				name: "cancelled",
				change: func(deps *doctor.Dependencies, catalog *stubCatalog, cancel context.CancelFunc) {
					catalog.during = func(context.Context) { cancel() }
				},
				code:   8,
				stderr: "doctor cancelled",
			},
		} {
			cli := newTestCLI()
			ctx, cancel := context.WithCancel(context.Background())
			catalog := &stubCatalog{}
			deps := readyDoctor(catalog)
			test.change(&deps, catalog, cancel)
			cli.useDoctor(deps)
			code, stdout, stderr := cli.runContext(t, ctx, append(strings.Fields(format), test.flags...), "")
			if want := "pi-worker: " + test.stderr + "\n"; code != test.code || stdout != "" || stderr != want {
				t.Errorf("%s: %s = (%d, %q, %q), want (%d, \"\", %q)", test.name, format, code, stdout, stderr, test.code, want)
			}
			cancel()
		}
	}
}
