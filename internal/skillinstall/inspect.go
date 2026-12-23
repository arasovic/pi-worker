package skillinstall

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/arasovic/pi-worker/internal/buildinfo"
)

// InspectionStatus is the verdict of Inspect.
type InspectionStatus string

// The verdicts. A missing file wins over a changed one, and both win over the
// recorded outcome.
const (
	StatusVerified InspectionStatus = "verified"
	StatusMissing  InspectionStatus = "missing"
	StatusBlocked  InspectionStatus = "blocked"
	StatusDrifted  InspectionStatus = "drifted"
	StatusSkipped  InspectionStatus = "skipped"
	StatusFailed   InspectionStatus = "failed"
	// StatusStale is an intact install that another program version made.
	StatusStale InspectionStatus = "stale"
)

// ExternalInspectionState says whether installs that the receipt does not name
// were looked for.
type ExternalInspectionState string

// The external inspection states.
const (
	ExternalInspectionPerformed   ExternalInspectionState = "performed"
	ExternalInspectionUnavailable ExternalInspectionState = "unavailable"
)

// ExternalIdentity says whose skill an external target holds.
type ExternalIdentity string

// The external identities.
const (
	ExternalIdentityCurrent ExternalIdentity = "current"
	ExternalIdentityLegacy  ExternalIdentity = "legacy"
	ExternalIdentityUnknown ExternalIdentity = "unknown"
	ExternalIdentityNone    ExternalIdentity = "none"
)

// ExternalTarget is one install that the receipt does not name.
type ExternalTarget struct {
	Path     string           `json:"path"`
	Identity ExternalIdentity `json:"identity"`
}

// ExternalInspection is the result of looking for external targets. Inspect does
// not look, so it reports unavailable.
type ExternalInspection struct {
	State   ExternalInspectionState `json:"state"`
	Targets []ExternalTarget        `json:"targets"`
}

// Inspection is the status document of an install.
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

// Inspect compares the receipt at path with the files it names. A missing
// receipt is a status and not an error.
func Inspect(path string) (Inspection, error) {
	receipt, err := Load(path)
	if errors.Is(err, fs.ErrNotExist) {
		insp := newInspection(path, StatusMissing)
		insp.Recovery = []string{SafeRecoveryCommand}
		return insp, nil
	}
	if err != nil {
		return Inspection{}, err
	}

	found := inspectTargets(receipt.Targets)
	status := found.status(receipt.Outcome)
	if receipt.Outcome == OutcomeInstalled && !hasVerifiedReceiptEvidence(receipt) {
		found.verified = nil
		if status == StatusVerified {
			status = StatusFailed
		}
	}
	// A release binary names itself "v1.2.3" and the receipt records "1.2.3".
	// A source build is "dev", which cannot tell that an install is older.
	current := buildinfo.Current().Version
	installer := versionWithoutReleasePrefix(receipt.InstallerVersion)
	program := versionWithoutReleasePrefix(current)
	if status == StatusVerified && current != "dev" && installer != program {
		status = StatusStale
	}

	insp := newInspection(path, status)
	insp.InstallerVersion = installer
	insp.ProgramVersion = program
	insp.VerifiedTargets = append(insp.VerifiedTargets, found.verified...)
	insp.TrackedTargets = trackedTargetPaths(receipt.Targets)
	insp.AffectedTargets = sortedByPath(receipt.AffectedTargets)
	insp.Recovery = recoveryFor(receipt, status, found)
	return insp, nil
}

// newInspection returns a document with no targets. Its lists are empty and not
// nil, so they print as [].
func newInspection(path string, status InspectionStatus) Inspection {
	return Inspection{
		SchemaVersion:   SchemaVersion,
		ReceiptPath:     path,
		Status:          status,
		VerifiedTargets: []string{},
		TrackedTargets:  []string{},
		AffectedTargets: []AffectedTarget{},
		Recovery:        []string{},
		ExternalInspection: ExternalInspection{
			State:   ExternalInspectionUnavailable,
			Targets: []ExternalTarget{},
		},
	}
}

func versionWithoutReleasePrefix(version string) string {
	if len(version) > 1 {
		return strings.TrimPrefix(version, "v")
	}
	return version
}

// trackedTargetPaths lists what the receipt tracks, which is each directory and
// each link of a directory of links.
func trackedTargetPaths(targets []Target) []string {
	paths := []string{}
	for _, target := range targets {
		if target.Kind != targetKindSymlink {
			paths = append(paths, filepath.Clean(target.Path))
			continue
		}
		for _, file := range target.Files {
			paths = append(paths, joinReceiptPath(target.Path, file.Path))
		}
	}
	sort.Strings(paths)
	return slices.Compact(paths)
}

func sortedByPath(targets []AffectedTarget) []AffectedTarget {
	sorted := append([]AffectedTarget{}, targets...)
	sort.Slice(sorted, func(i, j int) bool {
		return filepath.Clean(sorted[i].Path) < filepath.Clean(sorted[j].Path)
	})
	return sorted
}

// recoveryFor returns the commands the document may tell the user to run. A
// command from the receipt is passed on only when it is one that is known.
func recoveryFor(r Receipt, status InspectionStatus, found targetReport) []string {
	failedOrSkipped := r.Outcome == OutcomeFailed || r.Outcome == OutcomeSkipped
	switch {
	case status == StatusStale,
		failedOrSkipped && slices.Equal(r.Recovery, []string{SafeRecoveryCommand}),
		!failedOrSkipped && len(found.missing) > 0:
		return []string{SafeRecoveryCommand}
	case mayRemoveGlobally(r, found):
		return append([]string{}, r.Recovery...)
	}
	return []string{}
}

// mayRemoveGlobally reports whether the global remove command of a blocked
// receipt is safe to show. That needs every affected path to be one the user was
// told to back up, and the changed targets to be exactly those the receipt calls
// drifted.
func mayRemoveGlobally(r Receipt, found targetReport) bool {
	globalRemove := []string{"npx --yes skills@" + PinnedSkillsVersion + " remove pi-worker -g -y", SafeRecoveryCommand}
	if r.Outcome != OutcomeBlocked || len(found.missing) > 0 || !slices.Equal(r.Recovery, globalRemove) {
		return false
	}
	targets := map[string]bool{}
	for _, target := range r.Targets {
		targets[filepath.Clean(target.Path)] = true
	}
	drifted := map[string]bool{}
	for _, affected := range r.AffectedTargets {
		clean := filepath.Clean(affected.Path)
		switch affected.State {
		case AffectedUnmanaged:
			if filepath.Base(clean) != "pi-worker" || !hasValidSkillIdentity(affected.Path) || !asksToBackUp(affected) {
				return false
			}
		case AffectedDrifted:
			if !targets[clean] || !asksToBackUp(affected) {
				return false
			}
			drifted[clean] = true
		default:
			return false
		}
	}
	if len(drifted) != len(found.drifted) {
		return false
	}
	return !slices.ContainsFunc(found.drifted, func(path string) bool { return !drifted[path] })
}

func asksToBackUp(affected AffectedTarget) bool {
	return len(affected.Recovery) > 0 && affected.Recovery[0] == "Inspect and back up "+affected.Path+" before retrying."
}
