//go:build darwin || linux

package workerhost

import (
	"context"
	"runtime"
	"testing"

	"github.com/arasovic/pi-worker/internal/background/internal/bgtest"
	"github.com/arasovic/pi-worker/internal/pi"
)

// TestWorkerHostAdapterRunsProductionRoleBinary runs one task with the shipped
// binary as role executable and the fake Pi. It is the one test of the child
// side in the binary users get.
func TestWorkerHostAdapterRunsProductionRoleBinary(t *testing.T) {
	fdsBefore := bgtest.CountFDs()
	gosBefore := runtime.NumGoroutine()
	a := NewAdapter(Config{RoleExecutable: bgtest.PiWorker(t), PiExecutable: bgtest.FakePi(t)})
	bgtest.UseFakePi(t, bgtest.HappyPath("production role answer"))

	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	defer cancel()
	result := a.Run(ctx, adapterRequest(t.TempDir()))

	if result.Status != pi.StatusCompleted {
		t.Fatalf("result = %+v, want a terminal completed result from the production role child", result)
	}
	if result.Explanation != "production role answer" {
		t.Fatalf("explanation = %q, want the fake Pi answer", result.Explanation)
	}
	if result.Model != "acme/m-1" {
		t.Fatalf("result model = %q", result.Model)
	}
	requireNoLeak(t, fdsBefore, gosBefore)
}
