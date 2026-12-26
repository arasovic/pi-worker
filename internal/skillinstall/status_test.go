package skillinstall

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
)

func TestInspectStatus(t *testing.T) {
	// Most rows run a newer program than the install, so they also show that a
	// version difference does not replace another verdict.
	const older, newer = "0.5.0", "v0.6.0"
	for _, test := range []struct {
		name               string
		program, installer string
		receipt            func(t *testing.T, root string, skill Target) Receipt
		status             InspectionStatus
		verified           []string // names below root
		recovery           []string
	}{
		{
			name: "release tag prefix on the program", program: "v0.5.0", installer: older,
			status: StatusVerified, verified: []string{"pi-worker"},
		},
		{
			name: "release tag prefix on the receipt", program: older, installer: "v0.5.0",
			status: StatusVerified, verified: []string{"pi-worker"},
		},
		{
			name: "source build cannot call an install old", program: "dev", installer: older,
			status: StatusVerified, verified: []string{"pi-worker"},
		},
		{
			name: "skills tool version is not compared", program: older, installer: older,
			receipt: func(_ *testing.T, _ string, skill Target) Receipt {
				receipt := newReceipt(OutcomeInstalled, skill)
				receipt.SkillsVersion = "1.5.22"
				return receipt
			},
			status: StatusVerified, verified: []string{"pi-worker"},
		},
		{
			name: "copy beside the canonical target", program: older, installer: older,
			receipt: func(t *testing.T, root string, skill Target) Receipt {
				duplicate := installTarget(t, filepath.Join(root, "copy"), targetKindCopy, map[string]string{"copy.txt": "copy"})
				return newReceipt(OutcomeInstalled, skill, duplicate)
			},
			status: StatusVerified, verified: []string{"copy", "pi-worker"},
		},
		{
			name: "install made by another version", program: newer, installer: older,
			status: StatusStale, verified: []string{"pi-worker"}, recovery: []string{reinstall},
		},
		{
			name: "target is gone", program: newer, installer: older,
			receipt: func(_ *testing.T, root string, skill Target) Receipt {
				skill.Path = filepath.Join(root, "absent")
				return newReceipt(OutcomeInstalled, skill)
			},
			status: StatusMissing, recovery: []string{reinstall},
		},
		{
			name: "target was changed", program: newer, installer: older,
			receipt: func(t *testing.T, _ string, skill Target) Receipt {
				writeFile(t, filepath.Join(skill.Path, "tool.txt"), "changed")
				return newReceipt(OutcomeInstalled, skill)
			},
			status: StatusDrifted, recovery: []string{reinstall},
		},
		{
			name: "blocked", program: newer, installer: older,
			receipt: func(_ *testing.T, _ string, skill Target) Receipt {
				receipt := newReceipt(OutcomeBlocked, skill)
				receipt.AffectedTargets = []AffectedTarget{affectedAt(skill.Path, AffectedUnmanaged)}
				return receipt
			},
			status: StatusBlocked, verified: []string{"pi-worker"}, recovery: []string{reinstall},
		},
		{
			name: "skipped", program: newer, installer: older,
			receipt: func(*testing.T, string, Target) Receipt { return newReceipt(OutcomeSkipped) },
			status:  StatusSkipped,
		},
		{
			name: "failed", program: newer, installer: older,
			receipt: func(*testing.T, string, Target) Receipt { return newReceipt(OutcomeFailed) },
			status:  StatusFailed, recovery: []string{reinstall},
		},
		{
			name: "installed receipt for a foreign skill", program: newer, installer: older,
			receipt: func(t *testing.T, root string, _ Target) Receipt {
				foreign := installTarget(t, filepath.Join(root, "foreign"), targetKindCanonical, map[string]string{"foreign.txt": "foreign"})
				return newReceipt(OutcomeInstalled, foreign)
			},
			status: StatusFailed, recovery: []string{reinstall},
		},
		{
			name: "installed receipt with two canonical targets", program: newer, installer: older,
			receipt: func(t *testing.T, root string, skill Target) Receipt {
				return newReceipt(OutcomeInstalled, skill, installSkill(t, filepath.Join(root, "second")))
			},
			status: StatusFailed, recovery: []string{reinstall},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			withBuildVersion(t, test.program)
			root := t.TempDir()
			skill := installSkill(t, filepath.Join(root, "pi-worker"))
			receipt := newReceipt(OutcomeInstalled, skill)
			if test.receipt != nil {
				receipt = test.receipt(t, root, skill)
			}
			receipt.InstallerVersion = test.installer

			got := inspect(t, receipt)

			if got.Status != test.status {
				t.Errorf("status = %q, want %q", got.Status, test.status)
			}
			verified := []string{}
			for _, name := range test.verified {
				verified = append(verified, filepath.Join(root, name))
			}
			if !reflect.DeepEqual(got.VerifiedTargets, verified) {
				t.Errorf("verified targets = %#v, want %#v", got.VerifiedTargets, verified)
			}
			if !slices.Equal(got.Recovery, test.recovery) {
				t.Errorf("recovery = %q, want %q", got.Recovery, test.recovery)
			}
			installer, program := versionWithoutReleasePrefix(test.installer), versionWithoutReleasePrefix(test.program)
			if got.InstallerVersion != installer || got.ProgramVersion != program {
				t.Errorf("versions = %q and %q, want %q and %q", got.InstallerVersion, got.ProgramVersion, installer, program)
			}
		})
	}
}

// The lists are empty and not nil, so the CLI prints them as [].
func TestInspectMissingReceipt(t *testing.T) {
	newHome(t)
	path := filepath.Join(t.TempDir(), "skill-install.json")
	got, err := Inspect(path)
	want := Inspection{
		SchemaVersion: 1, ReceiptPath: path, Status: StatusMissing,
		VerifiedTargets: []string{}, TrackedTargets: []string{}, AffectedTargets: []AffectedTarget{},
		Recovery:           []string{reinstall},
		ExternalInspection: ExternalInspection{State: ExternalInspectionPerformed, Targets: []ExternalTarget{}},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Inspect() = %#v, %v, want %#v", got, err, want)
	}
}

func TestInspectDamagedReceiptIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skill-install.json")
	writeFile(t, path, "{")
	if got, err := Inspect(path); err == nil {
		t.Fatalf("Inspect() = %+v, want an error", got)
	}
}

// An interrupted install leaves the receipt that it did not get to use. The
// skill can still be the older one.
func TestInspectUnfinishedInstall(t *testing.T) {
	skill := installSkill(t, filepath.Join(t.TempDir(), "pi-worker"))
	path := writeReceipt(t, newReceipt(OutcomeInstalled, skill))
	writeFile(t, filepath.Join(skill.Path, "tool.txt"), "older")
	if err := os.Rename(path, nextReceiptPath(path)); err != nil {
		t.Fatal(err)
	}
	got, err := inspectReceipt(path)
	if err != nil || got.Status != StatusFailed || !slices.Equal(got.Recovery, []string{reinstall}) {
		t.Fatalf("inspectReceipt() = %+v, %v, want a failed install and its recovery", got, err)
	}
}

func TestInspectListsTrackedAndAffectedTargets(t *testing.T) {
	root := t.TempDir()
	skill := installSkill(t, filepath.Join(root, "pi-worker"))
	links := Target{Path: filepath.Join(root, "links"), Kind: targetKindSymlink, Files: []FileHash{{Path: "pi-worker", SHA256: hashOf([]byte(skill.Path))}}}
	receipt := newReceipt(OutcomeBlocked, skill, links)
	affected := []AffectedTarget{
		affectedAt(filepath.Join(root, "a"), AffectedDrifted),
		affectedAt(filepath.Join(root, "b"), AffectedConflicting),
		affectedAt(filepath.Join(root, "c"), AffectedUnmanaged),
	}
	receipt.AffectedTargets = []AffectedTarget{affected[2], affected[0], affected[1]}

	got := inspect(t, receipt)

	// A directory of links is tracked link by link.
	tracked := []string{filepath.Join(root, "links", "pi-worker"), skill.Path}
	if !slices.Equal(got.TrackedTargets, tracked) {
		t.Errorf("tracked targets = %q, want %q", got.TrackedTargets, tracked)
	}
	if !reflect.DeepEqual(got.AffectedTargets, affected) {
		t.Errorf("affected targets = %+v, want %+v", got.AffectedTargets, affected)
	}
}
