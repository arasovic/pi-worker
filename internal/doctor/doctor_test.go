package doctor

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/config"
	"github.com/arasovic/pi-worker/internal/gitchange"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/piversion"
)

// seeded stands for a secret in the errors that doctor must not repeat.
const seeded = "seeded-credential-value"

var seededError = errors.New("failed: " + seeded)

type catalogFunc func(context.Context, pi.CatalogRequest) ([]pi.ModelProjection, error)

func (f catalogFunc) List(ctx context.Context, request pi.CatalogRequest) ([]pi.ModelProjection, error) {
	return f(ctx, request)
}

func catalogOf(err error, models ...pi.ModelProjection) func(string) pi.ModelCatalog {
	return func(string) pi.ModelCatalog {
		return catalogFunc(func(context.Context, pi.CatalogRequest) ([]pi.ModelProjection, error) { return models, err })
	}
}

var acmeModel = pi.ModelProjection{Provider: "acme", ID: "model"}

func readyDependencies() Dependencies {
	return Dependencies{
		Lookup:         func(string) (string, error) { return "/bin/pi", nil },
		Version:        func(context.Context, string) (string, error) { return piversion.VerifiedVersion, nil },
		LoadConfig:     configWithModel("acme/model", nil),
		CatalogFactory: catalogOf(nil, acmeModel),
		Workspace:      func() (string, error) { return "/work", nil },
		InspectGit: func(context.Context, string) (*gitchange.State, error) {
			return &gitchange.State{Head: "deadbeef"}, nil
		},
	}
}

func configWithModel(model string, err error) func() (config.Config, error) {
	return func() (config.Config, error) {
		return config.Config{SchemaVersion: 2, DefaultModel: model, MaxModelWorkers: 3}, err
	}
}

func TestRunReportsAReadyMachine(t *testing.T) {
	got, err := Run(context.Background(), readyDependencies())
	if err != nil {
		t.Fatal(err)
	}
	want := Result{SchemaVersion: 1, Ready: true, Checks: []Check{
		{"pi-executable", CheckOK, "Pi executable found"},
		{"pi-version", CheckOK, "Pi version " + piversion.VerifiedVersion + " is supported"},
		{"config", CheckOK, "Pi-worker configuration is valid"},
		{"model-catalog", CheckOK, "Pi model catalog is available"},
		{"default-model", CheckOK, "Configured default model is available"},
		{"workspace", CheckOK, "Workspace is inside a confirmed git work tree"},
	}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Run = %+v, want %+v", got, want)
	}
}

func TestRunReportsEachProblem(t *testing.T) {
	const notInWorkTree = "Workspace is not inside a confirmed git work tree; a run there would omit its change manifest and skip its declared-writes check"
	version := func(version string, err error) func(*Dependencies) {
		return func(d *Dependencies) {
			d.Version = func(context.Context, string) (string, error) { return version, err }
		}
	}
	inspectGit := func(state *gitchange.State, err error) func(*Dependencies) {
		return func(d *Dependencies) {
			d.InspectGit = func(context.Context, string) (*gitchange.State, error) { return state, err }
		}
	}
	// want has one letter for each check: o is ok, w warning, f failed.
	for _, tc := range []struct {
		name     string
		edit     func(*Dependencies)
		want     string
		messages map[int]string
		internal bool
	}{
		{
			name: "no Pi executable",
			edit: func(d *Dependencies) {
				d.Lookup = func(string) (string, error) { return "", seededError }
				d.CatalogFactory = func(string) pi.ModelCatalog {
					t.Error("the catalog was asked without an executable")
					return nil
				}
			},
			want:     "ffoffo",
			messages: map[int]string{0: "Pi executable is unavailable", 1: "Pi version could not be checked"},
		},
		{name: "version probe fails", edit: version("", seededError), want: "ofoooo", messages: map[int]string{1: "Pi version could not be checked"}},
		{name: "unverified version", edit: version("0.99.0", nil), want: "owoooo", messages: map[int]string{1: "Pi version 0.99.0 is unverified; verified version is " + piversion.VerifiedVersion}},
		{name: "malformed version", edit: version("pi 0.84.1", nil), want: "ofoooo", messages: map[int]string{1: "Pi version is unsupported"}},
		{
			name:     "no configuration",
			edit:     func(d *Dependencies) { d.LoadConfig = configWithModel("", fs.ErrNotExist) },
			want:     "oowowo",
			messages: map[int]string{2: "No pi-worker configuration found", 4: "No default model is configured"},
		},
		{
			// The model that comes with the error must not be used.
			name:     "invalid configuration",
			edit:     func(d *Dependencies) { d.LoadConfig = configWithModel("acme/model", seededError) },
			want:     "oofofo",
			messages: map[int]string{2: "Pi-worker configuration is invalid", 4: "Configured default model could not be checked"},
		},
		{
			name:     "no default model",
			edit:     func(d *Dependencies) { d.LoadConfig = configWithModel("", nil) },
			want:     "oooowo",
			messages: map[int]string{4: "No default model is configured"},
		},
		{
			name:     "default model not in the catalog",
			edit:     func(d *Dependencies) { d.LoadConfig = configWithModel("acme/other", nil) },
			want:     "oooofo",
			messages: map[int]string{4: "Configured default model is unavailable"},
		},
		{
			// A selector splits at the first slash, so no selector names this model.
			name: "provider with a slash",
			edit: func(d *Dependencies) {
				d.LoadConfig = configWithModel("ac/me/model", nil)
				d.CatalogFactory = catalogOf(nil, pi.ModelProjection{Provider: "ac/me", ID: "model"})
			},
			want: "oooofo",
		},
		{
			name:     "empty catalog",
			edit:     func(d *Dependencies) { d.CatalogFactory = catalogOf(nil) },
			want:     "oooffo",
			messages: map[int]string{3: "Pi model catalog is unavailable"},
		},
		{
			name: "Pi not ready",
			edit: func(d *Dependencies) {
				d.CatalogFactory = catalogOf(&pi.ReadinessError{Message: seeded})
			},
			want: "oooffo",
		},
		{
			name:     "catalog protocol error",
			edit:     func(d *Dependencies) { d.CatalogFactory = catalogOf(&pi.ProtocolError{Message: seeded}) },
			want:     "oooffo",
			internal: true,
		},
		{name: "outside a work tree", edit: inspectGit(nil, nil), want: "ooooow", messages: map[int]string{5: notInWorkTree}},
		{
			// An error comes only after the guard confirmed the work tree.
			name:     "git state cannot be measured",
			edit:     inspectGit(&gitchange.State{}, seededError),
			want:     "ooooow",
			messages: map[int]string{5: "Workspace is inside a confirmed git work tree, but its git state could not be fully measured; a run there would omit its change manifest and skip its declared-writes check"},
		},
		{
			name:     "no git inspector",
			edit:     func(d *Dependencies) { d.InspectGit = nil },
			want:     "ooooow",
			messages: map[int]string{5: "No git inspector is configured; git state was not checked"},
		},
		{
			name: "no workspace",
			edit: func(d *Dependencies) {
				d.Workspace = nil
				d.InspectGit = func(context.Context, string) (*gitchange.State, error) {
					t.Error("git was asked without a workspace")
					return nil, nil
				}
			},
			want:     "oooffw",
			messages: map[int]string{5: "Workspace could not be determined; git state was not checked"},
			internal: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			deps := readyDependencies()
			tc.edit(&deps)
			result, err := Run(context.Background(), deps)
			if tc.internal != (err != nil) || err != nil && (FailureKindOf(err) != FailureInternal || !IsModelCatalogFailure(err)) {
				t.Fatalf("Run error = %v, want a catalog failure: %v", err, tc.internal)
			}
			letters := map[CheckStatus]string{CheckOK: "o", CheckWarning: "w", CheckFailed: "f"}
			got, said := "", ""
			for _, check := range result.Checks {
				got += letters[check.Status]
				said += check.Message
			}
			if got != tc.want || result.Ready == strings.Contains(tc.want, "f") {
				t.Fatalf("checks = %q, ready = %v, want %q: %+v", got, result.Ready, tc.want, result.Checks)
			}
			for i, message := range tc.messages {
				if result.Checks[i].Message != message {
					t.Errorf("check %d message = %q, want %q", i, result.Checks[i].Message, message)
				}
			}
			if err != nil {
				said += err.Error()
			}
			if strings.Contains(said, seeded) {
				t.Errorf("output repeats the cause: %q", said)
			}
		})
	}
}

func TestRunAsksAboutTheExecutableAndWorkspaceItFound(t *testing.T) {
	deps := readyDependencies()
	var asked []string
	deps.Version = func(_ context.Context, executable string) (string, error) {
		asked = append(asked, "version "+executable)
		return piversion.VerifiedVersion, nil
	}
	deps.CatalogFactory = func(executable string) pi.ModelCatalog {
		return catalogFunc(func(_ context.Context, request pi.CatalogRequest) ([]pi.ModelProjection, error) {
			asked = append(asked, "catalog "+executable+" "+request.Workspace)
			return []pi.ModelProjection{acmeModel}, nil
		})
	}
	deps.InspectGit = func(_ context.Context, dir string) (*gitchange.State, error) {
		asked = append(asked, "git "+dir)
		return nil, nil
	}
	if _, err := Run(context.Background(), deps); err != nil {
		t.Fatal(err)
	}
	want := []string{"version /bin/pi", "catalog /bin/pi /work", "git /work"}
	if !reflect.DeepEqual(asked, want) {
		t.Fatalf("asked = %q, want %q", asked, want)
	}
}

func TestRunStopsWhenTheContextEnds(t *testing.T) {
	// Each step ends the context itself and returns an ordinary error. The
	// context wins, and the checks made before it are kept.
	for _, tc := range []struct {
		name   string
		edit   func(*Dependencies, context.CancelFunc)
		checks int
	}{
		{"before the first check", func(_ *Dependencies, cancel context.CancelFunc) { cancel() }, 0},
		{"during the version probe", func(d *Dependencies, cancel context.CancelFunc) {
			d.Version = func(context.Context, string) (string, error) { cancel(); return "", seededError }
		}, 1},
		{"during the catalog", func(d *Dependencies, cancel context.CancelFunc) {
			d.CatalogFactory = func(string) pi.ModelCatalog {
				return catalogFunc(func(context.Context, pi.CatalogRequest) ([]pi.ModelProjection, error) {
					cancel()
					return nil, &pi.ProtocolError{Message: seeded}
				})
			}
		}, 3},
		{"during the git inspection", func(d *Dependencies, cancel context.CancelFunc) {
			d.InspectGit = func(context.Context, string) (*gitchange.State, error) { cancel(); return nil, seededError }
		}, 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			deps := readyDependencies()
			tc.edit(&deps, cancel)
			result, err := Run(ctx, deps)
			if FailureKindOf(err) != FailureCancellation || len(result.Checks) != tc.checks {
				t.Fatalf("Run = %d checks, %v, want %d and a cancellation", len(result.Checks), err, tc.checks)
			}
		})
	}
	t.Run("deadline", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), -1)
		defer cancel()
		if _, err := Run(ctx, readyDependencies()); FailureKindOf(err) != FailureTimeout {
			t.Fatalf("Run error = %v, want a timeout", err)
		}
	})
}

func TestADanglingConfigLinkIsInvalidAndStays(t *testing.T) {
	// The production loader reads the real user configuration directory, so
	// point it at a temporary home.
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	path, err := config.UserPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "absent")
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}

	deps := readyDependencies()
	deps.LoadConfig = loadUserConfig
	result, err := Run(context.Background(), deps)
	if err != nil || result.Ready || result.Checks[2].Status != CheckFailed {
		t.Fatalf("Run = %+v, %v, want a failed config check", result, err)
	}
	if got, err := os.Readlink(path); err != nil || got != target {
		t.Errorf("link = %q, %v, want %q", got, err, target)
	}
}
