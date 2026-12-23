package run

import (
	"fmt"
	"os"
	"testing"
)

// TestMain checks that every test that runs a controller restores the run
// marker with t.Setenv, so none leaks PI_WORKER_RUN into later tests.
func TestMain(m *testing.M) {
	original, wasSet := os.LookupEnv(RunMarkerEnv)

	code := m.Run()

	current, isSet := os.LookupEnv(RunMarkerEnv)
	if code == 0 && (wasSet != isSet || original != current) {
		fmt.Fprintln(os.Stderr, `a test left PI_WORKER_RUN changed; call t.Setenv(RunMarkerEnv, "") in any test that runs a controller`)
		os.Exit(1)
	}
	os.Exit(code)
}
