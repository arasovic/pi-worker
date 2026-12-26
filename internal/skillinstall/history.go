package skillinstall

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/arasovic/pi-worker/internal/buildinfo"
	"github.com/arasovic/pi-worker/internal/durable"
)

// targetsByPlace has the targets of a receipt, each under the path at which an
// agent finds the skill. The target of a link names the directory around it.
type targetsByPlace map[string]Target

func byPlace(targets []Target) targetsByPlace {
	places := targetsByPlace{}
	for _, target := range targets {
		if target.Kind != targetKindSymlink {
			places[filepath.Clean(target.Path)] = target
			continue
		}
		for _, file := range target.Files {
			places[joinReceiptPath(target.Path, file.Path)] = Target{target.Path, target.Kind, []FileHash{file}}
		}
	}
	return places
}

// linkTarget records the link at place.
func linkTarget(place, destination string) Target {
	return Target{
		Path:  filepath.Dir(place),
		Kind:  targetKindSymlink,
		Files: []FileHash{{Path: filepath.Base(place), SHA256: hashOf([]byte(destination))}},
	}
}

// receipt returns the receipt of an install by this program that ends with
// these targets. Its recovery stays empty, because Inspect knows what to do.
func (t targetsByPlace) receipt(outcome Outcome) Receipt {
	receipt := Receipt{
		SchemaVersion:    SchemaVersion,
		InstallerVersion: versionWithoutReleasePrefix(buildinfo.Current().Version),
		SkillsVersion:    "none", // Versions up to 1.4.0 named their skills tool here, and they need a value.
		Outcome:          outcome,
		Targets:          slices.AppendSeq([]Target{}, maps.Values(t)),
		AffectedTargets:  []AffectedTarget{},
		Recovery:         []string{},
	}
	slices.SortFunc(receipt.Targets, func(a, b Target) int { return strings.Compare(a.Path, b.Path) })
	return receipt
}

func (r Receipt) write(path string) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return durable.ReplaceFile(path, append(data, '\n'))
}

// nextReceiptPath returns where the receipt of an install is until the install
// is done. It is there before the skill changes, so that after an interrupt
// both the old and the new skill are on record.
func nextReceiptPath(receiptPath string) string {
	return receiptPath + ".next"
}

// commit makes next the receipt. It writes nothing when that is so already.
func commit(receiptPath string, next Receipt) error {
	nextPath := nextReceiptPath(receiptPath)
	if current, err := Load(receiptPath); err == nil && reflect.DeepEqual(current, next) {
		if err := os.Remove(nextPath); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := next.write(nextPath); err != nil {
		return err
	}
	return os.Rename(nextPath, receiptPath)
}

// history is what earlier installs recorded.
type history struct {
	receipt Receipt // the last one, or the zero value
	targets targetsByPlace
}

// readHistory reads the receipt and what an interrupted install left beside it.
// Of two targets for one place it takes the one that is there. A receipt that
// cannot be read counts as none, so that an install can replace it.
func readHistory(receiptPath string) history {
	receipt, _ := Load(receiptPath)
	last := history{receipt, byPlace(receipt.Targets)}
	next, err := Load(nextReceiptPath(receiptPath))
	if err != nil {
		return last
	}
	for place, target := range byPlace(next.Targets) {
		if _, known := last.targets[place]; !known || inspectTarget(filepath.Clean(target.Path), target) == targetVerified {
			last.targets[place] = target
		}
	}
	return last
}
