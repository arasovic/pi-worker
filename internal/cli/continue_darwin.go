package cli

import (
	"os"
	"os/signal"
	"syscall"
)

// handleContinue makes a signal count that came while the process was stopped,
// such as the one of "kill %1" after Ctrl-Z. On macOS a Go program does not get
// it after SIGCONT unless it handles SIGCONT too.
func handleContinue() {
	signal.Notify(make(chan os.Signal, 1), syscall.SIGCONT)
}
