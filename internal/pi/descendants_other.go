//go:build !darwin && !linux

package pi

// LiveDescendants finds nothing where descendant lookup is not implemented.
func LiveDescendants([]ProcessIdentity) [][]ProcessIdentity { return nil }
