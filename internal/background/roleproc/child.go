package roleproc

import (
	"errors"
	"fmt"
	"os"
	"sync"
)

// Child holds a role child's ends of the pipes. A literal with any of the files
// works, which is how tests drive a child handler in process.
type Child struct {
	Request   *os.File // fd 3
	Response  *os.File // fd 4
	Ownership *os.File // fd 5, worker host only

	mu     sync.Mutex
	closed bool
	err    error
}

// Close closes the files once and clears them. It is safe on a nil Child.
func (c *Child) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return c.err
	}
	c.closed = true
	var errs []error
	for _, end := range []struct {
		name string
		file **os.File
	}{{"request", &c.Request}, {"response", &c.Response}, {"ownership", &c.Ownership}} {
		if *end.file == nil {
			continue
		}
		if err := (*end.file).Close(); err != nil {
			errs = append(errs, fmt.Errorf("close %s fd: %w", end.name, err))
		}
		*end.file = nil
	}
	c.err = errors.Join(errs...)
	return c.err
}
