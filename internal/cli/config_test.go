package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/config"
	"github.com/arasovic/pi-worker/internal/pi"
)

// configCLI returns a testCLI whose configuration file holds content, or is
// absent when content is empty, and a catalog that offers acme/m.
func configCLI(t *testing.T, content string) (*testCLI, string, *stubCatalog) {
	t.Helper()
	cli := newTestCLI()
	path := filepath.Join(t.TempDir(), "config.json")
	if content != "" {
		writeFile(t, path, content)
	}
	cli.useConfigPath(path)
	catalog := &stubCatalog{models: []pi.ModelProjection{{Provider: "acme", ID: "m"}, {Provider: "acme", ID: "m:free"}}}
	cli.useCatalog(catalog)
	return cli, path, catalog
}

// requireContent fails unless the file at path holds want, or is absent when
// want is empty.
func requireContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if want == "" && errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil || string(got) != want {
		t.Fatalf("%s holds %q (%v), want %q", path, got, err, want)
	}
}

func TestConfigShow(t *testing.T) {
	for _, test := range []struct {
		name, content, human, json string
	}{
		{"no file", "", "default-model: \nmax-model-workers: 3\n", `{"schemaVersion":2,"defaultModel":"","maxModelWorkers":3}`},
		// An older document is shown as the current one and not rewritten.
		{"schema 1", `{"schemaVersion":1,"defaultModel":"acme/old"}`, "default-model: acme/old\nmax-model-workers: 3\n", `{"schemaVersion":2,"defaultModel":"acme/old","maxModelWorkers":3}`},
		{"schema 2", `{"schemaVersion":2,"defaultModel":"acme/m","maxModelWorkers":7}`, "default-model: acme/m\nmax-model-workers: 7\n", `{"schemaVersion":2,"defaultModel":"acme/m","maxModelWorkers":7}`},
	} {
		cli, path, _ := configCLI(t, test.content)
		for args, want := range map[string]string{"config show": test.human, "config show --json": test.json + "\n"} {
			code, stdout, stderr := cli.run(t, strings.Fields(args), "")
			if code != 0 || stdout != want || stderr != "" {
				t.Errorf("%s: %s = (%d, %q, %q), want %q", test.name, args, code, stdout, stderr, want)
			}
		}
		requireContent(t, path, test.content)
	}
}

func TestConfigSetDefaultModel(t *testing.T) {
	const before = `{"schemaVersion":2,"defaultModel":"acme/old","maxModelWorkers":7}`
	cli, path, catalog := configCLI(t, before)
	code, stdout, stderr := cli.run(t, []string{"config", "set", "default-model", "acme/m:free", "--timeout", "1m"}, "")
	if code != 0 || stdout != "default-model: acme/m:free\n" || stderr != "" {
		t.Fatalf("config set = (%d, %q, %q)", code, stdout, stderr)
	}
	workspace, _ := os.Getwd()
	if len(catalog.asked) != 1 || catalog.asked[0] != (pi.CatalogRequest{Workspace: workspace}) {
		t.Errorf("catalog asked with %+v, want once for %s without debug", catalog.asked, workspace)
	}
	want := config.Config{SchemaVersion: 2, DefaultModel: "acme/m:free", MaxModelWorkers: 7}
	if got, err := config.Load(path); err != nil || got != want {
		t.Errorf("saved %+v (%v), want %+v", got, err, want)
	}
	if code, _, _ := cli.run(t, []string{"config", "set", "default-model", "acme/m", "--debug"}, ""); code != 0 || catalog.asked[1].Debug == nil {
		t.Errorf("config set --debug = %d with debug sink %v", code, catalog.asked[1].Debug)
	}
}

// TestConfigSetDefaultModelKeepsAConcurrentChange requires the save to read
// the file again: the catalog query takes long enough for another setter.
func TestConfigSetDefaultModelKeepsAConcurrentChange(t *testing.T) {
	cli, path, catalog := configCLI(t, `{"schemaVersion":2,"defaultModel":"","maxModelWorkers":3}`)
	catalog.during = func(context.Context) {
		writeFile(t, path, `{"schemaVersion":2,"defaultModel":"","maxModelWorkers":11}`)
	}
	code, stdout, stderr := cli.run(t, []string{"config", "set", "default-model", "acme/m"}, "")
	want := config.Config{SchemaVersion: 2, DefaultModel: "acme/m", MaxModelWorkers: 11}
	if got, err := config.Load(path); code != 0 || err != nil || got != want {
		t.Fatalf("config set = (%d, %q, %q), saved %+v (%v), want %+v", code, stdout, stderr, got, err, want)
	}
}

// TestConfigSetDefaultModelRefusals requires nothing to be saved when the
// catalog does not confirm the model.
func TestConfigSetDefaultModelRefusals(t *testing.T) {
	const before = `{"schemaVersion":2,"defaultModel":"acme/old","maxModelWorkers":3}`
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, test := range []struct {
		model  string
		err    error
		during func(context.Context)
		code   int
		stderr string
	}{
		{model: "acme/n:free", code: 3, stderr: "pi-worker: model \"acme/n:free\" is not in the available catalog; no fallback attempted\n"},
		{model: "acme/m", err: errors.New("catalog broke"), code: 9, stderr: "pi-worker: catalog broke\n"},
		{model: "acme/m", err: &pi.ReadinessError{Message: "no pi"}, code: 3, stderr: "pi-worker: pi not ready: no pi\n"},
		// A cancel that the query did not notice still stops the save.
		{model: "acme/m", during: func(context.Context) { cancel() }, code: 8, stderr: "pi-worker: cancelled: context canceled\n"},
	} {
		cli, path, catalog := configCLI(t, before)
		catalog.err, catalog.during = test.err, test.during
		code, stdout, stderr := cli.runContext(t, ctx, []string{"config", "set", "default-model", test.model}, "")
		if code != test.code || stdout != "" || stderr != test.stderr {
			t.Errorf("config set = (%d, %q, %q), want (%d, \"\", %q)", code, stdout, stderr, test.code, test.stderr)
		}
		requireContent(t, path, before)
	}
}

func TestConfigSetMaxModelWorkers(t *testing.T) {
	for _, test := range []struct {
		content string
		want    config.Config
	}{
		{"", config.Config{SchemaVersion: 2, MaxModelWorkers: 7}},
		{`{"schemaVersion":1,"defaultModel":"acme/old"}`, config.Config{SchemaVersion: 2, DefaultModel: "acme/old", MaxModelWorkers: 7}},
	} {
		cli, path, catalog := configCLI(t, test.content)
		code, stdout, stderr := cli.run(t, []string{"config", "set", "max-model-workers", "7"}, "")
		if code != 0 || stdout != "max-model-workers: 7\n" || stderr != "" || len(catalog.asked) != 0 {
			t.Errorf("config set = (%d, %q, %q) with %d catalog queries", code, stdout, stderr, len(catalog.asked))
		}
		if got, err := config.Load(path); err != nil || got != test.want {
			t.Errorf("saved %+v (%v), want %+v", got, err, test.want)
		}
	}
}

// TestConfigRefusesWhatItCannotReadOrWrite requires exit 9 before the catalog
// is asked, with the file or link as it was.
func TestConfigRefusesWhatItCannotReadOrWrite(t *testing.T) {
	const broken = `{"schemaVersion":1,"unknown":true}`
	const good = `{"schemaVersion":1,"defaultModel":"acme/linked"}`
	link := func(t *testing.T, path, target string) {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	commands := []string{"config show", "config set default-model acme/m", "config set max-model-workers 7"}
	for _, test := range []struct {
		name     string
		commands []string
		// setup returns the file whose content must stay.
		setup  func(t *testing.T, path string) (file, content string)
		stderr string
		// mayQuery: the fault only shows at the write, after the catalog.
		mayQuery bool
	}{
		{"a broken file", commands, func(t *testing.T, path string) (string, string) {
			writeFile(t, path, broken)
			return path, broken
		}, "pi-worker: load config <path>: ", false},
		{"a dangling link", commands, func(t *testing.T, path string) (string, string) {
			target := filepath.Join(t.TempDir(), "gone")
			link(t, path, target)
			return target, ""
		}, "symbolic link", false},
		// A link is read through, so show works, and is never written through.
		{"a link to a file", commands[1:], func(t *testing.T, path string) (string, string) {
			target := filepath.Join(t.TempDir(), "dotfiles")
			writeFile(t, target, good)
			link(t, path, target)
			return target, good
		}, "pi-worker: save config <path>: ", true},
	} {
		for _, command := range test.commands {
			cli, path, catalog := configCLI(t, "")
			file, content := test.setup(t, path)
			before, _ := os.Readlink(path)
			code, stdout, stderr := cli.run(t, strings.Fields(command), "")
			want := strings.ReplaceAll(test.stderr, "<path>", path)
			if code != 9 || stdout != "" || !strings.Contains(stderr, want) || !test.mayQuery && len(catalog.asked) != 0 {
				t.Errorf("%s: %s = (%d, %q, %q) with %d catalog queries", test.name, command, code, stdout, stderr, len(catalog.asked))
			}
			requireContent(t, file, content)
			if after, _ := os.Readlink(path); after != before {
				t.Errorf("%s: %s replaced the link", test.name, command)
			}
		}
	}

	cli, path, _ := configCLI(t, "")
	writeFile(t, path+".target", good)
	link(t, path, path+".target")
	if code, stdout, _ := cli.run(t, []string{"config", "show"}, ""); code != 0 || stdout != "default-model: acme/linked\nmax-model-workers: 3\n" {
		t.Errorf("config show through a link = (%d, %q)", code, stdout)
	}
	cli.env.configPath = func() (string, error) { return "", errors.New("no home") }
	if code, _, stderr := cli.run(t, []string{"config", "show"}, ""); code != 9 || stderr != "pi-worker: determine config path: no home\n" {
		t.Errorf("config show without a path = (%d, %q)", code, stderr)
	}
}
