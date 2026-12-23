package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/arasovic/pi-worker/internal/pi"
)

// argScanner walks the arguments of one command. A flag's value is attached
// with "=" or is the next argument. A missing value is reported before a
// repeated flag.
type argScanner struct {
	args []string
	next int
	// arg is the current argument; name and attached are its two halves
	// around "=".
	arg, name, attached string
	hasAttached         bool
	seen                map[string]bool
}

func scanArgs(args []string) *argScanner {
	return &argScanner{args: args, seen: make(map[string]bool)}
}

// scan moves to the next argument and reports whether there was one.
func (s *argScanner) scan() bool {
	if s.next >= len(s.args) {
		return false
	}
	s.arg = s.args[s.next]
	s.next++
	s.name, s.attached, s.hasAttached = strings.Cut(s.arg, "=")
	return true
}

// value returns the flag's value, taking the next argument when none is
// attached.
func (s *argScanner) value() (string, error) {
	if s.hasAttached {
		return s.attached, nil
	}
	if s.next >= len(s.args) {
		return "", fmt.Errorf("flag %s requires a value", s.name)
	}
	s.next++
	return s.args[s.next-1], nil
}

// once refuses a flag that already appeared.
func (s *argScanner) once() error {
	if s.seen[s.name] {
		return repeatedFlag(s.name)
	}
	s.seen[s.name] = true
	return nil
}

// valueOnce is the value of a flag that may appear once.
func (s *argScanner) valueOnce() (string, error) {
	value, err := s.value()
	if err != nil {
		return "", err
	}
	return value, s.once()
}

// boolean accepts a flag that takes no value and may appear once.
func (s *argScanner) boolean() error {
	if s.hasAttached {
		return fmt.Errorf("flag %s does not take a value", s.name)
	}
	return s.once()
}

// timeout reads a flag that may appear once and holds a positive duration.
func (s *argScanner) timeout() (time.Duration, error) {
	value, err := s.valueOnce()
	if err != nil {
		return 0, err
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("invalid timeout %q: %v", value, err)
	}
	if duration <= 0 {
		return 0, fmt.Errorf("invalid timeout %q: must be positive", value)
	}
	return duration, nil
}

// unexpected is the error for an argument the command does not take.
func (s *argScanner) unexpected() error {
	if strings.HasPrefix(s.arg, "-") {
		return fmt.Errorf("unknown flag %q", s.arg)
	}
	return fmt.Errorf("unexpected argument %q", s.arg)
}

func repeatedFlag(name string) error {
	return fmt.Errorf("flag %s specified more than once", name)
}

// validateModel checks the shape of a model given on the command line. Whether
// the catalog offers it is checked later.
func validateModel(model string) error {
	if _, _, ok := pi.SplitModelSelector(model); !ok {
		return fmt.Errorf("invalid model %q: expected provider/model", model)
	}
	return nil
}

func invalidWorktreeNameError(name string) error {
	return fmt.Errorf("invalid worktree name %q: use 1 to 64 characters of lowercase letters, digits and hyphens, starting and ending with a letter or digit", name)
}
