package piversion

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test binary stands in for pi when fakeRole is set. No test then has to
// launch a new executable, which macOS scans for seconds first.
const fakeRole, fakeStdout, fakePIDFile = "FAKE_PI_ROLE", "FAKE_PI_STDOUT", "FAKE_PI_PIDFILE"

func TestMain(m *testing.M) {
	switch os.Getenv(fakeRole) {
	case "":
		os.Exit(m.Run())
	case "print":
		if len(os.Args) != 2 || os.Args[1] != "--version" {
			os.Exit(2)
		}
		fmt.Print(os.Getenv(fakeStdout))
		fmt.Fprint(os.Stderr, "stderr is not part of the version")
	case "leave-holder":
		// Exit at once, but leave a child that keeps stdout open.
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), fakeRole+"=hold")
		child.Stdout = os.Stdout
		if child.Start() != nil || os.WriteFile(os.Getenv(fakePIDFile), []byte(strconv.Itoa(child.Process.Pid)), 0o600) != nil {
			os.Exit(2)
		}
	case "hold":
		time.Sleep(30 * time.Second)
	}
	os.Exit(0)
}

func TestProbe(t *testing.T) {
	tests := []struct {
		name, stdout, want string
		fails              bool
	}{
		{name: "trimmed standard output", stdout: " 1.2.3\n", want: "1.2.3"},
		{name: "oversized output", stdout: strings.Repeat("x", maxOutputBytes*2), fails: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(fakeRole, "print")
			t.Setenv(fakeStdout, tt.stdout)
			got, err := Probe(context.Background(), os.Args[0])
			if got != tt.want || (err != nil) != tt.fails {
				t.Errorf("Probe = %q, %v, want %q, failure %v", got, err, tt.want, tt.fails)
			}
		})
	}
}

func TestProbeDoesNotWaitForAChildHoldingStdout(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "holder.pid")
	t.Setenv(fakeRole, "leave-holder")
	t.Setenv(fakePIDFile, pidFile)
	t.Cleanup(func() {
		data, _ := os.ReadFile(pidFile)
		if pid, err := strconv.Atoi(string(data)); err == nil {
			if holder, err := os.FindProcess(pid); err == nil {
				_ = holder.Kill()
			}
		}
	})
	result := make(chan error, 1)
	go func() {
		_, err := Probe(context.Background(), os.Args[0])
		result <- err
	}()

	select {
	case err := <-result:
		if !errors.Is(err, exec.ErrWaitDelay) {
			t.Errorf("Probe error = %v, want exec.ErrWaitDelay", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Probe waited for the child holding stdout")
	}
}
