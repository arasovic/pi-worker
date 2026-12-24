package run

import (
	"errors"
	"reflect"
	"testing"
	"time"
)

// procargs builds a kern.procargs2 buffer for the path "/bin/x".
func procargs(argc byte, strings ...string) []byte {
	buf := append([]byte{argc, 0, 0, 0}, "/bin/x\x00\x00"...)
	for _, s := range strings {
		buf = append(append(buf, s...), 0)
	}
	return buf
}

func TestProcargsEnvironment(t *testing.T) {
	for _, test := range []struct {
		name string
		buf  []byte
		want []string
	}{
		{"arguments are not environment", procargs(2, "x", "PI_WORKER_RUN=abc", "A=1", "B=2", "", ""), []string{"A=1", "B=2"}},
		{"empty argument", procargs(3, "x", "", "PI_WORKER_RUN=abc", "A=1", ""), []string{"A=1"}},
		{"empty argv[0]", procargs(2, "", "x", "CHILD=1", "PI_WORKER_RUN=real", ""), []string{"CHILD=1", "PI_WORKER_RUN=real"}},
		{"nothing", nil, nil},
		{"two bytes", []byte{1, 0}, nil},
		{"fewer arguments than argc", procargs(5, "x", "y"), nil},
		{"ends inside the padding", []byte("\x01\x00\x00\x00/bin/x\x00"), nil},
		{"padding is not NUL", []byte("\x01\x00\x00\x00/bin/x\x00y\x00A=1\x00\x00"), nil},
	} {
		if got := procargsEnvironment(test.buf); !reflect.DeepEqual(got, test.want) {
			t.Errorf("%s: environment = %q, want %q", test.name, got, test.want)
		}
	}
}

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
