package cli

import (
	"context"
	"fmt"
	"strconv"

	"github.com/arasovic/pi-worker/internal/piversion"
	"github.com/arasovic/pi-worker/internal/run"
)

// shownEarlierRuns caps each list of earlier runs a warning names.
const shownEarlierRuns = 5

// warnBeforeStart prints every warning due before a run starts, waited for or
// not. None of them stops the run.
func (a *app) warnBeforeStart(ctx context.Context, tasks []run.Task) {
	a.warnPiVersion(ctx)
	a.warnSharedWorkspace(tasks)
	// openManager has resolved this directory once already, so it cannot fail
	// here.
	if dir, err := a.env.recordsDir(); err == nil {
		a.warnInterruptedRuns(dir)
		a.warnLeftoverProcesses(dir)
	}
}

func (a *app) warnPiVersion(ctx context.Context) {
	output, err := a.env.probeVersion(ctx)
	if err != nil {
		fmt.Fprintln(a.stderr, "pi-worker: warning: Pi version could not be verified; continuing")
		return
	}
	switch found := piversion.Classify(output); found.Status {
	case piversion.StatusVerified:
	case piversion.StatusUnverified:
		fmt.Fprintf(a.stderr, "pi-worker: warning: Pi version %s is unverified; verified version is %s; continuing\n", found.Version, piversion.VerifiedVersion)
	default:
		fmt.Fprintln(a.stderr, "pi-worker: warning: Pi version output could not be verified; continuing")
	}
}

// warnSharedWorkspace warns when several workers share the workspace and not
// every task declared its writes. A declared empty set counts as declared.
func (a *app) warnSharedWorkspace(tasks []run.Task) {
	if len(tasks) < 2 {
		return
	}
	for _, task := range tasks {
		if !task.Writes.Declared {
			fmt.Fprintf(a.stderr, "pi-worker: warning: %d workers share the writable current workspace; tasks must use disjoint files\n", len(tasks))
			return
		}
	}
}

// warnInterruptedRuns names the records of earlier runs that were interrupted.
// A failed scan is itself a warning, and what it did find is still printed.
func (a *app) warnInterruptedRuns(dir string) {
	paths, err := a.env.interrupted(dir)
	if err != nil {
		fmt.Fprintf(a.stderr, "pi-worker: warning: interrupted-run check unavailable: %v\n", err)
	}
	for _, path := range paths[:min(len(paths), shownEarlierRuns)] {
		fmt.Fprintf(a.stderr, "pi-worker: warning: an earlier run was interrupted: %s\n", path)
	}
	if more := len(paths) - shownEarlierRuns; more > 0 {
		fmt.Fprintf(a.stderr, "pi-worker: warning: %d more interrupted runs in %s\n", more, dir)
	}
}

// warnLeftoverProcesses names earlier settled runs whose processes may still be
// running. The scan cannot prove the link, so the line says "may". It repeats
// on every run while a process lives; pi-worker never kills it.
func (a *app) warnLeftoverProcesses(dir string) {
	leftovers, err := a.env.leftovers(dir)
	if err != nil {
		fmt.Fprintf(a.stderr, "pi-worker: warning: leftover-process check unavailable: %v\n", err)
	}
	found := 0
	for _, leftover := range leftovers {
		if len(leftover.PIDs) == 0 {
			continue
		}
		if found++; found <= shownEarlierRuns {
			fmt.Fprintf(a.stderr, "pi-worker: warning: an earlier run may have left processes running: %s (pids %s)\n", leftover.Path, pidList(leftover.PIDs))
		}
	}
	if more := found - shownEarlierRuns; more > 0 {
		fmt.Fprintf(a.stderr, "pi-worker: warning: %d more runs may have left processes running in %s\n", more, dir)
	}
}

func pidList(pids []int) string {
	names := make([]string, len(pids))
	for i, pid := range pids {
		names[i] = strconv.Itoa(pid)
	}
	return joinCapped(names, shownProcesses)
}
