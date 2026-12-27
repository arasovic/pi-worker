package skillinstall

import (
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/arasovic/pi-worker/internal/buildinfo"
)

const skillText = "---\nname: pi-worker\n---\n"

// reinstall is spelled out, because a user runs it as printed.
const reinstall = "pi-worker skill install"

// No test installs into the home directory of the user.
func TestMain(m *testing.M) {
	os.Setenv("HOME", "/nonexistent")
	os.Exit(m.Run())
}

// installTarget writes files below dir and returns the target that records them.
func installTarget(t *testing.T, dir, kind string, files map[string]string) Target {
	t.Helper()
	target := Target{Path: dir, Kind: kind}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(name)), files[name])
		target.Files = append(target.Files, FileHash{Path: name, SHA256: hashOf([]byte(files[name]))})
	}
	return target
}

// installSkill writes an intact pi-worker skill at dir.
func installSkill(t *testing.T, dir string) Target {
	t.Helper()
	return installTarget(t, dir, targetKindCanonical, map[string]string{
		IdentityFile: IdentityContent,
		skillFile:    skillText,
		"tool.txt":   "tool",
	})
}

// newReceipt has every list present, which Load requires.
func newReceipt(outcome Outcome, targets ...Target) Receipt {
	return Receipt{
		SchemaVersion:    SchemaVersion,
		InstallerVersion: "1",
		SkillsVersion:    "1.7.0",
		Outcome:          outcome,
		Targets:          append([]Target{}, targets...),
		AffectedTargets:  []AffectedTarget{},
		Recovery:         []string{},
	}
}

// affectedAt is an entry with its advice.
func affectedAt(path string, state AffectedState) AffectedTarget {
	return AffectedTarget{Path: path, State: state, Recovery: []string{"Move " + path + " to another directory, or delete it if you do not need it."}}
}

func marshal(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %v: %v", value, err)
	}
	return string(data)
}

func writeReceipt(t *testing.T, receipt Receipt) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "skill-install.json")
	writeFile(t, path, marshal(t, receipt))
	return path
}

func inspect(t *testing.T, receipt Receipt) Inspection {
	t.Helper()
	inspection, err := inspectReceipt(writeReceipt(t, receipt))
	if err != nil {
		t.Fatalf("inspectReceipt() error = %v", err)
	}
	return inspection
}

// newHome makes an empty directory the home directory and clears the variables
// that move the directory of an agent.
func newHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, agent := range slices.Concat(agents, formerAgents) {
		for _, variable := range []string{agent.suffix, agent.variable} {
			if variable != "" {
				t.Setenv(variable, "")
			}
		}
	}
	return home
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

// replaceWithLink puts a symbolic link to destination at path.
func replaceWithLink(t *testing.T, path, destination string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(destination, path); err != nil {
		t.Fatal(err)
	}
}

// moveAndLink moves path aside and leaves a link to it in its place.
func moveAndLink(t *testing.T, path string) {
	t.Helper()
	moved := path + "-moved"
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	replaceWithLink(t, path, moved)
}

func removeFile(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
}

func makeDir(t *testing.T, path string) {
	t.Helper()
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
}

func makePipe(t *testing.T, path string) {
	t.Helper()
	if _, err := exec.LookPath("mkfifo"); err != nil {
		t.Skip("mkfifo is unavailable")
	}
	if output, err := exec.Command("mkfifo", path).CombinedOutput(); err != nil {
		t.Fatalf("mkfifo: %v: %s", err, output)
	}
}

func withBuildVersion(t *testing.T, version string) {
	t.Helper()
	original := buildinfo.Version
	buildinfo.Version = version
	t.Cleanup(func() { buildinfo.Version = original })
}
