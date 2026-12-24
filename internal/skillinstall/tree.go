package skillinstall

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/arasovic/pi-worker/internal/durable"
)

const (
	directoryReadBatchSize = 128
	maxTreeEntries         = 100000
)

// targetState is what the disk says about one target.
type targetState int

const (
	targetVerified targetState = iota // as the receipt records it
	targetMissing                     // a recorded file is gone
	targetDrifted                     // changed, or cannot be checked
)

// stateOfError is the state of a target after a failed file operation.
func stateOfError(err error) targetState {
	if errors.Is(err, fs.ErrNotExist) {
		return targetMissing
	}
	return targetDrifted
}

// targetReport sorts the target paths of a receipt by their state.
type targetReport struct {
	verified, missing, drifted []string
}

func inspectTargets(targets []Target) targetReport {
	var report targetReport
	for _, target := range targets {
		path := filepath.Clean(target.Path)
		switch inspectTarget(path, target) {
		case targetVerified:
			report.verified = append(report.verified, path)
		case targetMissing:
			report.missing = append(report.missing, path)
		case targetDrifted:
			report.drifted = append(report.drifted, path)
		}
	}
	sort.Strings(report.verified)
	sort.Strings(report.missing)
	sort.Strings(report.drifted)
	return report
}

// status is the verdict of the targets and the recorded outcome.
func (r targetReport) status(outcome Outcome) InspectionStatus {
	switch {
	case len(r.missing) > 0:
		return StatusMissing
	case len(r.drifted) > 0:
		return StatusDrifted
	case outcome == OutcomeInstalled:
		return StatusVerified
	case outcome == OutcomeBlocked:
		return StatusBlocked
	case outcome == OutcomeSkipped:
		return StatusSkipped
	}
	return StatusFailed
}

// inspectTarget checks the directory at path, and checks again afterwards that
// the same directory still has the name.
func inspectTarget(path string, target Target) targetState {
	before, err := os.Lstat(path)
	if err != nil {
		return stateOfError(err)
	}
	if !before.IsDir() {
		return targetDrifted
	}
	var state targetState
	if target.Kind == targetKindSymlink {
		state = inspectLinks(path, target.Files)
	} else {
		state = inspectExactTree(path, target.Files)
	}
	after, err := os.Lstat(path)
	if err != nil {
		return stateOfError(err)
	}
	if !after.IsDir() || !os.SameFile(before, after) {
		return targetDrifted
	}
	return state
}

// inspectLinks checks the recorded links. The directory may hold other entries,
// which the receipt does not describe.
func inspectLinks(root string, files []FileHash) targetState {
	for _, file := range files {
		destination, err := os.Readlink(joinReceiptPath(root, file.Path))
		if err != nil {
			return stateOfError(err)
		}
		sum := sha256.Sum256([]byte(destination))
		if !strings.EqualFold(hex.EncodeToString(sum[:]), file.SHA256) {
			return targetDrifted
		}
	}
	return targetVerified
}

// exactTree walks a directory that must hold the recorded files and nothing
// else.
type exactTree struct {
	files   map[string]string // slash path to SHA-256
	dirs    map[string]bool
	seen    map[string]bool
	entries int
}

func inspectExactTree(root string, files []FileHash) targetState {
	tree := exactTree{
		files: make(map[string]string, len(files)),
		dirs:  map[string]bool{},
		seen:  make(map[string]bool, len(files)),
	}
	for _, file := range files {
		tree.files[file.Path] = file.SHA256
		parts := strings.Split(file.Path, "/")
		for i := 1; i < len(parts); i++ {
			tree.dirs[strings.Join(parts[:i], "/")] = true
		}
	}
	if state := tree.walk(root, ""); state != targetVerified {
		return state
	}
	if len(tree.seen) != len(tree.files) {
		return targetMissing
	}
	return targetVerified
}

// walk checks the entries of the directory at path, whose slash path below the
// root is relative. It follows no link, and the name must hold the same
// directory before, during and after the read.
func (t *exactTree) walk(path, relative string) targetState {
	before, err := os.Lstat(path)
	if err != nil {
		return stateOfError(err)
	}
	if !before.IsDir() {
		return targetDrifted
	}
	dir, err := durable.OpenNoFollow(path)
	if err != nil {
		return targetDrifted
	}
	defer dir.Close()
	opened, err := dir.Stat()
	if err != nil || !opened.IsDir() || !os.SameFile(before, opened) {
		return targetDrifted
	}

	if state := t.checkEntries(dir, path, relative); state != targetVerified {
		return state
	}

	after, err := os.Lstat(path)
	if err != nil {
		return stateOfError(err)
	}
	if !after.IsDir() || !os.SameFile(before, after) {
		return targetDrifted
	}
	return targetVerified
}

// checkEntries checks what the open directory dir holds.
func (t *exactTree) checkEntries(dir *os.File, path, relative string) targetState {
	for {
		entries, readErr := dir.Readdir(directoryReadBatchSize)
		for _, entry := range entries {
			name := entry.Name()
			if relative != "" {
				name = relative + "/" + name
			}
			if state := t.check(filepath.Join(path, entry.Name()), name); state != targetVerified {
				return state
			}
		}
		if readErr == io.EOF {
			return targetVerified
		}
		if readErr != nil {
			return targetDrifted
		}
	}
}

// check checks one entry of the tree.
func (t *exactTree) check(path, relative string) targetState {
	t.entries++
	if t.entries > maxTreeEntries {
		return targetDrifted
	}
	info, err := os.Lstat(path)
	if err != nil {
		return stateOfError(err)
	}
	if info.IsDir() {
		if !t.dirs[relative] {
			return targetDrifted
		}
		return t.walk(path, relative)
	}
	want, recorded := t.files[relative]
	if !info.Mode().IsRegular() || !recorded {
		return targetDrifted
	}
	got, err := hashRegularFile(path)
	if err != nil || !strings.EqualFold(got, want) {
		return targetDrifted
	}
	t.seen[relative] = true
	return targetVerified
}

// hashRegularFile returns the SHA-256 of the file at path. It fails when the
// name changes hands while the file is read.
func hashRegularFile(path string) (sum string, err error) {
	before, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !before.Mode().IsRegular() {
		return "", errors.New("managed path is not a regular file")
	}
	f, err := durable.OpenNoFollow(path)
	if err != nil {
		return "", err
	}
	defer func() {
		if closeErr := f.Close(); err == nil && closeErr != nil {
			sum, err = "", closeErr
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

// joinReceiptPath joins a slash-separated path of the receipt to root.
func joinReceiptPath(root, filePath string) string {
	return filepath.Join(root, filepath.FromSlash(filePath))
}
