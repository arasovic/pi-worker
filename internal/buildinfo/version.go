// Package buildinfo holds what the release build writes into the binary.
package buildinfo

import "fmt"

// The release build sets these three with -ldflags -X, so their names are part
// of its command line.
var (
	Version   = "dev"
	Commit    = "unknown"
	BuildDate = "unknown"
)

// Info is the build information of the running binary.
type Info struct {
	Version   string
	Commit    string
	BuildDate string
}

// Current returns the information of this binary.
func Current() Info {
	return Info{
		Version:   Version,
		Commit:    Commit,
		BuildDate: BuildDate,
	}
}

// String is the version, with the commit and build date of a release build.
func (info Info) String() string {
	if info.Version == "dev" || info.Commit == "unknown" || info.BuildDate == "unknown" {
		return info.Version
	}
	return fmt.Sprintf("%s (commit %s, built %s)", info.Version, info.Commit, info.BuildDate)
}
