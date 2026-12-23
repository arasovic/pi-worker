package piversion

import "testing"

func TestClassify(t *testing.T) {
	verified := Classification{Status: StatusVerified, Version: VerifiedVersion}
	invalid := Classification{Status: StatusInvalid}
	tests := []struct {
		name, output string
		want         Classification
	}{
		{"verified", VerifiedVersion + "\n", verified},
		{"outer white space", "\t" + VerifiedVersion + " \n", verified},
		{"another release", "0.99.0", Classification{Status: StatusUnverified, Version: "0.99.0"}},
		{"prerelease with build", "1.2.3-alpha.1+build.5", Classification{Status: StatusUnverified, Version: "1.2.3-alpha.1+build.5"}},
		{"empty", "", invalid},
		{"text before", "pi 0.84.1", invalid},
		{"text after", "0.84.1\nextra", invalid},
		{"missing patch", "1.2", invalid},
		{"leading zero", "01.2.3", invalid},
		{"empty prerelease identifier", "1.2.3-alpha..1", invalid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Classify(tt.output); got != tt.want {
				t.Errorf("Classify(%q) = %+v, want %+v", tt.output, got, tt.want)
			}
		})
	}
}
