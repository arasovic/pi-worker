package durable

import "os"

// OpenNoFollow opens the file or directory at path for reading. A symbolic link
// at the last element fails the open, and a named pipe does not block it. The
// caller checks what was opened.
//
// On Windows, and on a system the flags are not known for, it is a plain open.
func OpenNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|noFollowFlags, 0)
}
