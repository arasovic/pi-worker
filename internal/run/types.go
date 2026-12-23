package run

import (
	"github.com/arasovic/pi-worker/internal/contracts"
	"github.com/arasovic/pi-worker/internal/gitchange"
	"github.com/arasovic/pi-worker/internal/pi"
)

// MaxTasks is the absolute cap on accepted tasks per run.
const MaxTasks = 3

// WriteDeclaration is what one task says it will write. Declared false says
// nothing, and Declared true with no Paths says the task writes nothing, so do
// not test len(Paths) to tell whether a task declared.
type WriteDeclaration struct {
	Declared bool
	Paths    []string // relative to the workspace
}

// DataDeclaration names the files one task carries into its prompt. A declared
// entry has at least one path.
type DataDeclaration struct {
	Declared bool
	Paths    []string
}

// Task is one accepted unit of work. Model and ThinkingLevel are already the
// effective values.
type Task struct {
	Prompt        string
	Model         string
	ThinkingLevel pi.ThinkingLevel
	Writes        WriteDeclaration
	// Data is read by the caller. The controller reads no files.
	Data []DataFile
}

// DataFile is one file carried into a prompt, with the path that labels it and
// the content that was read.
type DataFile struct {
	Path    string
	Content []byte
}

// Request describes one run.
type Request struct {
	Tasks     []Task
	Workspace string
	// Verify is the argv of the command that checks a completed run. Empty
	// disables verification.
	Verify []string
	// Debug, OnProcessStart and OnActivity are handed to every worker. Nil
	// disables each.
	Debug          *pi.DebugSink
	OnProcessStart pi.ProcessObserver
	OnActivity     pi.ActivityObserver
}

// Worktree is the private checkout of a --worktree run.
type Worktree struct {
	Path   string `json:"path"`
	Branch string `json:"branch"`
}

// Result is the outcome of one run. Workers are in task order.
type Result struct {
	SchemaVersion int                 `json:"schemaVersion"`
	Status        contracts.RunStatus `json:"status"`
	// Outcome words the exit code. The supervisor fills it, and it is never
	// omitted because an absent value must not read as success.
	Outcome      contracts.Outcome `json:"outcome"`
	Workers      []pi.WorkerResult `json:"workers"`
	Verification *Verification     `json:"verification,omitempty"`
	// Git is set only when the run moved HEAD, the branch or the stash list.
	Git *gitchange.StateChange `json:"git,omitempty"`
	// Changes lists what the run changed, or states why it could not be
	// measured. Run always sets it.
	Changes *gitchange.Changes `json:"changes,omitempty"`
	// Writes is set exactly when the tasks declared their writes, so that a
	// declared run cannot look checked by saying nothing.
	Writes *gitchange.WriteCheck `json:"writes,omitempty"`
	// LeftoverProcesses still carried the run marker when the run ended. An
	// empty list does not prove that nothing was left behind.
	LeftoverProcesses []LeftoverProcess `json:"leftoverProcesses,omitempty"`
	// Worktree is filled by the supervisor after Run returns.
	Worktree *Worktree `json:"worktree,omitempty"`
}
