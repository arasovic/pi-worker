package pi

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// toolAllowlist is the coding worker's tool set, per docs/pi-cli-surface.md.
const toolAllowlist = "read,grep,find,ls,edit,write,bash"

// catalogToolAllowlist is read-only, so a catalog query cannot edit or execute.
const catalogToolAllowlist = "read,grep,find,ls"

// defaultCloseGrace is how long Close waits for the child to exit on stdin EOF
// before killing it.
const defaultCloseGrace = 5 * time.Second

// piProcess is one host pi process in RPC mode, with its own session directory.
// It inherits the host environment as it is, so credentials never reach argv.
//
// Cancellation and a forced Close kill the child and end the descendants whose
// lineage can be verified (macOS and Linux). That is best-effort cleanup and no
// sandbox. A descendant can escape by reparenting first, by starting during the
// sweep, or when pi is reaped before cleanup begins.
type piProcess struct {
	executable string
	workspace  string
	sessionDir string
	// keepSessionDir marks a transcript directory the caller owns. Close leaves
	// it and the session in place.
	keepSessionDir bool
	name           string
	tools          string
	closeGrace     time.Duration // zero means defaultCloseGrace

	// startedChild is set once, by a successful Start.
	startedChild

	started bool
	reaped  bool
	waitCh  chan struct{}
	waitErr error
	// stopCancelWatch stops the context watcher once the child is reaped.
	stopCancelWatch func() bool

	mu     sync.Mutex
	closed bool
}

// processName is the per-worker --name, unique because the session directory is.
func processName(sessionDir string) string {
	return "pi-worker-" + strings.TrimPrefix(filepath.Base(sessionDir), "pi-worker-v0-")
}

// newWorkerProcess prepares a worker process with a temporary session directory. The
// executable is resolved by Start.
func newWorkerProcess(executable, workspace string) (*piProcess, error) {
	return newProcess(executable, workspace, toolAllowlist)
}

// newTranscriptProcess prepares a worker process that keeps its Pi session in
// transcriptDir, an existing private directory the caller owns. Its name is
// <runId>-worker-<n> in a run directory.
func newTranscriptProcess(executable, workspace, transcriptDir string) *piProcess {
	return &piProcess{
		executable:     executable,
		workspace:      workspace,
		sessionDir:     transcriptDir,
		keepSessionDir: true,
		name:           "pi-worker-" + filepath.Base(filepath.Dir(transcriptDir)) + "-" + filepath.Base(transcriptDir),
		tools:          toolAllowlist,
	}
}

// newCatalogProcess prepares a process that can only read.
func newCatalogProcess(executable, workspace string) (*piProcess, error) {
	return newProcess(executable, workspace, catalogToolAllowlist)
}

func newProcess(executable, workspace, tools string) (*piProcess, error) {
	sessionDir, err := os.MkdirTemp("", "pi-worker-v0-*")
	if err != nil {
		return nil, fmt.Errorf("create session directory: %w", err)
	}
	return &piProcess{
		executable: executable,
		workspace:  workspace,
		sessionDir: sessionDir,
		name:       processName(sessionDir),
		tools:      tools,
	}, nil
}

// Running reports whether the child has started and has not been reaped.
func (p *piProcess) Running() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.started && !p.reaped
}

// Pid is the process id while Running, and 0 otherwise, because after the reap
// the number may belong to someone else. The child leads its own process group
// on Unix, so it is the group id too.
func (p *piProcess) Pid() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.started || p.reaped {
		return 0
	}
	return p.cmd.Process.Pid
}

// argv is the launch from docs/pi-cli-surface.md.
func (p *piProcess) argv() []string {
	return []string{
		p.executable,
		"--mode", "rpc",
		"--session-dir", p.sessionDir,
		"--name", p.name,
		"--no-context-files",
		"--no-extensions",
		"--no-skills",
		"--no-prompt-templates",
		"--no-themes",
		"--no-approve",
		"--tools", p.tools,
	}
}

// Start launches the child in the workspace inside the lifecycle boundary. When
// ctx ends, the child's tree is killed. An ended ctx starts nothing.
func (p *piProcess) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if p.started {
		return fmt.Errorf("process already started")
	}
	child, err := p.spawn()
	if err != nil {
		return err
	}
	p.mu.Lock()
	p.startedChild = child
	p.started = true
	p.waitCh = make(chan struct{})
	p.mu.Unlock()
	p.watch(ctx)
	return nil
}

// startedChild is a running child and the caller's ends of its pipes.
type startedChild struct {
	cmd    *exec.Cmd
	tree   *childTree
	stdin  io.WriteCloser
	stdout io.ReadCloser
}

// spawn starts the child. On failure it leaves no child and no pipe behind.
func (p *piProcess) spawn() (_ startedChild, failed error) {
	var none startedChild
	// Once isolateChild has set SysProcAttr, Go reports a missing cmd.Dir as a
	// missing program.
	if _, err := os.Stat(p.workspace); err != nil {
		return none, err
	}
	argv := p.argv()
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = p.workspace
	// cmd.Env stays nil, so the child inherits the host environment without the
	// worker reading it. cmd.Stderr stays nil, which connects fd 2 to the null
	// device. A writer there would add a pipe that descendants could hold open.
	isolateChild(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return none, fmt.Errorf("create stdin pipe: %w", err)
	}
	defer func() {
		if failed != nil {
			_ = stdin.Close()
		}
	}()
	// The stdout pipe is made by hand. cmd.Wait closes a StdoutPipe as soon as
	// the child exits, which can cut off its last bytes.
	stdout, childStdout, err := os.Pipe()
	if err != nil {
		return none, fmt.Errorf("create stdout pipe: %w", err)
	}
	defer func() {
		if failed != nil {
			_ = stdout.Close()
		}
	}()
	cmd.Stdout = childStdout
	err = cmd.Start()
	// The reader only sees EOF once the parent's write end is closed too.
	_ = childStdout.Close()
	if err != nil {
		return none, err
	}
	tree, err := newChildTree(cmd.Process)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return none, fmt.Errorf("process containment assignment: %w", err)
	}
	return startedChild{cmd: cmd, tree: tree, stdin: stdin, stdout: stdout}, nil
}

// watch reaps the child in the background and kills its tree if ctx ends first.
// waitCh closes only after a kill that started has finished.
func (p *piProcess) watch(ctx context.Context) {
	killed := make(chan struct{})
	p.stopCancelWatch = context.AfterFunc(ctx, func() {
		defer close(killed)
		p.killTree()
	})
	go func() {
		p.waitErr = p.cmd.Wait()
		p.mu.Lock()
		p.reaped = true
		p.mu.Unlock()
		if !p.stopCancelWatch() {
			<-killed
		}
		close(p.waitCh)
	}()
}

// Wait blocks until the child has been reaped. It returns at once for a process
// that never started.
func (p *piProcess) Wait() error {
	p.mu.Lock()
	started := p.started
	p.mu.Unlock()
	if !started {
		return nil
	}
	<-p.waitCh
	return p.waitErr
}

// killTree kills the child and ends its verified descendants. It does nothing
// once the child is reaped.
func (p *piProcess) killTree() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started && !p.reaped {
		_ = p.tree.kill()
	}
}

// markReady is called when pi has answered and got no prompt yet. Only what the
// child starts from now on is a command.
func (p *piProcess) markReady() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.started && !p.reaped {
		p.tree.claimOwn()
	}
}

// endCommands ends the commands of pi and leaves pi running. Pi kills a running
// command on an abort and on the end of stdin, and a killed command cannot clean
// up, so this comes before either.
func (p *piProcess) endCommands() {
	p.mu.Lock()
	var commands []ProcessIdentity
	if p.started && !p.reaped {
		commands = p.tree.commands()
	}
	p.mu.Unlock()
	endIdentified(commands)
}

// Close ends the child and removes a temporary session directory. It is
// idempotent and safe after a failed Start.
func (p *piProcess) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	started := p.started
	p.mu.Unlock()

	if started {
		p.reap()
	}
	if p.keepSessionDir {
		return nil
	}
	return os.RemoveAll(p.sessionDir)
}

// reap ends the commands of the child, asks the child to exit, and kills its
// tree after the grace period.
func (p *piProcess) reap() {
	p.endCommands()
	_ = p.stdin.Close()
	select {
	case <-p.waitCh:
	case <-time.After(cmp.Or(p.closeGrace, defaultCloseGrace)):
		p.killTree()
		<-p.waitCh
	}
	// stdout is closed only after the reap, so that no final bytes are lost.
	_ = p.stdout.Close()
}
