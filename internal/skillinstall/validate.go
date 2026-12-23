package skillinstall

import (
	"encoding/hex"
	"errors"
	"fmt"
	posixpath "path"
	"path/filepath"
	"slices"
	"strings"
)

// validateReceipt checks what a decoded receipt says. It does not look at the
// files.
func validateReceipt(r Receipt) error {
	if err := validateHeader(r); err != nil {
		return err
	}
	if err := validateOutcome(r); err != nil {
		return err
	}
	if err := validateRecoveryCommands(r.Recovery, "recovery"); err != nil {
		return err
	}
	if err := validateTargets(r.Targets); err != nil {
		return err
	}
	return validateAffectedTargets(r.AffectedTargets)
}

func validateHeader(r Receipt) error {
	for _, field := range []struct{ name, value string }{
		{"installerVersion", r.InstallerVersion},
		{"skillsVersion", r.SkillsVersion},
		{"outcome", string(r.Outcome)},
	} {
		if err := rejectNUL(field.name, field.value); err != nil {
			return err
		}
	}
	switch {
	case strings.TrimSpace(r.InstallerVersion) == "":
		return errors.New("installerVersion must not be empty")
	case strings.TrimSpace(r.SkillsVersion) == "":
		return errors.New("skillsVersion must not be empty")
	case r.Targets == nil:
		return errors.New("targets must not be null")
	case r.AffectedTargets == nil:
		return errors.New("affectedTargets must not be null")
	case r.Recovery == nil:
		return errors.New("recovery must not be null")
	case r.SchemaVersion != SchemaVersion:
		return fmt.Errorf("unsupported schemaVersion %d: want %d", r.SchemaVersion, SchemaVersion)
	}
	return nil
}

// validateOutcome checks that the lists fit the outcome.
func validateOutcome(r Receipt) error {
	switch r.Outcome {
	case OutcomeInstalled:
		if len(r.Targets) == 0 {
			return errors.New("installed outcome requires at least one target")
		}
		if len(r.AffectedTargets) != 0 {
			return errors.New("installed outcome must not include affectedTargets")
		}
	case OutcomeBlocked:
		if len(r.AffectedTargets) == 0 {
			return errors.New("blocked outcome requires at least one affectedTarget")
		}
	case OutcomeSkipped, OutcomeFailed:
	default:
		return fmt.Errorf("invalid outcome %q", r.Outcome)
	}
	return nil
}

func validateTargets(targets []Target) error {
	seen := map[string]bool{}
	for _, target := range targets {
		if err := validateTargetPath(target); err != nil {
			return err
		}
		clean := filepath.Clean(target.Path)
		if seen[clean] {
			return fmt.Errorf("duplicate target path %q", clean)
		}
		seen[clean] = true
		if err := validateTargetFiles(target); err != nil {
			return err
		}
	}
	return nil
}

func validateTargetPath(target Target) error {
	label := fmt.Sprintf("target %q", target.Path)
	if err := rejectNUL(label, target.Path, target.Kind); err != nil {
		return err
	}
	for _, file := range target.Files {
		if err := rejectNUL(label+" file", file.Path, file.SHA256); err != nil {
			return err
		}
	}
	if target.Path == "" {
		return errors.New("target path is empty")
	}
	if !filepath.IsAbs(target.Path) {
		return fmt.Errorf("target path %q is not absolute", target.Path)
	}
	return nil
}

func validateTargetFiles(target Target) error {
	if !slices.Contains([]string{targetKindCanonical, targetKindSymlink, targetKindCopy}, target.Kind) {
		return fmt.Errorf("invalid target kind %q", target.Kind)
	}
	if len(target.Files) == 0 {
		return fmt.Errorf("target %q files must not be empty", target.Path)
	}
	seen := map[string]bool{}
	for _, file := range target.Files {
		if file.Path == "" {
			return fmt.Errorf("target %q has empty file path", target.Path)
		}
		if !isRelativeSlashPath(file.Path) {
			return fmt.Errorf("target %q file path %q is not a normalized POSIX relative path", target.Path, file.Path)
		}
		if seen[file.Path] {
			return fmt.Errorf("target %q has duplicate file path %q", target.Path, file.Path)
		}
		seen[file.Path] = true
		if !isSHA256(file.SHA256) {
			return fmt.Errorf("target %q file %q has invalid sha256", target.Path, file.Path)
		}
	}
	return nil
}

func validateAffectedTargets(targets []AffectedTarget) error {
	seen := map[string]bool{}
	for _, affected := range targets {
		if err := validateAffectedPath(affected); err != nil {
			return err
		}
		clean := filepath.Clean(affected.Path)
		if seen[clean] {
			return fmt.Errorf("duplicate affected target path %q", clean)
		}
		seen[clean] = true
		switch affected.State {
		case AffectedUnmanaged, AffectedDrifted, AffectedConflicting:
		default:
			return fmt.Errorf("invalid affected state %q", affected.State)
		}
		if affected.Recovery == nil {
			return errors.New("affected recovery must not be null")
		}
		if err := validateRecoveryCommands(affected.Recovery, "affected recovery"); err != nil {
			return err
		}
	}
	return nil
}

func validateAffectedPath(affected AffectedTarget) error {
	if err := rejectNUL("affected target", affected.Path, string(affected.State)); err != nil {
		return err
	}
	if err := rejectNUL("affected recovery", affected.Recovery...); err != nil {
		return err
	}
	if affected.Path == "" {
		return errors.New("affected path is empty")
	}
	if !filepath.IsAbs(affected.Path) {
		return fmt.Errorf("affected path %q is not absolute", affected.Path)
	}
	return nil
}

func validateRecoveryCommands(commands []string, field string) error {
	for i, command := range commands {
		if strings.ContainsRune(command, '\x00') {
			return fmt.Errorf("%s[%d] must not contain NUL", field, i)
		}
		if strings.TrimSpace(command) == "" {
			return fmt.Errorf("%s[%d] must not be empty", field, i)
		}
	}
	return nil
}

func rejectNUL(field string, values ...string) error {
	for _, value := range values {
		if strings.ContainsRune(value, '\x00') {
			return fmt.Errorf("%s must not contain NUL", field)
		}
	}
	return nil
}

func isSHA256(value string) bool {
	_, err := hex.DecodeString(value)
	return err == nil && len(value) == 64
}

// isRelativeSlashPath reports whether path is clean, relative, slash-separated
// and stays below its root.
func isRelativeSlashPath(path string) bool {
	if path == "" || path == "." || strings.ContainsRune(path, '\\') || posixpath.IsAbs(path) || posixpath.Clean(path) != path {
		return false
	}
	return !slices.Contains(strings.Split(path, "/"), "..")
}
