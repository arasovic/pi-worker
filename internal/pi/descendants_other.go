//go:build !darwin && !linux

package pi

// ProcessIdentity names a process by pid and creation time.
type ProcessIdentity struct {
	PID        int
	CreateTime int64
}

// LiveDescendants finds nothing where descendant lookup is not implemented.
func LiveDescendants(roots []ProcessIdentity) [][]ProcessIdentity {
	return nil
}
