package buildinfo

import "testing"

func TestCurrent(t *testing.T) {
	if got, want := Current(), (Info{"dev", "unknown", "unknown"}); got != want {
		t.Errorf("Current() of a source build = %+v, want %+v", got, want)
	}
	version, commit, date := Version, Commit, BuildDate
	t.Cleanup(func() { Version, Commit, BuildDate = version, commit, date })
	Version, Commit, BuildDate = "v0.1.0", "abc123", "2026-08-11T00:00:00Z"
	if got, want := Current(), (Info{"v0.1.0", "abc123", "2026-08-11T00:00:00Z"}); got != want {
		t.Errorf("Current() = %+v, want %+v", got, want)
	}
}

func TestInfoString(t *testing.T) {
	for _, test := range []struct {
		info Info
		want string
	}{
		{Info{"v0.1.0", "abc123", "2026-08-11"}, "v0.1.0 (commit abc123, built 2026-08-11)"},
		{Info{"dev", "abc123", "2026-08-11"}, "dev"},
		{Info{"v0.1.0", "unknown", "2026-08-11"}, "v0.1.0"},
		{Info{"v0.1.0", "abc123", "unknown"}, "v0.1.0"},
	} {
		if got := test.info.String(); got != test.want {
			t.Errorf("%#v.String() = %q, want %q", test.info, got, test.want)
		}
	}
}
