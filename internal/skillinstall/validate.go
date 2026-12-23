package skillinstall

import (
	"encoding/hex"
	"errors"
	"fmt"
	posixpath "path"
	"path/filepath"
	"strings"
)

func validateReceipt(r Receipt) error {
	stringFields := []struct {
		name  string
		value string
	}{
		{"installerVersion", r.InstallerVersion},
		{"skillsVersion", r.SkillsVersion},
		{"outcome", string(r.Outcome)},
	}
	for _, field := range stringFields {
		if strings.ContainsRune(field.value, '\x00') {
			return fmt.Errorf("%s must not contain NUL", field.name)
		}
	}

	if strings.TrimSpace(r.InstallerVersion) == "" {
		return errors.New("installerVersion must not be empty")
	}
	if strings.TrimSpace(r.SkillsVersion) == "" {
		return errors.New("skillsVersion must not be empty")
	}
	if r.Targets == nil {
		return errors.New("targets must not be null")
	}
	if r.AffectedTargets == nil {
		return errors.New("affectedTargets must not be null")
	}
	if r.Recovery == nil {
		return errors.New("recovery must not be null")
	}
	if r.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported schemaVersion %d: want %d", r.SchemaVersion, SchemaVersion)
	}
	if !isValidOutcome(r.Outcome) {
		return fmt.Errorf("invalid outcome %q", r.Outcome)
	}

	if r.Outcome == OutcomeInstalled && len(r.Targets) == 0 {
		return errors.New("installed outcome requires at least one target")
	}
	if r.Outcome == OutcomeInstalled && len(r.AffectedTargets) != 0 {
		return errors.New("installed outcome must not include affectedTargets")
	}
	if r.Outcome == OutcomeBlocked && len(r.AffectedTargets) == 0 {
		return errors.New("blocked outcome requires at least one affectedTarget")
	}

	if err := validateRecoveryCommands(r.Recovery, "recovery"); err != nil {
		return err
	}

	seenTargets := map[string]struct{}{}
	for _, t := range r.Targets {
		if err := rejectNULStrings([]string{t.Path, t.Kind}, fmt.Sprintf("target %q", t.Path)); err != nil {
			return err
		}
		for _, file := range t.Files {
			if err := rejectNULStrings([]string{file.Path, file.SHA256}, fmt.Sprintf("target %q file", t.Path)); err != nil {
				return err
			}
		}
		if t.Path == "" {
			return errors.New("target path is empty")
		}
		if !filepath.IsAbs(t.Path) {
			return fmt.Errorf("target path %q is not absolute", t.Path)
		}
		cleanTarget := filepath.Clean(t.Path)
		if _, ok := seenTargets[cleanTarget]; ok {
			return fmt.Errorf("duplicate target path %q", cleanTarget)
		}
		seenTargets[cleanTarget] = struct{}{}
		if !isValidKind(t.Kind) {
			return fmt.Errorf("invalid target kind %q", t.Kind)
		}
		if len(t.Files) == 0 {
			return fmt.Errorf("target %q files must not be empty", t.Path)
		}
		seenFiles := map[string]struct{}{}
		for _, file := range t.Files {
			if file.Path == "" {
				return fmt.Errorf("target %q has empty file path", t.Path)
			}
			if !isValidReceiptFilePath(file.Path) {
				return fmt.Errorf("target %q file path %q is not a normalized POSIX relative path", t.Path, file.Path)
			}
			if _, ok := seenFiles[file.Path]; ok {
				return fmt.Errorf("target %q has duplicate file path %q", t.Path, file.Path)
			}
			seenFiles[file.Path] = struct{}{}
			if !isValidSHA256(file.SHA256) {
				return fmt.Errorf("target %q file %q has invalid sha256", t.Path, file.Path)
			}
		}
	}

	seenAffected := map[string]struct{}{}
	for _, affected := range r.AffectedTargets {
		if err := rejectNULStrings([]string{affected.Path, string(affected.State)}, "affected target"); err != nil {
			return err
		}
		if err := rejectNULStrings(affected.Recovery, "affected recovery"); err != nil {
			return err
		}
		if affected.Path == "" {
			return errors.New("affected path is empty")
		}
		if !filepath.IsAbs(affected.Path) {
			return fmt.Errorf("affected path %q is not absolute", affected.Path)
		}
		cleanAffected := filepath.Clean(affected.Path)
		if _, ok := seenAffected[cleanAffected]; ok {
			return fmt.Errorf("duplicate affected target path %q", cleanAffected)
		}
		seenAffected[cleanAffected] = struct{}{}
		if !isValidAffectedState(affected.State) {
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

func rejectNULStrings(values []string, field string) error {
	for _, value := range values {
		if strings.ContainsRune(value, '\x00') {
			return fmt.Errorf("%s must not contain NUL", field)
		}
	}
	return nil
}

func isValidOutcome(outcome Outcome) bool {
	switch outcome {
	case OutcomeInstalled, OutcomeBlocked, OutcomeSkipped, OutcomeFailed:
		return true
	default:
		return false
	}
}

func isValidKind(kind string) bool {
	switch kind {
	case targetKindCanonical, targetKindSymlink, targetKindCopy:
		return true
	default:
		return false
	}
}

func isValidAffectedState(state AffectedState) bool {
	switch state {
	case AffectedUnmanaged, AffectedDrifted, AffectedConflicting:
		return true
	default:
		return false
	}
}

func isValidSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	if err != nil || len(decoded) != 32 {
		return false
	}
	return true
}

func isValidReceiptFilePath(filePath string) bool {
	if filePath == "" || strings.ContainsRune(filePath, '\\') || posixpath.IsAbs(filePath) {
		return false
	}
	if filePath == "." || posixpath.Clean(filePath) != filePath {
		return false
	}
	for _, part := range strings.Split(filePath, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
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
