package skillinstall

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// The installer writes this document, so its keys are spelled out here.
func TestLoadReadsTheInstallerDocument(t *testing.T) {
	root := t.TempDir()
	target, other := filepath.Join(root, "pi-worker"), filepath.Join(root, "other")
	sum := strings.Repeat("A1", 32)
	path := filepath.Join(root, "skill-install.json")
	writeFile(t, path, fmt.Sprintf(`{
		"schemaVersion": 1,
		"installerVersion": "1.2.3",
		"skillsVersion": "1.5.22",
		"outcome": "blocked",
		"targets": [{"path": %s, "kind": "canonical", "files": [{"path": "SKILL.md", "sha256": "%s"}]}],
		"affectedTargets": [{"path": %s, "state": "conflicting", "recovery": ["back it up"]}],
		"recovery": ["remove it"]
	}`, marshal(t, target), sum, marshal(t, other)))

	got, err := Load(path)
	want := Receipt{
		SchemaVersion: 1, InstallerVersion: "1.2.3", SkillsVersion: "1.5.22", Outcome: OutcomeBlocked,
		Targets:         []Target{{Path: target, Kind: "canonical", Files: []FileHash{{Path: "SKILL.md", SHA256: sum}}}},
		AffectedTargets: []AffectedTarget{{Path: other, State: AffectedConflicting, Recovery: []string{"back it up"}}},
		Recovery:        []string{"remove it"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load() = %+v, %v, want %+v", got, err, want)
	}
}

// blockedReceipt has an entry at every level of the document.
func blockedReceipt(root string) Receipt {
	receipt := newReceipt(OutcomeBlocked, Target{
		Path:  filepath.Join(root, "target"),
		Kind:  targetKindCanonical,
		Files: []FileHash{{Path: "one.txt", SHA256: hashString("one")}},
	})
	receipt.AffectedTargets = []AffectedTarget{affectedAt(filepath.Join(root, "pi-worker"), AffectedDrifted)}
	receipt.Recovery = []string{"recover"}
	return receipt
}

func requireLoadError(t *testing.T, path, want string) {
	t.Helper()
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Load() error = %v, want one containing %q", err, want)
	}
}

// encoding/json matches keys without regard to case, so the spelling rows would
// decode without the separate key check.
func TestLoadRefusesDamagedDocument(t *testing.T) {
	valid := marshal(t, blockedReceipt(t.TempDir()))
	replace := func(old, new string) string {
		if !strings.Contains(valid, old) {
			t.Fatalf("document %s has no %q", valid, old)
		}
		return strings.Replace(valid, old, new, 1)
	}
	for _, test := range []struct{ name, document, want string }{
		{"root key case", replace(`"schemaVersion"`, `"SchemaVersion"`), `unknown field "SchemaVersion"`},
		{"target key case", replace(`"kind"`, `"Kind"`), `unknown field "Kind"`},
		{"file key case", replace(`"sha256"`, `"SHA256"`), `unknown field "SHA256"`},
		{"affected key case", replace(`"state"`, `"State"`), `unknown field "State"`},
		{"unknown field", replace("{", `{"unexpected":true,`), `unknown field "unexpected"`},
		{"schema of the wrong type", replace(`"schemaVersion":1`, `"schemaVersion":"1"`), "cannot unmarshal string"},
		{"no schema version", replace(`"schemaVersion":1,`, ""), "unsupported schemaVersion 0"},
		{"trailing bytes", valid + "abc", "invalid character"},
		{"second document", valid + valid, "trailing data after document"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "skill-install.json")
			writeFile(t, path, test.document)
			requireLoadError(t, path, test.want)
		})
	}
}

func TestLoadRefusesInvalidContent(t *testing.T) {
	root := t.TempDir()
	if _, err := Load(writeReceipt(t, blockedReceipt(root))); err != nil {
		t.Fatalf("Load(unchanged receipt) error = %v", err)
	}
	const unclean = "is not a normalized POSIX relative path"
	for _, test := range []struct {
		name string
		edit func(*Receipt)
		want string
	}{
		{"unsupported schema version", func(r *Receipt) { r.SchemaVersion = 2 }, "unsupported schemaVersion 2"},
		{"blank installerVersion", func(r *Receipt) { r.InstallerVersion = " " }, "installerVersion must not be empty"},
		{"empty skillsVersion", func(r *Receipt) { r.SkillsVersion = "" }, "skillsVersion must not be empty"},
		{"null targets", func(r *Receipt) { r.Targets = nil }, "targets must not be null"},
		{"null affectedTargets", func(r *Receipt) { r.AffectedTargets = nil }, "affectedTargets must not be null"},
		{"null recovery", func(r *Receipt) { r.Recovery = nil }, "recovery must not be null"},
		{"blank recovery command", func(r *Receipt) { r.Recovery = []string{" "} }, "recovery[0] must not be empty"},
		{"unknown outcome", func(r *Receipt) { r.Outcome = "bad" }, `invalid outcome "bad"`},
		{"installed without targets", func(r *Receipt) {
			r.Outcome, r.Targets, r.AffectedTargets = OutcomeInstalled, []Target{}, []AffectedTarget{}
		}, "requires at least one target"},
		{"installed with affected targets", func(r *Receipt) { r.Outcome = OutcomeInstalled }, "must not include affectedTargets"},
		{"blocked without affected targets", func(r *Receipt) { r.AffectedTargets = []AffectedTarget{} }, "requires at least one affectedTarget"},

		{"relative target path", func(r *Receipt) { r.Targets[0].Path = "relative" }, `"relative" is not absolute`},
		{"two targets at one path", func(r *Receipt) {
			again := r.Targets[0]
			again.Path += "/"
			r.Targets = append(r.Targets, again)
		}, "duplicate target path"},
		{"unknown target kind", func(r *Receipt) { r.Targets[0].Kind = "bad" }, `invalid target kind "bad"`},
		{"null files", func(r *Receipt) { r.Targets[0].Files = nil }, "files must not be empty"},
		{"absolute file path", func(r *Receipt) { r.Targets[0].Files[0].Path = "/abs.txt" }, unclean},
		{"file path above the target", func(r *Receipt) { r.Targets[0].Files[0].Path = "../one.txt" }, unclean},
		{"unclean file path", func(r *Receipt) { r.Targets[0].Files[0].Path = "./one.txt" }, unclean},
		{"file path of the target itself", func(r *Receipt) { r.Targets[0].Files[0].Path = "." }, unclean},
		{"file path with backslash", func(r *Receipt) { r.Targets[0].Files[0].Path = `dir\file.txt` }, unclean},
		{"same file twice", func(r *Receipt) {
			r.Targets[0].Files = append(r.Targets[0].Files, r.Targets[0].Files[0])
		}, "duplicate file path"},
		{"short sha256", func(r *Receipt) { r.Targets[0].Files[0].SHA256 = "abcd" }, "invalid sha256"},
		{"sha256 that is not hex", func(r *Receipt) { r.Targets[0].Files[0].SHA256 = strings.Repeat("z", 64) }, "invalid sha256"},

		{"relative affected path", func(r *Receipt) { r.AffectedTargets[0].Path = "relative" }, `"relative" is not absolute`},
		{"two affected entries at one path", func(r *Receipt) {
			again := r.AffectedTargets[0]
			again.Path += "/"
			r.AffectedTargets = append(r.AffectedTargets, again)
		}, "duplicate affected target path"},
		{"unknown affected state", func(r *Receipt) { r.AffectedTargets[0].State = "bad" }, `invalid affected state "bad"`},
		{"null affected recovery", func(r *Receipt) { r.AffectedTargets[0].Recovery = nil }, "affected recovery must not be null"},
		{"blank affected recovery", func(r *Receipt) { r.AffectedTargets[0].Recovery = []string{""} }, "affected recovery[0] must not be empty"},

		{"NUL in installerVersion", func(r *Receipt) { r.InstallerVersion += "\x00" }, "installerVersion must not contain NUL"},
		{"NUL in skillsVersion", func(r *Receipt) { r.SkillsVersion += "\x00" }, "skillsVersion must not contain NUL"},
		{"NUL in outcome", func(r *Receipt) { r.Outcome += "\x00" }, "outcome must not contain NUL"},
		{"NUL in recovery", func(r *Receipt) { r.Recovery[0] += "\x00" }, "recovery[0] must not contain NUL"},
		{"NUL in target path", func(r *Receipt) { r.Targets[0].Path += "\x00" }, `\x00" must not contain NUL`},
		{"NUL in target kind", func(r *Receipt) { r.Targets[0].Kind += "\x00" }, `target" must not contain NUL`},
		{"NUL in file path", func(r *Receipt) { r.Targets[0].Files[0].Path += "\x00" }, "file must not contain NUL"},
		{"NUL in file sha256", func(r *Receipt) { r.Targets[0].Files[0].SHA256 += "\x00" }, "file must not contain NUL"},
		{"NUL in affected path", func(r *Receipt) { r.AffectedTargets[0].Path += "\x00" }, "affected target must not contain NUL"},
		{"NUL in affected state", func(r *Receipt) { r.AffectedTargets[0].State += "\x00" }, "affected target must not contain NUL"},
		{"NUL in affected recovery", func(r *Receipt) { r.AffectedTargets[0].Recovery[0] += "\x00" }, "affected recovery must not contain NUL"},
	} {
		t.Run(test.name, func(t *testing.T) {
			receipt := blockedReceipt(root)
			test.edit(&receipt)
			requireLoadError(t, writeReceipt(t, receipt), test.want)
		})
	}
}

func TestLoadRefusesUnsafeFiles(t *testing.T) {
	// Each file would load if the check under test let it through.
	valid := marshal(t, blockedReceipt(t.TempDir()))
	const irregular = "path is not a regular file"
	for _, test := range []struct {
		name string
		make func(t *testing.T, path string)
		want string
	}{
		{"symlink", func(t *testing.T, path string) {
			writeFile(t, path, valid)
			moveAndLink(t, path)
		}, irregular},
		{"directory", makeDir, irregular},
		{"named pipe", makePipe, irregular},
		{"oversized", func(t *testing.T, path string) {
			writeFile(t, path, valid+strings.Repeat(" ", int(maxReceiptBytes)))
		}, "file is too large"},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "skill-install.json")
			test.make(t, path)
			done := make(chan error, 1)
			go func() {
				_, err := Load(path)
				done <- err
			}()
			select {
			case err := <-done:
				if err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("Load() error = %v, want one containing %q", err, test.want)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("Load() blocked, want an error")
			}
		})
	}
}
