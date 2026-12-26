package skillinstall

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/arasovic/pi-worker/internal/durable"
)

const lockPollInterval = 20 * time.Millisecond

// Install puts the skill of this program where the coding agents on this machine
// look for it, and records the outcome in the receipt at receiptPath. The skill
// goes to ~/.agents/skills. An agent with a directory of its own gets a link.
//
// Install replaces only what earlier installs left and nobody changed. An agent
// with an own copy of the skill keeps it. Install changes nothing and returns
// OutcomeSkipped when the shared skill is such a copy, and OutcomeBlocked when a
// place holds something else. The error says why an install failed. It is the
// error of ctx when ctx ended before the first change.
//
// Root becomes the owner of the home directory first and stays that user.
func Install(ctx context.Context, receiptPath string) (Outcome, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return OutcomeFailed, err
	}
	if err := becomeOwnerOf(home); err != nil {
		return OutcomeFailed, err
	}
	if err := os.MkdirAll(filepath.Dir(receiptPath), 0o700); err != nil {
		return OutcomeFailed, err
	}
	unlock, err := waitForLock(ctx, receiptPath+".lock")
	if err != nil {
		return OutcomeFailed, err
	}
	defer unlock()

	places := skillPlaces(home)
	if exists(nextReceiptPath(receiptPath)) {
		// An install was interrupted. Only then is it ours what is beside a place.
		for place := range places {
			// When this fails and the place matters, put fails too and says why.
			_ = settle(place)
		}
	}
	canonical := canonicalPlace(home)
	found := readHistory(receiptPath).survey(places, canonical)
	if err := ctx.Err(); err != nil {
		return OutcomeFailed, err
	}

	if len(found.affected) > 0 {
		receipt := found.targets.receipt(OutcomeBlocked)
		receipt.AffectedTargets = found.affected
		return OutcomeBlocked, commit(receiptPath, receipt)
	}
	if slices.Contains(found.own, canonical) {
		return OutcomeSkipped, commit(receiptPath, found.targets.receipt(OutcomeSkipped))
	}
	for _, place := range found.own {
		delete(places, place)
	}
	return install(receiptPath, home, places, found.targets)
}

func waitForLock(ctx context.Context, path string) (func(), error) {
	for {
		unlock, err := durable.TryLock(path)
		if !errors.Is(err, durable.ErrLocked) {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(lockPollInterval):
		}
	}
}

// install changes what is not right yet. The targets are what earlier installs
// left.
func install(receiptPath, home string, places map[string]bool, targets targetsByPlace) (Outcome, error) {
	files, err := bundledFiles()
	if err != nil {
		return OutcomeFailed, err
	}
	canonical := canonicalPlace(home)
	outdated := inspectExactTree(canonical, files) != targetVerified
	unlinked := func(place string) bool {
		// A copy becomes a link even where no agent needs one, because it gets old.
		_, copied := targets[place]
		return place != canonical && (places[place] || copied) && !leadsTo(place, canonical)
	}
	inOrder := slices.Sorted(maps.Keys(places))
	if outdated || slices.ContainsFunc(inOrder, unlinked) {
		next := maps.Clone(targets)
		next[canonical] = Target{Path: canonical, Kind: targetKindCanonical, Files: files}
		if err := next.receipt(OutcomeInstalled).write(nextReceiptPath(receiptPath)); err != nil {
			return OutcomeFailed, err
		}
	}
	if outdated {
		if err := put(canonical, writeSkill); err != nil {
			return OutcomeFailed, errors.Join(err, commit(receiptPath, targets.receipt(OutcomeFailed)))
		}
	}
	targets[canonical] = Target{Path: canonical, Kind: targetKindCanonical, Files: files}

	outcome := OutcomeInstalled
	var failures []error
	for _, place := range inOrder {
		if unlinked(place) {
			if err := put(place, linkInto(home)); err != nil {
				// The other agents get their link all the same.
				outcome = OutcomeFailed
				failures = append(failures, err)
				continue
			}
			delete(targets, place)
		}
		if destination, err := os.Readlink(place); err == nil && places[place] {
			targets[place] = linkTarget(place, destination)
		}
	}
	return outcome, errors.Join(append(failures, commit(receiptPath, targets.receipt(outcome)))...)
}
