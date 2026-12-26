//go:build !darwin && !linux

package gitexec

import "os/exec"

func leaveTerminalGroup(*exec.Cmd) {}
