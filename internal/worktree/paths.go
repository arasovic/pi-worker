package worktree

import (
	"os"
	"path/filepath"
)

// Git reports the physical spelling of a repository reached through a symlink
// (/private/var/...) while a caller may hold the other one (/var/...), so
// directories are compared by identity (#229).

// samePath reports whether a and b name the same directory. When a does not
// exist there is no identity to compare, and only the same clean spelling
// counts.
func samePath(a, b string) bool {
	info := statIfExists(a)
	if info == nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return sameDir(b, info)
}

// sameDir reports whether path is the directory info describes.
func sameDir(path string, info os.FileInfo) bool {
	got := statIfExists(path)
	return got != nil && os.SameFile(got, info)
}

// statIfExists returns the info for path, or nil when it cannot be read.
func statIfExists(path string) os.FileInfo {
	info, err := os.Stat(path)
	if err != nil {
		return nil
	}
	return info
}
