package skillinstall

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
)

const IdentityFile = "PI_WORKER_IDENTITY"

const IdentityContent = "pi-worker-skill/v1\n"

func hasValidSkillIdentity(targetPath string) bool {
	root, err := os.Lstat(targetPath)
	if err != nil || !root.IsDir() || root.Mode()&os.ModeSymlink != 0 {
		return false
	}

	identity, err := readBoundedRegularFile(filepath.Join(targetPath, IdentityFile), int64(len(IdentityContent)))
	if err != nil || string(identity) != IdentityContent {
		return false
	}

	skill, err := readBoundedRegularFile(filepath.Join(targetPath, "SKILL.md"), maxReceiptBytes)
	if err != nil {
		return false
	}
	if !hasPiWorkerFrontMatter(skill) {
		return false
	}
	after, err := os.Lstat(targetPath)
	return err == nil && after.IsDir() && after.Mode()&os.ModeSymlink == 0 && os.SameFile(root, after)
}

func hasPiWorkerFrontMatter(data []byte) bool {
	lines := strings.Split(string(data), "\n")
	if len(lines) == 0 || strings.TrimSuffix(lines[0], "\r") != "---" {
		return false
	}

	nameCount := 0
	for _, rawLine := range lines[1:] {
		line := strings.TrimSuffix(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "---" {
			return nameCount == 1
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}

		separator := strings.IndexByte(line, ':')
		if separator < 0 {
			return false
		}
		key := strings.TrimSpace(line[:separator])
		value := strings.TrimSpace(line[separator+1:])
		if !isFrontMatterKey(key) || value == "" {
			return false
		}
		if key == "name" {
			nameCount++
			if nameCount != 1 || !frontMatterValueIsPiWorker(value) {
				return false
			}
		}
	}
	return false
}

func isFrontMatterKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (i > 0 && r >= '0' && r <= '9') || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func frontMatterValueIsPiWorker(value string) bool {
	if len(value) >= 2 && ((value[0] == '"' && value[len(value)-1] == '"') ||
		(value[0] == '\'' && value[len(value)-1] == '\'')) {
		value = value[1 : len(value)-1]
	}
	return value == "pi-worker"
}

func hasVerifiedReceiptEvidence(r Receipt) bool {
	if r.Outcome != OutcomeInstalled {
		return false
	}
	canonicalTargets := []Target{}
	for _, target := range r.Targets {
		if target.Kind == targetKindCanonical {
			canonicalTargets = append(canonicalTargets, target)
		}
	}
	if len(canonicalTargets) != 1 {
		return false
	}
	target := canonicalTargets[0]
	if !hasValidSkillIdentity(target.Path) {
		return false
	}

	identityHash := sha256.Sum256([]byte(IdentityContent))
	wantIdentityHash := hex.EncodeToString(identityHash[:])
	recordedIdentity := false
	recordedSkill := false
	for _, file := range target.Files {
		switch filepath.Clean(file.Path) {
		case IdentityFile:
			if !strings.EqualFold(file.SHA256, wantIdentityHash) {
				return false
			}
			recordedIdentity = true
		case "SKILL.md":
			recordedSkill = true
		}
	}
	return recordedIdentity && recordedSkill
}
