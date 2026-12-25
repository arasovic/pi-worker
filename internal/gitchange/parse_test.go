package gitchange

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseNumstat(t *testing.T) {
	t.Parallel()
	got, err := parseNumstatTracked("1\t2\ta b\x00-\t-\tbin\x003\t0\ttab\there\x00")
	want := []FileChange{{Path: "a b", Added: 1, Deleted: 2}, {Path: "bin", Binary: true}, {Path: "tab\there", Added: 3}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("tracked = %+v, %v, want %+v", got, err, want)
	}
	for _, record := range []string{"1", "1\t2", "x\t1\ta", "1\tx\ta", "-\t1\ta", "1\t1\t"} {
		if got, err := parseNumstatTracked(record + "\x00"); err == nil {
			t.Errorf("tracked %q = %+v, want an error", record, got)
		}
	}

	one, err := parseNumstatNoIndex("4\t0\t\x00/dev/null\x00new\x00")
	if err != nil || one != (FileChange{Path: "new", Added: 4}) {
		t.Errorf("no-index = %+v, %v, want new +4", one, err)
	}
	for _, out := range []string{"", "1\t0\t\x00", "\x00/dev/null\x00new\x00", "x\t0\t\x00a\x00b\x00", "1\t0\tpath\x00a\x00b\x00", "1\t0\t\x00/dev/null\x00\x00"} {
		if got, err := parseNumstatNoIndex(out); err == nil {
			t.Errorf("no-index %q = %+v, want an error", out, got)
		}
	}
}

func TestParseRaw(t *testing.T) {
	t.Parallel()
	const counts = "0\t1\ta b\x001\t0\t:c\x00"
	got, rest, err := parseRaw(":100644 000000 1f 00 D\x00a b\x00:000000 160000 00 2e A\x00:c\x00" + counts)
	want := []rawChange{{"a b", entryFile, entryNone}, {":c", entryNone, entrySubmodule}}
	if err != nil || !reflect.DeepEqual(got, want) || rest != counts {
		t.Errorf("raw = %+v, %q, %v, want %+v and the counts", got, rest, err, want)
	}
	for _, out := range []string{":100644\x00a\x00", ":100644 000000 1f 00 D\x00"} {
		if got, _, err := parseRaw(out); err == nil {
			t.Errorf("raw %q = %+v, want an error", out, got)
		}
	}
}

func TestParseOthers(t *testing.T) {
	t.Parallel()
	got := parseOthers(" M a\x00R  b\x00c d\x00?? e f\x00!! g\x00!! h/\x00")
	if want := []string{"e f", "g"}; !reflect.DeepEqual(got, want) {
		t.Errorf("others = %q, want %q", got, want)
	}
}

func TestParseIndexMarkers(t *testing.T) {
	t.Parallel()
	for out, want := range map[string]string{
		"H a\x00M b\x00":          "",
		"H a\x00S b c\x00S d\x00": `"b c" is marked skip-worktree`,
		"s a\x00":                 `"a" is marked skip-worktree`,
		"h a\x00":                 `"a" is marked assume-unchanged`,
		"z a\x00":                 `"a" is marked assume-unchanged`,
	} {
		if got, err := parseIndexMarkers(out); err != nil || got != want {
			t.Errorf("markers %q = %q, %v, want %q", out, got, err, want)
		}
	}
	for _, out := range []string{"H\x00", "H \x00", "Hxa\x00"} {
		if _, err := parseIndexMarkers(out); err == nil {
			t.Errorf("markers %q: no error", out)
		}
	}
}

// A scanner would stop at 64 KiB and drop every stash entry after it.
func TestNonEmptyLinesKeepsALongLine(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 70000)
	if got := nonEmptyLines(long + "\n\nshort\n"); !reflect.DeepEqual(got, []string{long, "short"}) {
		t.Errorf("got %d lines, want the long one and short", len(got))
	}
}
