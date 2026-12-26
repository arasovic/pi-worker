package skillinstall

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/arasovic/pi-worker/internal/durable"
)

// SchemaVersion is the version of the receipt and of the documents about it.
const SchemaVersion = 1

// PinnedSkillsVersion is the version of the skills tool that the installer
// runs. It must equal dependencies.skills in package.json.
const PinnedSkillsVersion = "1.7.0"

// SafeRecoveryCommand is the command that installs the skill again.
const SafeRecoveryCommand = "pi-worker skill install"

// npmRecoveryCommand is what receipts named up to 1.4.0. It needs the install
// script of the package, which npm 12 does not run.
const npmRecoveryCommand = "npm install -g --foreground-scripts pi-worker"

// maxReceiptBytes bounds the receipt and the skill file.
const maxReceiptBytes int64 = 1 << 20

// The values of Target.Kind.
const (
	targetKindCanonical = "canonical" // a directory that holds the skill
	targetKindSymlink   = "symlink"   // a directory of links to it
	targetKindCopy      = "copy"      // a directory that holds a copy
)

// Outcome is how the install ended.
type Outcome string

// The outcomes the installer records.
const (
	OutcomeInstalled Outcome = "installed"
	OutcomeBlocked   Outcome = "blocked"
	OutcomeSkipped   Outcome = "skipped"
	OutcomeFailed    Outcome = "failed"
)

// AffectedState is why the installer left a path alone.
type AffectedState string

// The affected states the installer records.
const (
	AffectedUnmanaged   AffectedState = "unmanaged"
	AffectedDrifted     AffectedState = "drifted"
	AffectedConflicting AffectedState = "conflicting"
)

// Receipt is the document the installer writes.
type Receipt struct {
	SchemaVersion    int              `json:"schemaVersion"`
	InstallerVersion string           `json:"installerVersion"`
	SkillsVersion    string           `json:"skillsVersion"`
	Outcome          Outcome          `json:"outcome"`
	Targets          []Target         `json:"targets"`
	AffectedTargets  []AffectedTarget `json:"affectedTargets"`
	Recovery         []string         `json:"recovery"`
}

// Target is one directory the installer wrote.
type Target struct {
	Path  string     `json:"path"`
	Kind  string     `json:"kind"`
	Files []FileHash `json:"files"`
}

// FileHash is one installed file. Path is slash-separated and relative to the
// target. SHA256 covers the content of a file and the destination of a symlink.
type FileHash struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// AffectedTarget is one path the installer did not write, with the steps that
// clear it.
type AffectedTarget struct {
	Path     string        `json:"path"`
	State    AffectedState `json:"state"`
	Recovery []string      `json:"recovery"`
}

// Load reads and validates the receipt at path. It replaces the recovery command
// of an older installer with SafeRecoveryCommand.
func Load(path string) (Receipt, error) {
	data, err := readStableRegularFile(path, maxReceiptBytes)
	if err != nil {
		return Receipt{}, fmt.Errorf("load receipt %s: %w", path, err)
	}
	if err := receiptKeys.check(data); err != nil {
		return Receipt{}, fmt.Errorf("load receipt %s: %w", path, err)
	}
	var receipt Receipt
	if err := durable.DecodeStrict(bytes.NewReader(data), &receipt); err != nil {
		return Receipt{}, fmt.Errorf("load receipt %s: %w", path, err)
	}
	if err := validateReceipt(receipt); err != nil {
		return Receipt{}, fmt.Errorf("validate receipt %s: %w", path, err)
	}
	for i, command := range receipt.Recovery {
		if command == npmRecoveryCommand {
			receipt.Recovery[i] = SafeRecoveryCommand
		}
	}
	return receipt, nil
}

// objectKeys lists the keys an object of the receipt may have, and the fields
// that hold lists of objects. encoding/json matches keys without regard to case,
// so the exact spelling is checked apart from the decode.
type objectKeys struct {
	allowed []string
	lists   []listKeys
}

type listKeys struct {
	field    string
	elements objectKeys
}

var receiptKeys = objectKeys{
	allowed: []string{"schemaVersion", "installerVersion", "skillsVersion", "outcome", "targets", "affectedTargets", "recovery"},
	lists: []listKeys{
		{"targets", objectKeys{
			allowed: []string{"path", "kind", "files"},
			lists:   []listKeys{{"files", objectKeys{allowed: []string{"path", "sha256"}}}},
		}},
		{"affectedTargets", objectKeys{allowed: []string{"path", "state", "recovery"}}},
	},
}

// check rejects a key that is not spelled as declared. A value of the wrong JSON
// type passes, so that the decode reports it.
func (k objectKeys) check(data []byte) error {
	var object map[string]json.RawMessage
	if json.Unmarshal(data, &object) != nil {
		return nil
	}
	for key := range object {
		if !slices.Contains(k.allowed, key) {
			return fmt.Errorf("unknown field %q", key)
		}
	}
	for _, list := range k.lists {
		var elements []json.RawMessage
		if json.Unmarshal(object[list.field], &elements) != nil {
			continue
		}
		for _, element := range elements {
			if err := list.elements.check(element); err != nil {
				return err
			}
		}
	}
	return nil
}
