package pi

import (
	"strings"
	"testing"
)

func TestTruncateUTF8CutsOnRuneBoundary(t *testing.T) {
	for name, test := range map[string]struct {
		in    string
		limit int
		want  int
	}{
		"under the limit": {"a short line", 4096, 12},
		"far over":        {strings.Repeat("界", 5000), 4096, 4095},
		"cut inside rune": {strings.Repeat("界", 1366), 4096, 4095},
		"cut on boundary": {strings.Repeat("界", 4), 6, 6},
	} {
		got := TruncateUTF8(test.in, test.limit)
		if len(got) != test.want || !strings.HasPrefix(test.in, got) {
			t.Errorf("%s: TruncateUTF8 kept %d bytes, want a prefix of %d", name, len(got), test.want)
		}
	}
}
