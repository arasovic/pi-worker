package releasenotice

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// useInventory replaces the declared modules for one test.
func useInventory(t *testing.T, dependencies []dependency) {
	t.Helper()
	original := inventory
	inventory = dependencies
	t.Cleanup(func() { inventory = original })
}

func writeModuleFile(t *testing.T, cache, path, content string) {
	t.Helper()
	path = filepath.Join(cache, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// twoModules sets up an inventory of two modules with their license files, and
// returns the module cache and the answer of the go command.
func twoModules(t *testing.T) (string, goCommand) {
	t.Helper()
	useInventory(t, []dependency{
		{Module: "example.com/a", Targets: []string{"darwin", "linux"}, LicenseFiles: []string{"LICENSE", "PATENTS"}},
		{Module: "example.com/b", Targets: []string{"linux"}, LicenseFiles: []string{"LICENSE"}},
	})
	cache := t.TempDir()
	writeModuleFile(t, cache, "example.com/a@v1.0.0/LICENSE", "a license")
	writeModuleFile(t, cache, "example.com/a@v1.0.0/PATENTS", "a patents\n")
	writeModuleFile(t, cache, "example.com/b@v2.0.0/LICENSE", "b license\n")
	return cache, func(context.Context, string, ...string) (goRun, error) {
		return goRun{stdout: "example.com/a v1.0.0\nexample.com/b example.com/b v2.0.0\n"}, nil
	}
}

func TestRenderWritesTheDocument(t *testing.T) {
	cache, run := twoModules(t)

	got, err := render(cache, run)

	want := preamble +
		"## example.com/a v1.0.0\nTargets: darwin, linux\n\n### LICENSE\n\na license\n\n### PATENTS\n\na patents\n" +
		"\n## example.com/b v2.0.0\nTargets: linux\n\n### LICENSE\n\nb license\n"
	if err != nil || string(got) != want {
		t.Fatalf("render() = %q, %v, want %q", got, err, want)
	}
	committed, err := os.ReadFile(filepath.Join("..", "..", "THIRD_PARTY_NOTICES"))
	if err != nil || !strings.HasPrefix(string(committed), preamble) {
		t.Fatalf("THIRD_PARTY_NOTICES does not start with the preamble, %v", err)
	}
}

func TestRenderRefusesAnIncompleteDocument(t *testing.T) {
	for _, test := range []struct{ name, remove, want string }{
		{"first license file", "example.com/b@v2.0.0/LICENSE", "read example.com/b v2.0.0 LICENSE"},
		{"further license file", "example.com/a@v1.0.0/PATENTS", "read example.com/a v1.0.0 PATENTS"},
		{"no version from the go command", "", "exit status 1"},
	} {
		t.Run(test.name, func(t *testing.T) {
			cache, run := twoModules(t)
			if test.remove == "" {
				run = func(context.Context, string, ...string) (goRun, error) { return goRun{}, errors.New("exit status 1") }
			} else if err := os.Remove(filepath.Join(cache, filepath.FromSlash(test.remove))); err != nil {
				t.Fatal(err)
			}
			got, err := render(cache, run)
			if got != nil || err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("render() = %q, %v, want an error containing %q", got, err, test.want)
			}
		})
	}
}

func TestVerify(t *testing.T) {
	versions, err := selectedVersions(t.Context(), runGo, inventoryModules())
	if err != nil {
		t.Fatalf("selectedVersions() error = %v", err)
	}
	cache := t.TempDir()
	for _, dep := range inventory {
		for _, file := range dep.LicenseFiles {
			writeModuleFile(t, cache, dep.Module+"@"+versions[dep.Module]+"/"+file, "text\n")
		}
	}
	content, err := Render(cache)
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if err := Verify(content, cache); err != nil {
		t.Errorf("Verify(rendered) error = %v", err)
	}
	if err := Verify(append(content, '\n'), cache); err == nil || !strings.Contains(err.Error(), "differ from rendered output") {
		t.Errorf("Verify(changed) error = %v, want a difference", err)
	}
}

// The inventory is the one place that says what the release archives bundle.
func TestInventoryMatchesTheReleaseBuilds(t *testing.T) {
	versions, err := selectedVersions(t.Context(), runGo, inventoryModules())
	if err != nil {
		t.Fatalf("selectedVersions() error = %v", err)
	}
	built := map[string][]string{} // module to the systems that bundle it
	for _, target := range []string{"darwin/amd64", "darwin/arm64", "linux/amd64", "linux/arm64"} {
		system, arch, _ := strings.Cut(target, "/")
		cmd := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}}{{end}}{{end}}", "./cmd/pi-worker")
		cmd.Env = append(os.Environ(), "GOOS="+system, "GOARCH="+arch, "CGO_ENABLED=0")
		cmd.Dir = filepath.Join("..", "..")
		// Output keeps the download reports of a cold cache apart.
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list for %s: %v", target, err)
		}
		for _, line := range strings.Split(string(out), "\n") {
			module, version, found := strings.Cut(line, " ")
			if !found {
				continue
			}
			if version != versions[module] {
				t.Errorf("%s builds %s %s, and the notices name %q", target, module, version, versions[module])
			}
			if !slices.Contains(built[module], system) {
				built[module] = append(built[module], system)
			}
		}
	}

	declared := map[string][]string{}
	for _, dep := range inventory {
		if _, twice := declared[dep.Module]; twice || len(dep.LicenseFiles) == 0 {
			t.Errorf("%s is declared twice or without a license file", dep.Module)
		}
		declared[dep.Module] = dep.Targets
	}
	if !maps.EqualFunc(built, declared, slices.Equal) {
		t.Errorf("the release builds bundle %v, and the inventory declares %v", built, declared)
	}
}
