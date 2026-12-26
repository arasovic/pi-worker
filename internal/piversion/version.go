// Package piversion classifies and probes the version of the installed Pi.
package piversion

import "strings"

// VerifiedVersion is the only Pi version that pi-worker is verified with.
// tools/piversion rewrites it from the release pin.
const VerifiedVersion = "1.11.0"

// Status says how a version output relates to VerifiedVersion.
type Status string

// The values of Status.
const (
	StatusVerified   Status = "verified"
	StatusUnverified Status = "unverified"
	StatusInvalid    Status = "invalid"
)

// Classification is what can be shown about one version output.
type Classification struct {
	Status  Status
	Version string // empty for an invalid output
}

// Classify reads output as one semantic version with surrounding white space.
// A version other than VerifiedVersion is unverified, which is not an error.
func Classify(output string) Classification {
	version := strings.TrimSpace(output)
	switch {
	case !ValidSemanticVersion(version):
		return Classification{Status: StatusInvalid}
	case version == VerifiedVersion:
		return Classification{Status: StatusVerified, Version: version}
	}
	return Classification{Status: StatusUnverified, Version: version}
}

// ValidSemanticVersion reports whether version follows SemVer 2.0.0, without a
// leading "v".
func ValidSemanticVersion(version string) bool {
	rest, build, hasBuild := strings.Cut(version, "+")
	if hasBuild && !validIdentifiers(build, true) {
		return false
	}
	core, prerelease, hasPrerelease := strings.Cut(rest, "-")
	if hasPrerelease && !validIdentifiers(prerelease, false) {
		return false
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return false
	}
	for _, part := range parts {
		if !validNumber(part) {
			return false
		}
	}
	return true
}

// validIdentifiers checks dot separated identifiers. Only build metadata may
// have a number with a leading zero.
func validIdentifiers(value string, allowLeadingZero bool) bool {
	for _, identifier := range strings.Split(value, ".") {
		if identifier == "" {
			return false
		}
		digitsOnly := true
		for i := 0; i < len(identifier); i++ {
			switch c := identifier[i]; {
			case c >= '0' && c <= '9':
			case c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c == '-':
				digitsOnly = false
			default:
				return false
			}
		}
		if digitsOnly && !allowLeadingZero && !validNumber(identifier) {
			return false
		}
	}
	return true
}

// validNumber reports whether value is a number without a leading zero.
func validNumber(value string) bool {
	return value != "" && strings.Trim(value, "0123456789") == "" && (len(value) == 1 || value[0] != '0')
}
