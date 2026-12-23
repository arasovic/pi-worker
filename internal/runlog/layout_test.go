package runlog

import "testing"

func TestParseWorkerDirNameAcceptsOnlyWorkerDirNames(t *testing.T) {
	for _, id := range []int{1, 3, 12} {
		if got, ok := ParseWorkerDirName(WorkerDirName(id)); !ok || got != id {
			t.Errorf("ParseWorkerDirName(WorkerDirName(%d)) = %d, %v", id, got, ok)
		}
	}
	for _, name := range []string{"", "worker-", "worker-0", "worker-01", "worker-+1", "worker--1", "worker-1x", "Worker-1"} {
		if id, ok := ParseWorkerDirName(name); ok {
			t.Errorf("ParseWorkerDirName(%q) = %d, want refused", name, id)
		}
	}
}
