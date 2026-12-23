package pi

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// report gathers what one run measured and has to say, and puts it on whatever
// result the run ends with. A failed run still reports its spend and the text
// it produced.
type report struct {
	model         string
	transcriptDir string

	// The accumulators observe the event stream of every client of the run, on
	// the goroutine driving it.
	usage      usageAccumulator
	cacheWarm  cacheWarmAccumulator
	transcript transcriptAccumulator
	activity   activityAccumulator

	thinking       thinkingOutcome
	sessionFile    string
	startupWarning string
	wrapUpWarning  string
	continuations  int
}

func newReport(req WorkerRequest) *report {
	return &report{
		model:         req.Model,
		transcriptDir: req.TranscriptDir,
		activity:      activityAccumulator{workerID: req.WorkerID, observe: req.OnActivity, now: time.Now},
		thinking:      thinkingOutcome{requested: req.ThinkingLevel},
	}
}

func (r *report) events() eventHandlers {
	return eventHandlers{&r.usage, &r.transcript, &r.cacheWarm, &r.activity}
}

// complete fills in everything the run knows beyond how it ended.
func (r *report) complete(result WorkerResult) WorkerResult {
	result.Model = r.model
	result.RequestedThinkingLevel = r.thinking.requested
	result.ThinkingLevel = r.thinking.effective
	result.ThinkingFallback = r.thinking.fallback
	result.Warning = r.warning(result.Status)
	result.ContinuationAttempts = r.continuations
	result.Usage = r.usage.snapshot()
	result.CacheWarmUsage = r.cacheWarm.snapshot()
	result.Transcript = keptTranscript(r.transcriptDir, r.sessionFile)
	if result.Explanation == "" {
		result.PartialExplanation = r.transcript.snapshot()
	}
	return result
}

// warning joins, in the order they happened, what the run has to warn about.
func (r *report) warning(status Status) string {
	continuation := ""
	switch {
	case r.continuations == 0:
	case status == StatusCompleted:
		continuation = continuationSucceededWarning(r.continuations)
	default:
		continuation = continuationFailedWarning(r.continuations)
	}
	warnings := []string{r.startupWarning, r.thinking.warning, r.wrapUpWarning, continuation}
	warnings = slices.DeleteFunc(warnings, func(warning string) bool { return warning == "" })
	return strings.Join(warnings, "; ")
}

func (r *report) logThinking(debug *WorkerScope) {
	fields := []string{"thinking-effective=" + string(r.thinking.effective)}
	if r.thinking.fallback {
		fields = append(fields, "thinking-fallback=true")
	}
	debug.Log(debugThinking, fields...)
}

// keptTranscript returns sessionFile when it is a regular file directly inside
// dir, and "" otherwise, so a path pi reports from elsewhere is never echoed.
// Pi creates the file with the first message, so it can be missing.
func keptTranscript(dir, sessionFile string) string {
	if dir == "" || sessionFile == "" || filepath.Clean(sessionFile) != sessionFile || filepath.Dir(sessionFile) != dir {
		return ""
	}
	if info, err := os.Lstat(sessionFile); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return sessionFile
}

func startupRetryWarning(attempt int, priorFailure Status) string {
	if attempt <= 1 || priorFailure == "" {
		return ""
	}
	return fmt.Sprintf("startup succeeded on attempt %d/%d after %s startup failure", attempt, startupAttempts, priorFailure)
}

func continuationSucceededWarning(attempt int) string {
	return fmt.Sprintf("continuation succeeded on attempt %d/%d after a turn that ended without a final answer", attempt, maxContinuationAttempts)
}

func continuationFailedWarning(attempt int) string {
	return fmt.Sprintf("continuation attempt %d/%d after a turn that ended without a final answer; the run still ended without a final answer", attempt, maxContinuationAttempts)
}
