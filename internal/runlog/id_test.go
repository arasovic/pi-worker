package runlog

import (
	"os"
	"strconv"
	"testing"
	"time"
)

func TestRunIDIsTheUTCTimeAndThePID(t *testing.T) {
	startedAt := time.Date(2026, 8, 30, 7, 15, 30, 0, time.FixedZone("UTC+3", 3*60*60))
	if got, want := RunID(startedAt), "20260830T041530Z-"+strconv.Itoa(os.Getpid()); got != want {
		t.Fatalf("RunID = %q, want %q", got, want)
	}
}

func TestParseRunIDReadsTheTime(t *testing.T) {
	for id, want := range map[string]time.Time{
		"20260830T041530Z-12345":   time.Date(2026, 8, 30, 4, 15, 30, 0, time.UTC),
		"19700101T000000Z-1":       time.Unix(0, 0).UTC(),
		"20991231T235959Z-9999999": time.Date(2099, 12, 31, 23, 59, 59, 0, time.UTC),
		"20240229T120000Z-1":       time.Date(2024, 2, 29, 12, 0, 0, 0, time.UTC),
		"20000229T120000Z-1":       time.Date(2000, 2, 29, 12, 0, 0, 0, time.UTC),
	} {
		if got, err := ParseRunID(id); err != nil || !got.Equal(want) {
			t.Errorf("ParseRunID(%q) = %v, %v, want %v", id, got, err, want)
		}
	}
}

func TestParseRunIDRefusesOtherShapes(t *testing.T) {
	for _, id := range []string{
		"", "20260830T04153", "20260830T041530", "bad-id",
		// The separator.
		"20260830T041530Z12345", "20260830T041530Z.12345", "20260830T041530.Z-12345", "20260830T041530Z+12345",
		// The pid.
		"20260830T041530Z-", "20260830T041530Z--12345", "20260830T041530Z-+12345", "20260830T041530Z- 123",
		"20260830T041530Z-12.34", "20260830T041530Z-12/345", "20260830T041530Z-abc", "20260830T041530Z-12345abc",
		"20260830T041530Z-0", "20260830T041530Z-01234", "20260830T041530Z-9999999999999999999999999999",
		// Paths.
		"2026/08/30T041530Z-12345", `2026\08\30T041530Z-12345`, "..hidden-12345",
		// Times that do not exist.
		"00000000T000000Z-1", "00001300T000000Z-1", "00000100T000000Z-1", "00000132T000000Z-1",
		"00000101T240000Z-1", "00000101T006000Z-1", "00000101T000060Z-1", "00000230T000000Z-1",
		"00000431T000000Z-1", "00000931T000000Z-1", "19000229T120000Z-1", "20230229T120000Z-1",
	} {
		if got, err := ParseRunID(id); err == nil {
			t.Errorf("ParseRunID(%q) = %v, want an error", id, got)
		}
	}
}

func TestValidateRunIDComparesTheSecond(t *testing.T) {
	at := time.Date(2026, 8, 30, 4, 15, 30, 0, time.UTC)
	const id = "20260830T041530Z-1"
	for _, tt := range []struct {
		name  string
		id    string
		at    time.Time
		match bool
	}{
		{"same", id, at, true},
		{"same instant in another zone", id, at.In(time.FixedZone("UTC+3", 3*60*60)), true},
		{"later in the second", id, at.Add(999 * time.Millisecond), true},
		{"just before the second", id, at.Add(-999 * time.Microsecond), false},
		{"a second later", id, at.Add(time.Second), false},
		{"a minute later", id, at.Add(time.Minute), false},
		{"malformed id", "bad-id", at, false},
	} {
		if err := ValidateRunID(tt.id, tt.at); (err == nil) != tt.match {
			t.Errorf("%s: ValidateRunID(%q, %v) = %v, want match %v", tt.name, tt.id, tt.at, err, tt.match)
		}
	}
}
