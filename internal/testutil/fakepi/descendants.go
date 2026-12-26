package main

import (
	"os"
	"os/exec"
)

// startDescendants starts one process for each of these variables that is set.
// The variable names the file that gets the process id. fakepi does not end a
// descendant, so it outlives fakepi unless pi-worker ends it.
//
//	FAKEPI_SPAWN_PIDFILE                in the process group of fakepi
//	FAKEPI_SPAWN_DETACH_PIDFILE         in a session of its own, like a command of Pi's bash tool
//	FAKEPI_SPAWN_DETACH_STDERR_PIDFILE  the same, and it keeps the stderr of fakepi open
//	FAKEPI_SPAWN_DETACH_STDOUT_PIDFILE  the same, and it keeps the stdout of fakepi open
func startDescendants() {
	startDescendant("FAKEPI_SPAWN_PIDFILE", func(*exec.Cmd) {})
	startDescendant("FAKEPI_SPAWN_DETACH_PIDFILE", detachProcess)
	startDescendant("FAKEPI_SPAWN_DETACH_STDERR_PIDFILE", func(cmd *exec.Cmd) {
		detachProcess(cmd)
		cmd.Stderr = os.Stderr
	})
	startDescendant("FAKEPI_SPAWN_DETACH_STDOUT_PIDFILE", func(cmd *exec.Cmd) {
		detachProcess(cmd)
		cmd.Stdout = os.Stdout
	})
}

func startDescendant(variable string, configure func(*exec.Cmd)) {
	path := os.Getenv(variable)
	if path == "" {
		return
	}
	cmd := exec.Command(os.Args[0], "--hold")
	configure(cmd)
	if process, err := startAndCollect(cmd); err == nil {
		writePID(path, process.Pid)
	}
}

// startShell runs a command line as Pi's bash tool does, in a session of its own.
func startShell(line string) (*os.Process, error) {
	cmd := exec.Command("/bin/sh", "-c", line)
	detachProcess(cmd)
	return startAndCollect(cmd)
}

// startAndCollect starts cmd and leaves no zombie when it ends, as Pi does.
func startAndCollect(cmd *exec.Cmd) (*os.Process, error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() { _ = cmd.Wait() }()
	return cmd.Process, nil
}
