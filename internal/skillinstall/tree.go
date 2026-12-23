package skillinstall

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	directoryReadBatchSize = 128
	maxTreeEntries         = 100000
)

func inspectTargets(targets []Target) ([]string, []string, []string, error) {
	verified := make([]string, 0, len(targets))
	missing := []string{}
	drifted := []string{}

	for _, target := range targets {
		cleanTarget := filepath.Clean(target.Path)
		info, err := os.Lstat(cleanTarget)
		if err != nil {
			if os.IsNotExist(err) {
				missing = append(missing, cleanTarget)
				continue
			}
			drifted = append(drifted, cleanTarget)
			continue
		}
		if !info.IsDir() {
			drifted = append(drifted, cleanTarget)
			continue
		}
		state := inspectTargetFiles(cleanTarget, target)
		finalInfo, finalErr := os.Lstat(cleanTarget)
		if finalErr != nil {
			if os.IsNotExist(finalErr) {
				state = "missing"
			} else {
				state = "drifted"
			}
		} else if !finalInfo.IsDir() || !os.SameFile(info, finalInfo) {
			state = "drifted"
		}
		switch state {
		case "missing":
			missing = append(missing, cleanTarget)
		case "drifted":
			drifted = append(drifted, cleanTarget)
		case "verified":
			verified = append(verified, cleanTarget)
		}
	}

	sort.Strings(verified)
	sort.Strings(missing)
	sort.Strings(drifted)
	return verified, missing, drifted, nil
}

func inspectTargetFiles(targetRoot string, target Target) string {
	switch target.Kind {
	case targetKindSymlink:
		// A symlink target records the directory containing the links. Its
		// receipt intentionally does not describe every entry in that directory.
		for _, file := range target.Files {
			filePath := joinReceiptPath(targetRoot, file.Path)
			got, err := inspectSymlink(filePath)
			if err != nil {
				return fileStatusFromFilesystemErr(err)
			}
			if !strings.EqualFold(got, file.SHA256) {
				return "drifted"
			}
		}
		return "verified"
	case targetKindCanonical, targetKindCopy:
		return inspectExactTree(targetRoot, target.Files)
	default:
		return "drifted"
	}
}

func inspectExactTree(targetRoot string, files []FileHash) string {
	expectedFiles := make(map[string]FileHash, len(files))
	expectedDirs := map[string]struct{}{"": {}}
	for _, file := range files {
		expectedFiles[file.Path] = file
		parts := strings.Split(file.Path, "/")
		for i := 1; i < len(parts); i++ {
			expectedDirs[strings.Join(parts[:i], "/")] = struct{}{}
		}
	}

	seenFiles := make(map[string]struct{}, len(files))
	entryCount := 0
	status := walkExactDirectory(targetRoot, "", expectedFiles, expectedDirs, seenFiles, &entryCount)
	if status != "verified" {
		return status
	}
	if len(seenFiles) != len(expectedFiles) {
		return "missing"
	}
	return "verified"
}

func walkExactDirectory(dirPath, relativeDir string, expectedFiles map[string]FileHash, expectedDirs, seenFiles map[string]struct{}, entryCount *int) string {
	before, err := os.Lstat(dirPath)
	if err != nil {
		return fileStatusFromFilesystemErr(err)
	}
	if !before.IsDir() || before.Mode()&os.ModeSymlink != 0 {
		return "drifted"
	}

	dir, err := openNoFollow(dirPath)
	if err != nil {
		return "drifted"
	}
	defer dir.Close()
	opened, err := dir.Stat()
	if err != nil || !opened.IsDir() || opened.Mode()&os.ModeSymlink != 0 || !os.SameFile(before, opened) {
		return "drifted"
	}

	for {
		entries, readErr := dir.Readdir(directoryReadBatchSize)
		for _, entry := range entries {
			(*entryCount)++
			if *entryCount > maxTreeEntries {
				return "drifted"
			}

			name := entry.Name()
			relativePath := name
			if relativeDir != "" {
				relativePath = relativeDir + "/" + name
			}
			childPath := filepath.Join(dirPath, name)
			child, lstatErr := os.Lstat(childPath)
			if lstatErr != nil {
				return fileStatusFromFilesystemErr(lstatErr)
			}
			if child.Mode()&os.ModeSymlink != 0 {
				return "drifted"
			}
			if child.IsDir() {
				if _, ok := expectedDirs[relativePath]; !ok {
					return "drifted"
				}
				if status := walkExactDirectory(childPath, relativePath, expectedFiles, expectedDirs, seenFiles, entryCount); status != "verified" {
					return status
				}
				continue
			}
			if !child.Mode().IsRegular() {
				return "drifted"
			}
			expected, ok := expectedFiles[relativePath]
			if !ok {
				return "drifted"
			}
			got, hashErr := inspectRegular(childPath)
			if hashErr != nil {
				return "drifted"
			}
			if !strings.EqualFold(got, expected.SHA256) {
				return "drifted"
			}
			seenFiles[relativePath] = struct{}{}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "drifted"
		}
	}

	after, err := os.Lstat(dirPath)
	if err != nil {
		return fileStatusFromFilesystemErr(err)
	}
	if !after.IsDir() || after.Mode()&os.ModeSymlink != 0 || !os.SameFile(before, after) {
		return "drifted"
	}
	return "verified"
}

func inspectRegular(path string) (sum string, err error) {
	before, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !before.Mode().IsRegular() {
		return "", errors.New("managed path is not a regular file")
	}

	f, err := openNoFollow(path)
	if err != nil {
		return "", err
	}
	defer func() {
		if closeErr := f.Close(); err == nil && closeErr != nil {
			sum = ""
			err = closeErr
		}
	}()

	opened, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !os.SameFile(before, opened) {
		return "", errors.New("managed file changed before hashing")
	}

	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		return "", err
	}

	after, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return "", errors.New("managed file changed after hashing")
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func inspectSymlink(path string) (string, error) {
	dest, err := os.Readlink(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(dest))
	return hex.EncodeToString(sum[:]), nil
}

func fileStatusFromFilesystemErr(err error) string {
	if os.IsNotExist(err) {
		return "missing"
	}
	if strings.Contains(err.Error(), "is a directory") {
		return "drifted"
	}
	return "drifted"
}

func joinReceiptPath(root, filePath string) string {
	parts := append([]string{root}, strings.Split(filePath, "/")...)
	return filepath.Join(parts...)
}
