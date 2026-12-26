package skillinstall

import (
	"context"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// machine is a home directory with Claude Code on it, and the receipt of the
// installs into it.
type machine struct{ home, receipt string }

func newMachine(t *testing.T) machine {
	t.Helper()
	home := newHome(t)
	makeDir(t, filepath.Join(home, ".claude"))
	return machine{home, filepath.Join(t.TempDir(), "config", "skill-install.json")}
}

// at returns where the agent with this directory looks for the skill.
func (m machine) at(directory string) string {
	return filepath.Join(m.home, directory, "skills", skillName)
}

func (m machine) install(t *testing.T) Outcome {
	t.Helper()
	outcome, err := Install(context.Background(), m.receipt)
	if err != nil {
		t.Fatalf("Install() = %q, %v", outcome, err)
	}
	return outcome
}

func (m machine) inspect(t *testing.T) Inspection {
	t.Helper()
	inspection, err := Inspect(m.receipt)
	if err != nil {
		t.Fatal(err)
	}
	return inspection
}

func (m machine) load(t *testing.T) Receipt {
	t.Helper()
	receipt, err := Load(m.receipt)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

// record replaces the receipt.
func (m machine) record(t *testing.T, outcome Outcome, targets ...Target) {
	t.Helper()
	writeFile(t, m.receipt, marshal(t, newReceipt(outcome, targets...)))
}

// interrupt puts an install of the skill that is recorded now on record as not
// done, and older as what it replaces.
func (m machine) interrupt(t *testing.T, older Target) {
	t.Helper()
	if err := os.Rename(m.receipt, nextReceiptPath(m.receipt)); err != nil {
		t.Fatal(err)
	}
	older.Path = m.at(".agents")
	m.record(t, OutcomeInstalled, older)
}

// replaceWithSkill puts a skill of another version at place.
func replaceWithSkill(t *testing.T, place string) Target {
	t.Helper()
	if err := os.RemoveAll(place); err != nil {
		t.Fatal(err)
	}
	return installSkill(t, place)
}

// replaceWithReleasedSkill puts the skill of 0.1.0 at place, and more at the end
// of its text.
func replaceWithReleasedSkill(t *testing.T, place, more string) {
	t.Helper()
	released, err := os.ReadFile(filepath.Join("testdata", "SKILL-0.1.0.md"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(place); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(place, IdentityFile), IdentityContent)
	writeFile(t, filepath.Join(place, skillFile), string(released)+more)
}

// listing has the text of each file, the destination of each link and "" for
// each directory.
func listing(t *testing.T, tree fs.FS) map[string]string {
	t.Helper()
	found := map[string]string{}
	err := fs.WalkDir(tree, ".", func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir():
			found[path] = ""
		case entry.Type() == fs.ModeSymlink:
			found[path], err = fs.ReadLink(tree, path)
		default:
			var data []byte
			data, err = fs.ReadFile(tree, path)
			found[path] = string(data)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func requireListing(t *testing.T, tree fs.FS, want map[string]string) {
	t.Helper()
	got := listing(t, tree)
	for _, path := range slices.Sorted(maps.Keys(want)) {
		if text, found := got[path]; !found || text != want[path] {
			t.Errorf("%s = %.40q (found %v), want %.40q", path, text, found, want[path])
		}
		delete(got, path)
	}
	if len(got) > 0 {
		t.Errorf("unexpected %q", slices.Sorted(maps.Keys(got)))
	}
}
