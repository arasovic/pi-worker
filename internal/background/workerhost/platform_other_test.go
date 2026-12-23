//go:build !darwin && !linux

package workerhost

import (
	"context"
	"testing"

	"github.com/arasovic/pi-worker/internal/background/roleproc"
	"github.com/arasovic/pi-worker/internal/pi"
)

// Where no host can run, a fault in the request is beside the point.
func TestAdapterReportsAnUnsupportedPlatformFirst(t *testing.T) {
	result := NewAdapter(Config{}).Run(context.Background(), pi.WorkerRequest{})
	want := "start worker host: " + roleproc.ErrUnsupported.Error()
	if result.Status != pi.StatusUnavailable || result.Error != want {
		t.Fatalf("result = %+v, want unavailable with %q", result, want)
	}
}
