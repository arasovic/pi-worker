package skillinstall

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// IdentityFile is the marker file of an installed pi-worker skill, and
// IdentityContent is what it holds.
const (
	IdentityFile    = "PI_WORKER_IDENTITY"
	IdentityContent = "pi-worker-skill/v1\n"
)

const skillFile = "SKILL.md"

// identityOf says whose skill is at path, which is a directory or a link to one.
// This skill has the marker file and a skill file that names pi-worker.
func identityOf(path string) (ExternalIdentity, error) {
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%s is not a directory", path)
	}
	skill, err := readStableRegularFile(filepath.Join(path, skillFile), maxReceiptBytes)
	if err != nil || !hasPiWorkerFrontMatter(skill) {
		return ExternalIdentityNone, nil
	}
	marker, err := readStableRegularFile(filepath.Join(path, IdentityFile), maxReceiptBytes)
	switch {
	case err != nil:
		return ExternalIdentityNone, nil
	case string(marker) == IdentityContent:
		return ExternalIdentityCurrent, nil
	}
	return ExternalIdentityUnknown, nil
}

// holdsSkill reports whether this skill is at path.
func holdsSkill(path string) bool {
	identity, err := identityOf(path)
	return err == nil && identity == ExternalIdentityCurrent
}

// hasPiWorkerFrontMatter accepts a closed front matter block of key and value
// lines that names pi-worker exactly once. It is stricter than YAML on purpose.
func hasPiWorkerFrontMatter(data []byte) bool {
	lines := strings.Split(string(data), "\n")
	if strings.TrimSuffix(lines[0], "\r") != "---" {
		return false
	}
	names := 0
	for _, line := range lines[1:] {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" {
			return names == 1
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		key, value, found := strings.Cut(line, ":")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if !found || !isFrontMatterKey(key) || value == "" {
			return false
		}
		if key == "name" {
			names++
			if names != 1 || unquote(value) != "pi-worker" {
				return false
			}
		}
	}
	return false
}

func isFrontMatterKey(key string) bool {
	for i, r := range key {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z'
		digit := i > 0 && r >= '0' && r <= '9'
		if !letter && !digit && r != '_' && r != '-' {
			return false
		}
	}
	return key != ""
}

// unquote removes one pair of matching quotes.
func unquote(value string) string {
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		return value[1 : len(value)-1]
	}
	return value
}

// hasVerifiedReceiptEvidence reports whether an installed receipt can prove
// anything. That needs exactly one canonical target that holds this skill, with
// the marker and the skill file among its recorded files.
func hasVerifiedReceiptEvidence(r Receipt) bool {
	var canonical []Target
	for _, target := range r.Targets {
		if target.Kind == targetKindCanonical {
			canonical = append(canonical, target)
		}
	}
	if len(canonical) != 1 || !holdsSkill(canonical[0].Path) {
		return false
	}
	sum := sha256.Sum256([]byte(IdentityContent))
	identityHash := hex.EncodeToString(sum[:])
	marker, skill := false, false
	for _, file := range canonical[0].Files {
		switch filepath.Clean(file.Path) {
		case IdentityFile:
			if !strings.EqualFold(file.SHA256, identityHash) {
				return false
			}
			marker = true
		case skillFile:
			skill = true
		}
	}
	return marker && skill
}
