package skillinstall

import (
	"crypto/sha256"
	"encoding/hex"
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

// The expected commands are spelled out, because a user runs them as printed.
// Receipts written up to 1.4.0 name oldReinstall.
const (
	reinstall    = "pi-worker skill install"
	oldReinstall = "npm install -g --foreground-scripts pi-worker"
)

func globalRemove() []string {
	return []string{"npx --yes skills@" + PinnedSkillsVersion + " remove pi-worker -g -y", reinstall}
}

// installTarget writes files below dir and returns the target that records them.
func installTarget(t *testing.T, dir, kind string, files map[string]string) Target {
	t.Helper()
	target := Target{Path: dir, Kind: kind}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(name)), files[name])
		target.Files = append(target.Files, FileHash{Path: name, SHA256: hashString(files[name])})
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
		SkillsVersion:    PinnedSkillsVersion,
		Outcome:          outcome,
		Targets:          append([]Target{}, targets...),
		AffectedTargets:  []AffectedTarget{},
		Recovery:         []string{},
	}
}

// affectedAt is an entry that tells the user to back the path up.
func affectedAt(path string, state AffectedState) AffectedTarget {
	return AffectedTarget{Path: path, State: state, Recovery: []string{"Inspect and back up " + path + " before retrying."}}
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
	for _, name := range []string{"AUTOHAND_HOME", "CLAUDE_CONFIG_DIR", "GROK_HOME", "HERMES_HOME", "VIBE_HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, "")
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

func hashString(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func withBuildVersion(t *testing.T, version string) {
	t.Helper()
	original := buildinfo.Version
	buildinfo.Version = version
	t.Cleanup(func() { buildinfo.Version = original })
}
