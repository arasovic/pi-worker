package skillinstall

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/arasovic/pi-worker/internal/buildinfo"
)

type InspectionStatus string

const (
	StatusVerified InspectionStatus = "verified"
	StatusMissing  InspectionStatus = "missing"
	StatusBlocked  InspectionStatus = "blocked"
	StatusDrifted  InspectionStatus = "drifted"
	StatusSkipped  InspectionStatus = "skipped"
	StatusFailed   InspectionStatus = "failed"
	StatusStale    InspectionStatus = "stale"
)

type ExternalInspectionState string

const (
	ExternalInspectionPerformed   ExternalInspectionState = "performed"
	ExternalInspectionUnavailable ExternalInspectionState = "unavailable"
)

type ExternalIdentity string

const (
	ExternalIdentityCurrent ExternalIdentity = "current"
	ExternalIdentityLegacy  ExternalIdentity = "legacy"
	ExternalIdentityUnknown ExternalIdentity = "unknown"
	ExternalIdentityNone    ExternalIdentity = "none"
)

type ExternalTarget struct {
	Path     string           `json:"path"`
	Identity ExternalIdentity `json:"identity"`
}

type ExternalInspection struct {
	State   ExternalInspectionState `json:"state"`
	Targets []ExternalTarget        `json:"targets"`
}

type Inspection struct {
	SchemaVersion      int                `json:"schemaVersion"`
	ReceiptPath        string             `json:"receiptPath"`
	Status             InspectionStatus   `json:"status"`
	InstallerVersion   string             `json:"installerVersion,omitempty"`
	ProgramVersion     string             `json:"programVersion,omitempty"`
	VerifiedTargets    []string           `json:"verifiedTargets"`
	TrackedTargets     []string           `json:"trackedTargets"`
	AffectedTargets    []AffectedTarget   `json:"affectedTargets"`
	Recovery           []string           `json:"recovery"`
	ExternalInspection ExternalInspection `json:"externalInspection"`
}

func Inspect(path string) (Inspection, error) {
	receipt, err := Load(path)
	if err != nil {
		return Inspection{}, err
	}

	verifiedTargets, missingTargets, driftedTargets, err := inspectTargets(receipt.Targets)
	if err != nil {
		return Inspection{}, err
	}

	status := statusFromReceiptOutcomeAndTargets(receipt.Outcome, missingTargets, driftedTargets)
	if receipt.Outcome == OutcomeInstalled && !hasVerifiedReceiptEvidence(receipt) {
		verifiedTargets = []string{}
		if status == StatusVerified {
			status = StatusFailed
		}
	}
	current := buildinfo.Current()
	installerVersion := versionWithoutReleasePrefix(receipt.InstallerVersion)
	programVersion := versionWithoutReleasePrefix(current.Version)
	// An intact tree is stale when the receipt names an installer version
	// different from the running program's: the files match the older
	// receipt, not necessarily the skill this program ships. A released
	// binary carries its version as a tag with a leading "v", while the
	// receipt records the bare version, so the comparison drops one leading
	// "v" from either side and the document reports both fields in that same
	// form. A source build names itself "dev", which is not a release
	// identity, so it cannot claim the skill is older than the program and
	// the check does not run.
	if status == StatusVerified && current.Version != "dev" && installerVersion != programVersion {
		status = StatusStale
	}

	insp := Inspection{
		SchemaVersion:    SchemaVersion,
		ReceiptPath:      path,
		Status:           status,
		InstallerVersion: installerVersion,
		ProgramVersion:   programVersion,
		VerifiedTargets:  append([]string{}, verifiedTargets...),
		TrackedTargets:   trackedTargetPaths(receipt.Targets),
		AffectedTargets:  cloneAffectedTargets(receipt.AffectedTargets),
		Recovery:         []string{},
		ExternalInspection: ExternalInspection{
			State:   ExternalInspectionUnavailable,
			Targets: []ExternalTarget{},
		},
	}
	sort.Strings(insp.VerifiedTargets)

	switch {
	case status == StatusStale:
		insp.Recovery = []string{SafeRecoveryCommand}
	case (receipt.Outcome == OutcomeFailed || receipt.Outcome == OutcomeSkipped) && isExactSafeRecovery(receipt.Recovery):
		insp.Recovery = []string{SafeRecoveryCommand}
	case receipt.Outcome != OutcomeFailed && receipt.Outcome != OutcomeSkipped && len(missingTargets) > 0:
		insp.Recovery = []string{SafeRecoveryCommand}
	case shouldExposeGlobalRemove(receipt, missingTargets, driftedTargets):
		insp.Recovery = append([]string{}, receipt.Recovery...)
	}
	return insp, nil
}

// versionWithoutReleasePrefix drops a single leading "v" so a release tag
// ("v0.7.0") and the bare version a receipt records ("0.7.0") are the same
// string.
func versionWithoutReleasePrefix(version string) string {
	if strings.HasPrefix(version, "v") && len(version) > 1 {
		return version[1:]
	}
	return version
}

func trackedTargetPaths(targets []Target) []string {
	seen := map[string]struct{}{}
	paths := []string{}
	for _, target := range targets {
		if target.Kind == targetKindSymlink {
			for _, file := range target.Files {
				candidate := filepath.Clean(filepath.Join(target.Path, filepath.FromSlash(file.Path)))
				if _, ok := seen[candidate]; !ok {
					seen[candidate] = struct{}{}
					paths = append(paths, candidate)
				}
			}
			continue
		}
		candidate := filepath.Clean(target.Path)
		if _, ok := seen[candidate]; !ok {
			seen[candidate] = struct{}{}
			paths = append(paths, candidate)
		}
	}
	sort.Strings(paths)
	return paths
}

func statusFromReceiptOutcomeAndTargets(outcome Outcome, missingTargets, driftedTargets []string) InspectionStatus {
	if len(missingTargets) > 0 {
		return StatusMissing
	}
	if len(driftedTargets) > 0 {
		return StatusDrifted
	}
	switch outcome {
	case OutcomeInstalled:
		return StatusVerified
	case OutcomeBlocked:
		return StatusBlocked
	case OutcomeSkipped:
		return StatusSkipped
	case OutcomeFailed:
		return StatusFailed
	default:
		return StatusFailed
	}
}

func cloneAffectedTargets(targets []AffectedTarget) []AffectedTarget {
	cloned := make([]AffectedTarget, len(targets))
	copy(cloned, targets)
	sort.Slice(cloned, func(i, j int) bool {
		return filepath.Clean(cloned[i].Path) < filepath.Clean(cloned[j].Path)
	})
	return cloned
}

func shouldExposeGlobalRemove(r Receipt, missingTargets, driftedTargets []string) bool {
	if r.Outcome != OutcomeBlocked || len(missingTargets) > 0 || !isExactGlobalRecovery(r.Recovery) {
		return false
	}

	targetPaths := map[string]struct{}{}
	for _, target := range r.Targets {
		targetPaths[filepath.Clean(target.Path)] = struct{}{}
	}

	affectedDrifted := map[string]struct{}{}
	for _, affected := range r.AffectedTargets {
		switch affected.State {
		case AffectedUnmanaged:
			if filepath.Base(filepath.Clean(affected.Path)) != "pi-worker" || !hasValidSkillIdentity(affected.Path) || !hasExactPathRecovery(affected) {
				return false
			}
		case AffectedDrifted:
			cleanPath := filepath.Clean(affected.Path)
			if _, ok := targetPaths[cleanPath]; !ok {
				return false
			}
			if !hasExactPathRecovery(affected) {
				return false
			}
			affectedDrifted[cleanPath] = struct{}{}
		default:
			return false
		}
	}
	if len(affectedDrifted) != len(driftedTargets) {
		return false
	}
	for _, drifted := range driftedTargets {
		if _, ok := affectedDrifted[filepath.Clean(drifted)]; !ok {
			return false
		}
	}
	return true
}

func isExactGlobalRecovery(commands []string) bool {
	return len(commands) == 2 &&
		commands[0] == "npx --yes skills@"+PinnedSkillsVersion+" remove pi-worker -g -y" &&
		commands[1] == SafeRecoveryCommand
}

func isExactSafeRecovery(commands []string) bool {
	return len(commands) == 1 && commands[0] == SafeRecoveryCommand
}

func hasExactPathRecovery(affected AffectedTarget) bool {
	return len(affected.Recovery) > 0 && affected.Recovery[0] == "Inspect and back up "+affected.Path+" before retrying."
}
