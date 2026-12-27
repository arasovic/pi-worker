// Command fakepi is a scripted stand-in for Pi's RPC mode, which tests run as a
// child process. It accepts the flags that internal/pi passes to Pi, reads one
// JSON object per line from stdin and writes one per line to stdout.
//
// The arguments of a worker are fixed, so a test configures fakepi through the
// environment:
//
//	FAKEPI_SCRIPT          the script.Script to play
//	FAKEPI_SEQUENCE_STATE  carries the place in each trigger sequence to the next process
//	FAKEPI_LOG             gets the id and type of every request
//	FAKEPI_META            gets the arguments, the directory and the variable FAKEPI_ENV names
//	FAKEPI_PIDFILE         gets the process id
//	FAKEPI_STDERR          text to print on stderr
//	FAKEPI_HOLD            "1" keeps the process alive after stdin ends
//
// The variables that start further processes are listed in descendants.go.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	options, err := parseFlags(args)
	if err != nil {
		fmt.Fprintf(stderr, "fakepi: %v\n", err)
		return 2
	}
	if options.hold {
		holdForever()
	}
	recordStart()
	startDescendants()
	if text := os.Getenv("FAKEPI_STDERR"); text != "" {
		fmt.Fprintln(stderr, text)
	}

	s, err := newSession(options.sessionDir, stdout)
	if err == nil {
		terminated := make(chan os.Signal, 1)
		signal.Notify(terminated, syscall.SIGTERM)
		go func() {
			<-terminated
			s.killShell()
			os.Exit(143)
		}()
		err = s.serve(stdin)
	}
	switch {
	case errors.Is(err, errExit):
		return 0
	case err != nil:
		fmt.Fprintf(stderr, "fakepi: %v\n", err)
		return 1
	}
	if os.Getenv("FAKEPI_HOLD") == "1" {
		holdForever()
	}
	return 0
}

// options are the flags that change what fakepi does.
type options struct {
	sessionDir string
	hold       bool
}

func parseFlags(args []string) (options, error) {
	var o options
	flags := flag.NewFlagSet("fakepi", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	mode := flags.String("mode", "", "")
	tools := flags.String("tools", "", "")
	flags.String("name", "", "")
	flags.StringVar(&o.sessionDir, "session-dir", "", "")
	flags.BoolVar(&o.hold, "hold", false, "block forever, as a descendant of another fakepi")
	for _, name := range []string{
		"no-context-files", "no-extensions", "no-skills", "no-prompt-templates", "no-themes", "no-approve",
	} {
		flags.Bool(name, false, "")
	}
	if err := flags.Parse(args); err != nil {
		return o, fmt.Errorf("invalid pi flags: %w", err)
	}
	if o.hold {
		return o, nil
	}
	if *mode != "rpc" {
		return o, fmt.Errorf("expected --mode rpc, got %q", *mode)
	}
	if *tools == "" {
		return o, errors.New("expected a --tools allowlist")
	}
	return o, nil
}

// holdForever blocks until a signal ends the process. An empty select would
// trip the deadlock detector of the runtime.
func holdForever() {
	for {
		time.Sleep(24 * time.Hour)
	}
}

// recordStart tells the test which process started, and how.
func recordStart() {
	if path := os.Getenv("FAKEPI_META"); path != "" {
		dir, err := os.Getwd()
		if err != nil {
			panic(err)
		}
		variable := os.Getenv("FAKEPI_ENV")
		_ = os.WriteFile(path, mustMarshal(map[string]any{
			"argv": os.Args,
			"cwd":  dir,
			"env":  map[string]string{variable: os.Getenv(variable)},
		}), 0o600)
	}
	if path := os.Getenv("FAKEPI_PIDFILE"); path != "" {
		writePID(path, os.Getpid())
	}
}

func writePID(path string, pid int) {
	_ = os.WriteFile(path, []byte(strconv.Itoa(pid)), 0o600)
}

func mustMarshal(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}
