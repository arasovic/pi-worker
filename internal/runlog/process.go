package runlog

// liveProcesses is the private dependency-injection seam for the
// process-table sweep. Tests replace it with a scripted table so the
// records they write stay hermetic; the production value consults the
// real process table once per call. Leftovers only ever calls it after
// a settled candidate exists — the sweep is lazy.
var liveProcesses = defaultLiveProcesses

// liveProcess is one entry in the process-table snapshot. An unreadable
// entry carries only its pid; its other fields are not evidence.
type liveProcess struct {
	pid        int
	pgid       int
	createTime int64
	unreadable bool
}
