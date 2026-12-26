package cli

import (
	"context"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/arasovic/pi-worker/internal/background"
	"github.com/arasovic/pi-worker/internal/background/snapshot"
	"github.com/arasovic/pi-worker/internal/config"
	"github.com/arasovic/pi-worker/internal/doctor"
	"github.com/arasovic/pi-worker/internal/pi"
	"github.com/arasovic/pi-worker/internal/piversion"
	"github.com/arasovic/pi-worker/internal/runlog"
	"github.com/arasovic/pi-worker/internal/skillinstall"
	"github.com/arasovic/pi-worker/internal/worktree"
	"golang.org/x/term"
)

// piCommand is the Pi found on PATH.
const piCommand = "pi"

// versionProbeTimeout bounds the Pi version check made before a run.
const versionProbeTimeout = 5 * time.Second

// environment is what commands take from the machine. Only tests change a
// field after systemEnvironment.
type environment struct {
	// signalContext returns the context of a command's work and its release.
	signalContext func() (context.Context, context.CancelFunc)
	// isTerminal reports whether this process's stdin can answer a question.
	isTerminal func() bool

	configPath func() (string, error)
	recordsDir func() (string, error)
	legacyRoot func() (string, error)

	// interrupted and survivors look for trouble earlier runs left behind.
	interrupted func(recordsDir string) ([]string, error)
	survivors   func(recordsDir string) ([]runlog.RunSurvivors, error)

	supportsRuns func() bool
	newManager   func(recordsDir, legacyRoot, admissionRoot string, maxModelWorkers int) (*background.Manager, error)
	// piExecutable is the Pi every worker drives. roleExecutable is the program
	// a supervisor is started from; empty means this one.
	piExecutable, roleExecutable string
	probeVersion                 func(context.Context) (string, error)
	// accepted runs between a detached run's acceptance and the check for a
	// cancel that arrived meanwhile. It is nil outside tests.
	accepted func()

	catalog            func() pi.ModelCatalog
	worktrees          func(ctx context.Context, dir string) ([]worktree.Entry, error)
	doctorDependencies func(*pi.DebugSink) doctor.Dependencies
	receiptPath        func() (string, error)
	inspectReceipt     func(path string) (skillinstall.Inspection, error)
	installSkill       func(ctx context.Context, receiptPath string) (skillinstall.Outcome, error)
}

func systemEnvironment() environment {
	return environment{
		signalContext: interruptContext,
		// Only the terminal ioctl tells: /dev/null is a character device
		// too and can never answer.
		isTerminal:         func() bool { return term.IsTerminal(int(os.Stdin.Fd())) },
		configPath:         config.UserPath,
		recordsDir:         runlog.Dir,
		legacyRoot:         snapshot.LegacyRoot,
		interrupted:        interruptedRuns,
		survivors:          survivingProcesses,
		supportsRuns:       background.SupportsBackgroundRuns,
		newManager:         background.NewManager,
		piExecutable:       piCommand,
		probeVersion:       probePiVersion,
		catalog:            func() pi.ModelCatalog { return pi.NewCatalog(piCommand) },
		worktrees:          worktree.List,
		doctorDependencies: doctor.DefaultDependencies,
		receiptPath:        skillinstall.UserReceiptPath,
		inspectReceipt:     skillinstall.Inspect,
		installSkill:       skillinstall.Install,
	}
}

func interruptedRuns(recordsDir string) ([]string, error) {
	return runlog.NewReader(recordsDir).Interrupted()
}

func survivingProcesses(recordsDir string) ([]runlog.RunSurvivors, error) {
	return runlog.NewReader(recordsDir).Survivors()
}

// interruptContext ends on SIGINT, the interactive Ctrl-C, on SIGTERM, which
// supervisors and harness timeouts send first, and on SIGHUP, which a closed
// terminal sends. Without the others, what a command has begun would be left
// behind. nohup starts a program with SIGHUP ignored, and it stays ignored.
func interruptContext() (context.Context, context.CancelFunc) {
	signals := []os.Signal{os.Interrupt, syscall.SIGTERM}
	if !signal.Ignored(syscall.SIGHUP) {
		signals = append(signals, syscall.SIGHUP)
	}
	handleContinue()
	return signal.NotifyContext(context.Background(), signals...)
}

// probePiVersion never exposes the child's output or stderr in its error.
func probePiVersion(parent context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(parent, versionProbeTimeout)
	defer cancel()
	return piversion.Probe(ctx, piCommand)
}
