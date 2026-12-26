package skillinstall

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The remove command deletes every global install, so it is shown only when each
// affected path is one the user was told to back up.
func TestInspectBlockedRecovery(t *testing.T) {
	type fixture struct {
		root           string
		skill, project Target // both intact, and only skill is a pi-worker skill
		receipt        Receipt
	}
	change := func(t *testing.T, target Target) {
		writeFile(t, filepath.Join(target.Path, "tool.txt"), "changed")
	}
	for _, test := range []struct {
		name string
		edit func(t *testing.T, f *fixture)
		want []string
	}{
		{name: "unmanaged skill", edit: func(*testing.T, *fixture) {}, want: globalRemove()},
		{name: "changed skill and a link of an agent to it", edit: func(t *testing.T, f *fixture) {
			change(t, f.skill)
			link := filepath.Join(f.root, "links", "pi-worker")
			makeDir(t, filepath.Dir(link))
			replaceWithLink(t, link, f.skill.Path)
			f.receipt.AffectedTargets = []AffectedTarget{affectedAt(f.skill.Path, AffectedDrifted), affectedAt(link, AffectedUnmanaged)}
		}, want: globalRemove()},
		{name: "drifted target", edit: func(t *testing.T, f *fixture) {
			change(t, f.project)
			f.receipt.AffectedTargets = []AffectedTarget{affectedAt(f.project.Path, AffectedDrifted)}
		}, want: globalRemove()},
		{name: "commands of an older installer", edit: func(_ *testing.T, f *fixture) {
			f.receipt.Recovery[1] = oldReinstall
		}, want: globalRemove()},

		{name: "unmanaged path without a back-up step", edit: func(_ *testing.T, f *fixture) {
			f.receipt.AffectedTargets[0].Recovery = []string{}
		}},
		{name: "drifted path without a back-up step", edit: func(t *testing.T, f *fixture) {
			change(t, f.project)
			f.receipt.AffectedTargets = []AffectedTarget{{Path: f.project.Path, State: AffectedDrifted, Recovery: []string{}}}
		}},
		{name: "unmanaged path that is not the skill", edit: func(t *testing.T, f *fixture) {
			other := filepath.Join(f.root, "other", "pi-worker")
			writeFile(t, filepath.Join(other, skillFile), skillText)
			f.receipt.AffectedTargets = []AffectedTarget{affectedAt(other, AffectedUnmanaged)}
		}},
		{name: "unmanaged skill under another name", edit: func(t *testing.T, f *fixture) {
			other := installSkill(t, filepath.Join(f.root, "renamed"))
			f.receipt.AffectedTargets = []AffectedTarget{affectedAt(other.Path, AffectedUnmanaged)}
		}},
		{name: "conflicting path", edit: func(_ *testing.T, f *fixture) {
			f.receipt.AffectedTargets = append(f.receipt.AffectedTargets, affectedAt(filepath.Join(f.root, "other"), AffectedConflicting))
		}},
		{name: "drifted path that is no target", edit: func(_ *testing.T, f *fixture) {
			f.receipt.AffectedTargets = []AffectedTarget{affectedAt(filepath.Join(f.root, "other"), AffectedDrifted)}
		}},
		{name: "drift the disk does not show", edit: func(_ *testing.T, f *fixture) {
			f.receipt.AffectedTargets = append(f.receipt.AffectedTargets, affectedAt(f.project.Path, AffectedDrifted))
		}},
		{name: "drift the receipt does not list", edit: func(t *testing.T, f *fixture) {
			change(t, f.project)
		}},
		{name: "drift at another target than listed", edit: func(t *testing.T, f *fixture) {
			change(t, f.project)
			f.receipt.AffectedTargets = []AffectedTarget{affectedAt(f.skill.Path, AffectedDrifted)}
		}},
		{name: "other commands in the receipt", edit: func(_ *testing.T, f *fixture) {
			f.receipt.Recovery = append(f.receipt.Recovery, "arbitrary")
		}},
		{name: "intact install", edit: func(_ *testing.T, f *fixture) {
			f.receipt.Outcome, f.receipt.AffectedTargets = OutcomeInstalled, []AffectedTarget{}
		}},

		// A missing file needs a reinstall, whatever the receipt says.
		{name: "missing file", edit: func(t *testing.T, f *fixture) {
			removeFile(t, filepath.Join(f.project.Path, "tool.txt"))
			f.receipt.Recovery = []string{"arbitrary"}
		}, want: []string{reinstall}},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			f := fixture{
				root:    root,
				skill:   installSkill(t, filepath.Join(root, "pi-worker")),
				project: installTarget(t, filepath.Join(root, "project"), targetKindCanonical, map[string]string{"tool.txt": "tool"}),
			}
			f.receipt = newReceipt(OutcomeBlocked, f.skill, f.project)
			f.receipt.AffectedTargets = []AffectedTarget{affectedAt(f.skill.Path, AffectedUnmanaged)}
			f.receipt.Recovery = globalRemove()
			test.edit(t, &f)

			if got := inspect(t, f.receipt).Recovery; !slices.Equal(got, test.want) {
				t.Fatalf("recovery = %q, want %q", got, test.want)
			}
		})
	}
}

func TestInspectFailedAndSkippedPassOnOnlyTheReinstall(t *testing.T) {
	for _, outcome := range []Outcome{OutcomeFailed, OutcomeSkipped} {
		for _, commands := range [][]string{{reinstall}, {oldReinstall}, {"arbitrary"}, {reinstall, "arbitrary"}} {
			t.Run(string(outcome)+"/"+strings.Join(commands, "+"), func(t *testing.T) {
				receipt := newReceipt(outcome)
				receipt.Recovery = commands
				want := []string{}
				if len(commands) == 1 && commands[0] != "arbitrary" {
					want = []string{reinstall}
				}
				if got := inspect(t, receipt).Recovery; !slices.Equal(got, want) {
					t.Fatalf("recovery = %q, want %q", got, want)
				}
			})
		}
	}
}
