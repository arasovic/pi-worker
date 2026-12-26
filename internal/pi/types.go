package pi

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Status is how one worker ended.
type Status string

const (
	StatusCompleted   Status = "completed"
	StatusFailed      Status = "failed"
	StatusTimedOut    Status = "timed-out"
	StatusCancelled   Status = "cancelled"
	StatusUnavailable Status = "unavailable"
	StatusError       Status = "error"
)

// Worker runs one foreground worker through Pi JSONL RPC.
type Worker interface {
	Run(context.Context, WorkerRequest) WorkerResult
}

// WorkerRequest describes one foreground worker invocation.
type WorkerRequest struct {
	Model         string
	ThinkingLevel ThinkingLevel
	Prompt        string
	Workspace     string
	// WorkerID labels debug lines and observer calls. Zero means worker 1 on
	// debug lines. It never appears in results.
	WorkerID int
	// Debug is the lifecycle sink. Nil disables debug logging.
	Debug *DebugSink
	// TranscriptDir, when set, is an existing private directory the caller
	// owns. Pi keeps its session there and the worker never removes it.
	TranscriptDir string
	// OnProcessStart, when set, is called right after each pi process starts.
	OnProcessStart ProcessObserver
	// OnActivity, when set, is told what the worker is doing while it runs.
	OnActivity ActivityObserver
}

// Validate refuses a request that no pi process should be launched for.
func (r WorkerRequest) Validate() error {
	if r.Model == "" {
		return errors.New("model is required")
	}
	if _, ok := ParseThinkingLevel(string(r.ThinkingLevel)); r.ThinkingLevel != "" && !ok {
		return fmt.Errorf("invalid thinking level %q", r.ThinkingLevel)
	}
	if r.Prompt == "" {
		return errors.New("prompt is required")
	}
	if r.Workspace == "" {
		return errors.New("workspace is required")
	}
	if _, _, ok := SplitModelSelector(r.Model); !ok {
		return fmt.Errorf("invalid model selector %q: expected provider/model", r.Model)
	}
	return nil
}

// ProcessObserver is told the pid of a process a worker launched. The pid is
// only knowable while the run is in flight.
type ProcessObserver func(workerID int, pid int)

// Activity is what a worker's pi process was last seen doing.
type Activity struct {
	LastEventAt time.Time `json:"lastEventAt"`
	// LastTool is a built-in tool name or "unknown", never text from Pi.
	LastTool string `json:"lastTool,omitempty"`
	// ToolCalls counts the calls Pi has announced. Pi also announces a call that
	// it then does not run.
	ToolCalls int `json:"toolCalls"`
}

// ActivityObserver receives activity reports. Reporting never fails a run.
type ActivityObserver func(workerID int, activity Activity)

// DataFile records one file carried into a prompt as material. The worker
// only ever sees the composed prompt, so the run layer fills this in.
type DataFile struct {
	Path   string `json:"path"`
	Bytes  int    `json:"byteCount"`
	SHA256 string `json:"sha256"`
}

// WorkerResult is the concise result of one worker invocation.
type WorkerResult struct {
	Model                  string        `json:"model"`
	RequestedThinkingLevel ThinkingLevel `json:"requestedThinkingLevel,omitempty"`
	ThinkingLevel          ThinkingLevel `json:"thinkingLevel,omitempty"`
	ThinkingFallback       bool          `json:"thinkingFallback,omitempty"`
	Warning                string        `json:"warning,omitempty"`
	Explanation            string        `json:"explanation,omitempty"`
	// PartialExplanation is the latest streamed text of a run that ended
	// without a final answer, at most maxFrameBytes of UTF-8. It is never set
	// together with Explanation.
	PartialExplanation string `json:"partialExplanation,omitempty"`
	Status             Status `json:"status"`
	Error              string `json:"error,omitempty"`
	// ContinuationAttempts counts the prompts sent after a turn settled
	// without a final answer.
	ContinuationAttempts int `json:"continuationAttempts,omitempty"`
	// DataFiles and the four timeline fields below are filled in by the run
	// layer, never by the worker. StartedAt stays absent for a worker that
	// never began.
	DataFiles        []DataFile `json:"data,omitempty"`
	AcceptedAt       *time.Time `json:"acceptedAt,omitempty"`
	StartedAt        *time.Time `json:"startedAt,omitempty"`
	FinishedAt       *time.Time `json:"finishedAt,omitempty"`
	ExecutionTimeout string     `json:"executionTimeout,omitempty"`
	// Usage is the sum of what Pi reported for assistant messages. Nil means
	// nothing was reported, which is different from a free run.
	Usage *Usage `json:"usage,omitempty"`
	// CacheWarmUsage is Pi's own figure for its cache-warm requests. It is not
	// included in Usage.
	CacheWarmUsage *Usage `json:"cacheWarmUsage,omitempty"`
	// Transcript is the session file Pi wrote into TranscriptDir, if it did.
	Transcript string `json:"transcript,omitempty"`
}
