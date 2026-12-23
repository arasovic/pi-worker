package livepi

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/arasovic/pi-worker/internal/piversion"
)

func TestDecide(t *testing.T) {
	tests := []struct {
		name, model, version string
		lookupErr, probeErr  error
		reason               []string // empty when the host is ready
	}{
		{name: "ready", model: "some-model", version: piversion.VerifiedVersion + "\n"},
		{name: "no model", version: piversion.VerifiedVersion, reason: []string{"no model", ModelEnvVar}},
		{name: "no pi", model: "some-model", lookupErr: errors.New("not found"), reason: []string{"no pi executable", "not found"}},
		{name: "probe fails", model: "some-model", probeErr: errors.New("exit status 1"), reason: []string{"probe failed", "exit status 1"}},
		{name: "another version", model: "some-model", version: "0.1.2", reason: []string{"0.1.2", piversion.VerifiedVersion}},
		{name: "not a version", model: "some-model", version: "pi 0.85.1 (build 1234)", reason: []string{"not a semantic version"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Decide(tt.model,
				func(string) (string, error) { return "/usr/bin/pi", tt.lookupErr },
				func(context.Context, string) (string, error) { return tt.version, tt.probeErr })
			if len(tt.reason) == 0 {
				if want := (Result{Ready: true, Executable: "/usr/bin/pi", Model: tt.model}); got != want {
					t.Errorf("Decide = %+v, want %+v", got, want)
				}
				return
			}
			if got.Ready {
				t.Errorf("Decide = %+v, want not ready", got)
			}
			for _, part := range tt.reason {
				if !strings.Contains(got.Reason, part) {
					t.Errorf("reason = %q, want it to contain %q", got.Reason, part)
				}
			}
		})
	}
}
