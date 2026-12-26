package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Exit codes. A run's own code comes from contracts, which assigns the same
// numbers.
const (
	exitOK        = 0
	exitUsage     = 2
	exitNotReady  = 3
	exitTimeout   = 7
	exitCancelled = 8
	exitInternal  = 9
)

// outputFormat is how a command writes what it found on stdout. --json selects
// jsonOutput.
type outputFormat int

const (
	humanOutput outputFormat = iota
	jsonOutput
)

// fail reports an internal failure and returns its exit code.
func (a *app) fail(format string, args ...any) int {
	fmt.Fprintf(a.stderr, "pi-worker: "+format+"\n", args...)
	return exitInternal
}

// printJSON writes v as one line on stdout. what names the document if it
// cannot be encoded.
func (a *app) printJSON(what string, v any) int {
	data, err := json.Marshal(v)
	if err != nil {
		return a.fail("encode %s: %v", what, err)
	}
	fmt.Fprintln(a.stdout, string(data))
	return exitOK
}

// controls matches what a terminal acts on instead of showing it: a sequence
// like a colour, which starts with ESC [, and any other control character
// except newline and tab. CR LF is matched to be kept.
var controls = regexp.MustCompile(`\r\n|\x1b\[[0-?]*[ -/]*[@-~]|[^\P{Cc}\n\t]`)

// textWriter keeps answers, file names and the output of a check from
// controlling the terminal. It drops the sequences and writes the other control
// characters as JSON escapes. encoding/json leaves some of them raw, so a JSON
// document can go through here and keeps its meaning.
type textWriter struct{ io.Writer }

func (w textWriter) Write(p []byte) (int, error) {
	_, err := w.Writer.Write(controls.ReplaceAllFunc(p, func(found []byte) []byte {
		if string(found) == "\r\n" {
			return found
		}
		control, size := utf8.DecodeRune(found)
		if size < len(found) {
			return nil
		}
		return fmt.Appendf(nil, `\u%04x`, control)
	}))
	return len(p), err
}

// checkedWriter remembers the first error. Nothing else looks at the errors of
// a Fprintln.
type checkedWriter struct {
	io.Writer
	err error
}

func (w *checkedWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if w.err == nil {
		w.err = err
	}
	return n, err
}

// orEmpty keeps a JSON array from being null.
func orEmpty[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

// confirm writes question to stderr, where a person who redirected stdout still
// sees it, and reads one line of stdin. Only "y" and "yes" confirm. An
// unreadable stdin is no answer. It returns ctx's error when ctx ends before or
// with the answer. The read itself cannot be interrupted: on cancel its
// goroutine stays until the process exits.
func (a *app) confirm(ctx context.Context, question string) (bool, error) {
	fmt.Fprint(a.stderr, question)
	answered := make(chan string, 1)
	go func() {
		line, err := bufio.NewReader(a.stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			line = ""
		}
		answered <- strings.ToLower(strings.TrimSpace(line))
	}()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case answer := <-answered:
		if err := ctx.Err(); err != nil {
			return false, err
		}
		return answer == "y" || answer == "yes", nil
	}
}
