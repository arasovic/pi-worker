package skillinstall

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/durable"
	"github.com/arasovic/pi-worker/skills"
)

func TestInstall(t *testing.T) {
	m := newMachine(t)
	if outcome := m.install(t); outcome != OutcomeInstalled {
		t.Fatalf("outcome = %q", outcome)
	}
	requireListing(t, os.DirFS(m.at(".agents")), listing(t, skills.PiWorker))
	const link = "../../.agents/skills/pi-worker"
	if got, err := os.Readlink(m.at(".claude")); got != link {
		t.Errorf("link = %q, %v, want %q", got, err, link)
	}
	if entries, err := os.ReadDir(m.home); err != nil || len(entries) != 2 {
		t.Errorf("home = %v, %v, want nothing for agents that are not there", entries, err)
	}

	times := func() map[string]time.Time {
		found := map[string]time.Time{}
		for _, path := range []string{m.receipt, filepath.Dir(m.receipt), filepath.Dir(m.at(".agents")), filepath.Dir(m.at(".claude"))} {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			found[path] = info.ModTime()
		}
		return found
	}
	before := times()
	m.install(t)
	if after := times(); !maps.Equal(before, after) {
		t.Errorf("a second install wrote something: %v, want %v", after, before)
	}
}

func TestInstallByWhatIsThere(t *testing.T) {
	const canonical, claude = ".agents", ".claude"
	released, err := os.ReadFile(filepath.Join("testdata", "SKILL-0.1.0.md"))
	if err != nil {
		t.Fatal(err)
	}
	writeReleased := func(t *testing.T, m machine, more string) {
		removeFile(t, m.at(claude))
		writeFile(t, filepath.Join(m.at(claude), IdentityFile), IdentityContent)
		writeFile(t, filepath.Join(m.at(claude), skillFile), string(released)+more)
	}
	for _, test := range []struct {
		name    string
		change  func(t *testing.T, m machine) // after a first install
		outcome Outcome
		status  InspectionStatus  // when it is not "verified"
		kept    bool              // the change stays, else the first install is back
		added   map[string]string // what the install adds to the change
		// What the report names when the install is blocked, by the directory of
		// the agent.
		affected map[string]AffectedState
	}{
		{name: "file is gone", change: func(t *testing.T, m machine) {
			removeFile(t, filepath.Join(m.at(canonical), skillFile))
		}, outcome: OutcomeInstalled},
		{name: "skill is gone", change: func(t *testing.T, m machine) {
			if err := os.RemoveAll(m.at(canonical)); err != nil {
				t.Fatal(err)
			}
		}, outcome: OutcomeInstalled},
		{name: "link is gone", change: func(t *testing.T, m machine) {
			removeFile(t, m.at(claude))
		}, outcome: OutcomeInstalled},

		{name: "older version", change: func(t *testing.T, m machine) {
			m.record(t, OutcomeInstalled, replaceWithSkill(t, m.at(canonical)))
		}, outcome: OutcomeInstalled},
		{name: "older version with a copy", change: func(t *testing.T, m machine) {
			copied := replaceWithSkill(t, m.at(claude))
			copied.Kind = targetKindCopy
			m.record(t, OutcomeInstalled, replaceWithSkill(t, m.at(canonical)), copied)
		}, outcome: OutcomeInstalled},
		{name: "interrupted before any change", change: func(t *testing.T, m machine) {
			receipt, err := os.ReadFile(m.receipt)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, nextReceiptPath(m.receipt), string(receipt))
		}, outcome: OutcomeInstalled},
		{name: "interrupted before the swap", change: func(t *testing.T, m machine) {
			m.interrupt(t, replaceWithSkill(t, m.at(canonical)))
			next, _ := beside(m.at(canonical))
			writeFile(t, filepath.Join(next, skillFile), "---\n")
		}, outcome: OutcomeInstalled},
		{name: "interrupted in the swap", change: func(t *testing.T, m machine) {
			if err := os.RemoveAll(m.at(canonical)); err != nil {
				t.Fatal(err)
			}
			_, previous := beside(m.at(canonical))
			m.interrupt(t, replaceWithSkill(t, previous))
		}, outcome: OutcomeInstalled},
		{name: "own file under a name of the installer", change: func(t *testing.T, m machine) {
			_, previous := beside(m.at(canonical))
			writeFile(t, previous, "mine")
		}, outcome: OutcomeInstalled, kept: true},
		{name: "interrupted after the swap", change: func(t *testing.T, m machine) {
			_, previous := beside(m.at(canonical))
			m.interrupt(t, replaceWithSkill(t, previous))
		}, outcome: OutcomeInstalled},

		{name: "changed file", change: func(t *testing.T, m machine) {
			writeFile(t, filepath.Join(m.at(canonical), skillFile), skillText)
		}, outcome: OutcomeBlocked, status: StatusDrifted, kept: true, affected: map[string]AffectedState{canonical: AffectedDrifted}},
		{name: "added file", change: func(t *testing.T, m machine) {
			writeFile(t, filepath.Join(m.at(canonical), "notes.md"), "mine")
		}, outcome: OutcomeBlocked, status: StatusDrifted, kept: true, affected: map[string]AffectedState{canonical: AffectedConflicting}},
		{name: "another skill of this name", change: func(t *testing.T, m machine) {
			removeFile(t, m.at(claude))
			writeFile(t, filepath.Join(m.at(claude), skillFile), skillText)
		}, outcome: OutcomeBlocked, status: StatusBlocked, kept: true, affected: map[string]AffectedState{claude: AffectedConflicting}},
		{name: "broken link", change: func(t *testing.T, m machine) {
			replaceWithLink(t, m.at(claude), "missing")
		}, outcome: OutcomeBlocked, status: StatusBlocked, kept: true, affected: map[string]AffectedState{claude: AffectedConflicting}},

		{name: "installed in another way for an agent", change: func(t *testing.T, m machine) {
			replaceWithSkill(t, m.at(claude))
		}, outcome: OutcomeSkipped, status: StatusSkipped, kept: true},
		{name: "installed in another way for a new agent", change: func(t *testing.T, m machine) {
			replaceWithSkill(t, m.at(".augment"))
		}, outcome: OutcomeSkipped, kept: true},
		{name: "installed in another way for all agents", change: func(t *testing.T, m machine) {
			moveAndLink(t, m.at(canonical))
		}, outcome: OutcomeSkipped, status: StatusSkipped, kept: true},
		{name: "unreadable receipt", change: func(t *testing.T, m machine) {
			writeFile(t, m.receipt, "{")
		}, outcome: OutcomeSkipped, status: StatusSkipped, kept: true},

		// Up to 1.4.0 a failed install could leave a skill that it did not record.
		{name: "released skill after a failed install", change: func(t *testing.T, m machine) {
			writeReleased(t, m, "")
			m.record(t, OutcomeFailed)
		}, outcome: OutcomeInstalled},
		{name: "released skill without a failed install", change: func(t *testing.T, m machine) {
			writeReleased(t, m, "")
		}, outcome: OutcomeSkipped, status: StatusSkipped, kept: true},
		{name: "changed skill after a failed install", change: func(t *testing.T, m machine) {
			writeReleased(t, m, "mine")
			m.record(t, OutcomeFailed)
		}, outcome: OutcomeSkipped, status: StatusSkipped, kept: true},

		{name: "own link to the skill", change: func(t *testing.T, m machine) {
			replaceWithLink(t, m.at(claude), m.at(canonical))
		}, outcome: OutcomeInstalled, kept: true},
		{name: "skill directory of the agent is a link to the shared one", change: func(t *testing.T, m machine) {
			replaceWithLink(t, filepath.Dir(m.at(claude)), filepath.Dir(m.at(canonical)))
		}, outcome: OutcomeInstalled, kept: true},
		{name: "skill directory of the agent is a link to another place", change: func(t *testing.T, m machine) {
			moved := filepath.Join(m.home, "dotfiles", "claude", "skills")
			if err := os.MkdirAll(moved, 0o700); err != nil {
				t.Fatal(err)
			}
			replaceWithLink(t, filepath.Dir(m.at(claude)), moved)
		}, outcome: OutcomeInstalled, kept: true, added: map[string]string{"dotfiles/claude/skills/pi-worker": "../../../.agents/skills/pi-worker"}},
		{name: "new agent", change: func(t *testing.T, m machine) {
			makeDir(t, filepath.Join(m.home, ".augment"))
		}, outcome: OutcomeInstalled, kept: true, added: map[string]string{".augment/skills": "", ".augment/skills/pi-worker": "../../.agents/skills/pi-worker"}},
		{name: "removed agent", change: func(t *testing.T, m machine) {
			if err := os.RemoveAll(filepath.Join(m.home, claude)); err != nil {
				t.Fatal(err)
			}
		}, outcome: OutcomeInstalled, kept: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			m := newMachine(t)
			m.install(t)
			home := os.DirFS(m.home)
			want := listing(t, home)
			test.change(t, m)
			if test.kept {
				want = listing(t, home)
				maps.Copy(want, test.added)
			}

			if outcome := m.install(t); outcome != test.outcome {
				t.Errorf("outcome = %q, want %q", outcome, test.outcome)
			}

			requireListing(t, home, want)
			got := m.inspect(t)
			if want := cmp.Or(test.status, StatusVerified); got.Status != want {
				t.Errorf("status = %q, want %q", got.Status, want)
			}
			if external := got.ExternalInspection.Targets; test.outcome == OutcomeInstalled && len(external) > 0 {
				t.Errorf("external = %v", external)
			}
			affected := map[string]AffectedState{}
			for _, target := range got.AffectedTargets {
				directory, err := filepath.Rel(m.home, target.Path)
				if err != nil {
					t.Fatal(err)
				}
				affected[filepath.Dir(filepath.Dir(directory))] = target.State
				if want := affectedAt(target.Path, target.State); !reflect.DeepEqual(target, want) {
					t.Errorf("affected = %+v, want %+v", target, want)
				}
			}
			if !maps.Equal(affected, test.affected) {
				t.Errorf("affected = %v, want %v", affected, test.affected)
			}
		})
	}
}

// An interrupted install is known by the receipt that it wrote first.
func TestInstallThatCannotRecordItselfChangesNothing(t *testing.T) {
	for _, missing := range []string{".agents", ".claude"} {
		m := newMachine(t)
		m.install(t)
		if err := os.RemoveAll(m.at(missing)); err != nil {
			t.Fatal(err)
		}
		makeDir(t, nextReceiptPath(m.receipt))
		before := listing(t, os.DirFS(m.home))
		if outcome, err := Install(context.Background(), m.receipt); outcome != OutcomeFailed || err == nil {
			t.Errorf("%s: Install() = %q, %v, want a failure", missing, outcome, err)
		}
		requireListing(t, os.DirFS(m.home), before)
	}
}

func TestPutLosesNothing(t *testing.T) {
	place := filepath.Join(t.TempDir(), skillName)
	writeFile(t, filepath.Join(place, skillFile), "older")
	parent := os.DirFS(filepath.Dir(place))
	before := listing(t, parent)

	full := errors.New("disk full")
	if err := put(place, func(path string) error {
		writeFile(t, filepath.Join(path, skillFile), "new")
		return full
	}); !errors.Is(err, full) {
		t.Errorf("put() = %v, want %v", err, full)
	}
	requireListing(t, parent, before)

	// An interrupt between the two renames leaves nothing at place.
	next, previous := beside(place)
	if err := os.Rename(place, previous); err != nil {
		t.Fatal(err)
	}
	if err := settle(place); err != nil {
		t.Error(err)
	}
	requireListing(t, parent, before)

	for _, own := range []string{next, previous} {
		writeFile(t, own, "mine")
		want := listing(t, parent)
		if err := put(place, writeSkill); !errors.Is(err, fs.ErrExist) {
			t.Errorf("put() with an own file at %s = %v", filepath.Base(own), err)
		}
		requireListing(t, parent, want)
		removeFile(t, own)
	}
}

// Another agent still gets its link when one directory cannot be written.
func TestInstallIntoReadOnlyDirectory(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes everywhere")
	}
	for _, directory := range []string{".agents", ".augment"} {
		m := newMachine(t)
		readOnly := filepath.Join(m.home, directory)
		makeDir(t, readOnly)
		if err := os.Chmod(readOnly, 0o500); err != nil {
			t.Fatal(err)
		}
		outcome, err := Install(context.Background(), m.receipt)
		if outcome != OutcomeFailed || !errors.Is(err, fs.ErrPermission) {
			t.Errorf("%s: Install() = %q, %v, want a permission error", directory, outcome, err)
		}
		if got := m.inspect(t); got.Status != StatusFailed || !slices.Equal(got.Recovery, []string{reinstall}) {
			t.Errorf("%s: status = %q, recovery = %q", directory, got.Status, got.Recovery)
		}
		if got := m.load(t).Outcome; got != OutcomeFailed {
			t.Errorf("%s: recorded outcome = %q", directory, got)
		}
		if linked := exists(m.at(".claude")); linked != (directory == ".augment") {
			t.Errorf("%s: the other agent has the skill = %v", directory, linked)
		}

		if err := os.Chmod(readOnly, 0o700); err != nil {
			t.Fatal(err)
		}
		if outcome := m.install(t); outcome != OutcomeInstalled || m.inspect(t).Status != StatusVerified {
			t.Errorf("%s: the next install = %q", directory, outcome)
		}
	}
}

func TestInstallWaitsForAnotherInstall(t *testing.T) {
	m := newMachine(t)
	makeDir(t, filepath.Dir(m.receipt))
	unlock, err := durable.Lock(m.receipt + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	before := listing(t, os.DirFS(m.home))
	ctx, cancel := context.WithTimeout(context.Background(), 3*lockPollInterval)
	defer cancel()
	if _, err := Install(ctx, m.receipt); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Install() while the lock is taken = %v, want it to wait", err)
	}
	unlock()
	if _, err := Install(ctx, m.receipt); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Install() after the end of its context = %v", err)
	}
	requireListing(t, os.DirFS(m.home), before)
	if outcome := m.install(t); outcome != OutcomeInstalled {
		t.Errorf("outcome = %q", outcome)
	}
}
