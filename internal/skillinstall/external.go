package skillinstall

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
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
	ExternalIdentityUnknown ExternalIdentity = "unknown"
	ExternalIdentityNone    ExternalIdentity = "none"
)

// ExternalTarget is one install that the receipt does not name.
type ExternalTarget struct {
	Path     string           `json:"path"`
	Identity ExternalIdentity `json:"identity"`
}

// ExternalInspection is the result of looking for external targets. It is
// unavailable, and says why, unless every place could be read.
type ExternalInspection struct {
	State   ExternalInspectionState `json:"state"`
	Targets []ExternalTarget        `json:"targets"`
	Err     error                   `json:"-"`
}

// inspectExternal looks for a skill at every place that is not in tracked.
func inspectExternal(tracked []string) ExternalInspection {
	targets, err := externalTargets(tracked)
	if err != nil {
		return ExternalInspection{State: ExternalInspectionUnavailable, Targets: []ExternalTarget{}, Err: err}
	}
	return ExternalInspection{State: ExternalInspectionPerformed, Targets: targets}
}

func externalTargets(tracked []string) ([]ExternalTarget, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	places, err := skillPlaces(home)
	if err != nil {
		return nil, err
	}
	canonical := canonicalPlace(home)
	known := slices.Contains(tracked, canonical)
	targets := []ExternalTarget{}
	for _, path := range slices.Sorted(maps.Keys(places)) {
		if slices.Contains(tracked, path) || known && leadsTo(path, canonical) {
			continue
		}
		if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		identity, err := identityOf(path)
		if err != nil {
			return nil, err
		}
		targets = append(targets, ExternalTarget{path, identity})
	}
	return targets, nil
}
