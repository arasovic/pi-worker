package cli

import "fmt"

// perTask holds what one run flag declared, bound to the task each value
// follows.
type perTask[T any] struct {
	flag   string
	byTask map[int]T
	// leading holds the values given before the first task. For --model and
	// --thinking it is the one run-level value. For --writes and --data it
	// waits for bindLeading.
	leading []T
}

func newPerTask[T any](flag string) perTask[T] {
	return perTask[T]{flag: flag, byTask: make(map[int]T)}
}

// of returns what task i declared.
func (p perTask[T]) of(i int) (T, bool) {
	value, ok := p.byTask[i]
	return value, ok
}

// runLevel returns the value given before the first task.
func (p perTask[T]) runLevel() (value T, ok bool) {
	if len(p.leading) == 0 {
		return value, false
	}
	return p.leading[0], true
}

// bind gives value to task i. A negative i means no task came yet.
func (p *perTask[T]) bind(i int, value T) error {
	if i < 0 {
		p.leading = append(p.leading, value)
		return nil
	}
	if _, taken := p.byTask[i]; taken {
		return fmt.Errorf("%s specified more than once for task %d", p.flag, i+1)
	}
	p.byTask[i] = value
	return nil
}

// bindParsed parses text and binds the result, so that a malformed value is
// reported before a repeated flag.
func (p *perTask[T]) bindParsed(i int, text string, parse func(string) (T, error)) error {
	value, err := parse(text)
	if err != nil {
		return err
	}
	return p.bind(i, value)
}

// bindLeading gives a declaration made before the first task to the only task.
// With several tasks no task can be named, so it is refused.
func (p *perTask[T]) bindLeading(tasks int) error {
	if len(p.leading) == 0 {
		return nil
	}
	if tasks != 1 {
		return fmt.Errorf("%[1]s must follow the --task or --task-file it declares: with more than one task, a %[1]s that precedes them all is ambiguous; place each %[1]s directly after its task", p.flag)
	}
	if _, taken := p.byTask[0]; taken || len(p.leading) > 1 {
		return fmt.Errorf("%s specified more than once for task 1", p.flag)
	}
	p.byTask[0] = p.leading[0]
	return nil
}
