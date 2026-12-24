package run

import (
	"errors"
	"testing"
	"time"
)

func TestLeftoverName(t *testing.T) {
	failed := errors.New("unreadable")
	for _, test := range []struct {
		exe     string
		exeErr  error
		name    string
		nameErr error
		want    string
	}{
		{exe: "/usr/bin/node", name: "MainThread", want: "node"},
		{exe: "", name: "node", want: "node"},
		{exe: "/usr/bin/other", exeErr: failed, name: "node", want: "node"},
		{exeErr: failed, name: "node", nameErr: failed, want: ""},
	} {
		if got := leftoverName(test.exe, test.exeErr, test.name, test.nameErr); got != test.want {
			t.Errorf("leftoverName(%q, %v, %q, %v) = %q, want %q", test.exe, test.exeErr, test.name, test.nameErr, got, test.want)
		}
	}
}

func TestHasRunMarkerMatchesTheWholeEntry(t *testing.T) {
	for entry, want := range map[string]bool{
		"PI_WORKER_RUN=abc":   true,
		"PI_WORKER_RUN=abcd":  false,
		"X=PI_WORKER_RUN=abc": false,
		"PI_WORKER_RUN=":      false,
	} {
		if got := hasRunMarker([]string{entry}, "abc"); got != want {
			t.Errorf("%q: marked = %v, want %v", entry, got, want)
		}
	}
}

func TestCreatedFloorAllowsCoarseCreationTimes(t *testing.T) {
	if got := createdFloor(time.UnixMilli(10_300)); got != 8_000 {
		t.Errorf("floor = %d, want 8000", got)
	}
}
