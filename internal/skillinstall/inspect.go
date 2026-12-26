package skillinstall

import (
	"errors"
	"io/fs"
	"maps"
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

// Inspect compares the receipt at path with the files it names, and looks for
// installs that it does not name. A missing receipt is a status and not an error.
func Inspect(path string) (Inspection, error) {
	insp, err := inspectReceipt(path)
	if err != nil {
		return Inspection{}, err
	}
	insp.ExternalInspection = inspectExternal(insp.TrackedTargets)
	return insp, nil
}

func inspectReceipt(path string) (Inspection, error) {
	receipt, err := Load(path)
	next, nextErr := Load(nextReceiptPath(path))
	unfinished := nextErr == nil
	if unfinished {
		// An install is running or was interrupted. Another one completes it.
		receipt, err = next, nil
		receipt.Outcome = OutcomeFailed
	}
	if errors.Is(err, fs.ErrNotExist) {
		return newInspection(path, StatusMissing), nil
	}
	if err != nil {
		return Inspection{}, err
	}

	found := inspectTargets(receipt.Targets)
	status := found.status(receipt.Outcome)
	if unfinished {
		status = StatusFailed
	}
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
	insp.TrackedTargets = slices.AppendSeq(insp.TrackedTargets, maps.Keys(byPlace(receipt.Targets)))
	slices.Sort(insp.TrackedTargets)
	insp.AffectedTargets = sortedByPath(receipt.AffectedTargets)
	return insp, nil
}

// newInspection returns a document with no targets. Its lists are never nil, so
// that an empty one prints as [].
func newInspection(path string, status InspectionStatus) Inspection {
	recovery := []string{}
	if status != StatusVerified && status != StatusSkipped {
		recovery = append(recovery, SafeRecoveryCommand)
	}
	return Inspection{
		SchemaVersion:   SchemaVersion,
		ReceiptPath:     path,
		Status:          status,
		VerifiedTargets: []string{},
		TrackedTargets:  []string{},
		AffectedTargets: []AffectedTarget{},
		Recovery:        recovery,
	}
}

func versionWithoutReleasePrefix(version string) string {
	if len(version) > 1 {
		return strings.TrimPrefix(version, "v")
	}
	return version
}

func sortedByPath(targets []AffectedTarget) []AffectedTarget {
	sorted := append([]AffectedTarget{}, targets...)
	sort.Slice(sorted, func(i, j int) bool {
		return filepath.Clean(sorted[i].Path) < filepath.Clean(sorted[j].Path)
	})
	return sorted
}
