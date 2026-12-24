package runlog

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"
)

const runIDTimestampFormat = "20060102T150405Z" // 16 bytes

// RunID returns the id of a run of this process that started at startedAt. It is
// made of the UTC time and the process id, which separates runs of one second.
// The id names the run directory.
func RunID(startedAt time.Time) string {
	return startedAt.UTC().Format(runIDTimestampFormat) + "-" + strconv.Itoa(os.Getpid())
}

// ParseRunID returns the time in a run id. It accepts exactly the shape RunID
// makes, YYYYMMDDTHHMMSSZ-<pid>, with a real calendar time and a positive pid
// written without a sign or a leading zero.
func ParseRunID(runID string) (time.Time, error) {
	const prefixLen = len(runIDTimestampFormat)

	if len(runID) < prefixLen+2 {
		return time.Time{}, errors.New("runId: too short")
	}

	tsPart := runID[:prefixLen]
	if runID[prefixLen] != '-' {
		return time.Time{}, fmt.Errorf("runId: expected hyphen at position %d, got %q", prefixLen, runID[prefixLen])
	}
	pidPart := runID[prefixLen+1:]

	t, err := time.Parse(runIDTimestampFormat, tsPart)
	if err != nil {
		return time.Time{}, fmt.Errorf("runId: timestamp %q invalid: %w", tsPart, err)
	}

	pid, err := strconv.Atoi(pidPart)
	if err != nil {
		return time.Time{}, fmt.Errorf("runId: pid %q is not a valid integer: %v", pidPart, err)
	}
	if pid <= 0 {
		return time.Time{}, fmt.Errorf("runId: pid %d is not positive", pid)
	}
	if strconv.Itoa(pid) != pidPart {
		return time.Time{}, fmt.Errorf("runId: pid %q does not round-trip", pidPart)
	}

	return t, nil
}

// ValidateRunID reports whether runID parses and carries the time startedAt, to
// the second, in UTC.
func ValidateRunID(runID string, startedAt time.Time) error {
	parsed, err := ParseRunID(runID)
	if err != nil {
		return err
	}
	want := startedAt.UTC().Truncate(time.Second).Format(runIDTimestampFormat)
	got := parsed.Format(runIDTimestampFormat)
	if got != want {
		return fmt.Errorf("runId: prefix %q does not match startedAt %q", got, want)
	}
	return nil
}
