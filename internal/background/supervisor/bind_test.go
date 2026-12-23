package supervisor

import (
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/background/snapshot"
)

// An accepted reply must answer the request that was sent.
func TestBindAccepted(t *testing.T) {
	const pid = 4242
	req := validStartRequest()
	// snapshot.New keeps whole seconds, so a finer time still binds.
	req.AcceptedAt = req.AcceptedAt.Add(500 * time.Millisecond)
	accept := func(t *testing.T) snapshot.Snapshot {
		t.Helper()
		snap, err := snapshot.New(snapshot.Acceptance{
			RunID:            req.RunID,
			AcceptedAt:       req.AcceptedAt,
			Workspace:        req.Workspace,
			Supervisor:       snapshot.ProcessIdentity{PID: pid, CreateTime: 7},
			Tasks:            req.Tasks,
			ExecutionTimeout: req.ExecutionTimeout,
			Worktree:         req.Worktree,
		})
		if err != nil {
			t.Fatal(err)
		}
		return snap
	}
	if err := bindAccepted(req, accept(t), pid); err != nil {
		t.Fatalf("bindAccepted of a matching snapshot: %v", err)
	}
	for _, tc := range []struct {
		want string
		edit func(*snapshot.Snapshot)
	}{
		{"runId", func(s *snapshot.Snapshot) { s.RunID = "20250102T101113Z-4242" }},
		{"acceptedAt", func(s *snapshot.Snapshot) { s.AcceptedAt = s.AcceptedAt.Add(time.Second) }},
		{"updatedAt", func(s *snapshot.Snapshot) { s.UpdatedAt = s.UpdatedAt.Add(time.Second) }},
		{"workspace", func(s *snapshot.Snapshot) { s.Workspace = "other" }},
		{"worktree does not match", func(s *snapshot.Snapshot) { s.Worktree = nil }},
		{"workers for", func(s *snapshot.Snapshot) { s.Workers = s.Workers[:1] }},
		{"task projection", func(s *snapshot.Snapshot) { s.Workers[0].Task.Data[0].Path = "other.bin" }},
		{"executionTimeout", func(s *snapshot.Snapshot) { s.Workers[0].ExecutionTimeout = "1h" }},
		{"supervisor pid", func(s *snapshot.Snapshot) { s.Supervisor.PID++ }},
	} {
		t.Run(tc.want, func(t *testing.T) {
			snap := accept(t)
			tc.edit(&snap)
			if err := bindAccepted(req, snap, pid); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error = %v, want %q", err, tc.want)
			}
		})
	}
}
