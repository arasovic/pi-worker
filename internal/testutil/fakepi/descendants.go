package main

import (
	"os"
	"os/exec"
)

// startDescendants starts one process for each of these variables that is set.
// The variable names the file that gets the process id. fakepi never waits for
// a descendant, so it outlives fakepi unless pi-worker ends it.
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
	if cmd.Start() == nil {
		writePID(path, cmd.Process.Pid)
	}
}
