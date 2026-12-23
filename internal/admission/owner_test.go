package admission

import (
	"fmt"
	"testing"
)

func existsAs(exists bool, err error) func(int) (bool, error) {
	return func(int) (bool, error) { return exists, err }
}

func createdAt(createTime int64, err error) func(int) (int64, error) {
	return func(int) (int64, error) { return createTime, err }
}

// --- current tests ---

func TestCurrentOwnerValid(t *testing.T) {
	procs := systemProcesses()
	procs.createTime = createdAt(1000, nil)
	owner, err := procs.current()
	if err != nil {
		t.Fatalf("current() error: %v", err)
	}
	if owner.PID <= 0 {
		t.Errorf("PID = %d, want positive", owner.PID)
	}
	if owner.CreateTime != 1000 {
		t.Errorf("CreateTime = %d, want 1000", owner.CreateTime)
	}
}

func TestCurrentOwnerLookupError(t *testing.T) {
	procs := systemProcesses()
	procs.createTime = createdAt(0, fmt.Errorf("no process"))
	if _, err := procs.current(); err == nil {
		t.Fatal("current() = nil, want error")
	}
}

func TestCurrentOwnerZeroCreateTime(t *testing.T) {
	procs := systemProcesses()
	procs.createTime = createdAt(0, nil)
	if _, err := procs.current(); err == nil {
		t.Fatal("current() = nil, want error for zero createTime")
	}
}

func TestCurrentOwnerNegativeCreateTime(t *testing.T) {
	procs := systemProcesses()
	procs.createTime = createdAt(-1, nil)
	if _, err := procs.current(); err == nil {
		t.Fatal("current() = nil, want error for negative createTime")
	}
}

// --- status tests ---

func TestOwnerStatusSame(t *testing.T) {
	procs := processes{
		exists: func(pid int) (bool, error) { return pid == 100, nil },
		createTime: func(pid int) (int64, error) {
			if pid == 100 {
				return 1000, nil
			}
			return 0, fmt.Errorf("unknown pid %d", pid)
		},
	}
	if got := procs.status(OwnerIdentity{PID: 100, CreateTime: 1000}); got != ownerSame {
		t.Errorf("status(same) = %v, want ownerSame", got)
	}
}

func TestOwnerStatusAbsentPID(t *testing.T) {
	procs := processes{exists: existsAs(false, nil), createTime: createdAt(0, fmt.Errorf("no such process"))}
	if got := procs.status(OwnerIdentity{PID: 100, CreateTime: 1000}); got != ownerStale {
		t.Errorf("status(absent) = %v, want ownerStale", got)
	}
}

func TestOwnerStatusPIDReuse(t *testing.T) {
	// PID exists but with a different creation time (PID reuse).
	procs := processes{exists: existsAs(true, nil), createTime: createdAt(9999, nil)}
	if got := procs.status(OwnerIdentity{PID: 100, CreateTime: 1000}); got != ownerStale {
		t.Errorf("status(reused PID) = %v, want ownerStale", got)
	}
}

func TestOwnerStatusExistsError(t *testing.T) {
	procs := processes{exists: existsAs(false, fmt.Errorf("perm denied"))}
	if got := procs.status(OwnerIdentity{PID: 100, CreateTime: 1000}); got != ownerUncertain {
		t.Errorf("status(exists error) = %v, want ownerUncertain", got)
	}
}

func TestOwnerStatusCreateTimeError(t *testing.T) {
	procs := processes{exists: existsAs(true, nil), createTime: createdAt(0, fmt.Errorf("err"))}
	if got := procs.status(OwnerIdentity{PID: 100, CreateTime: 1000}); got != ownerUncertain {
		t.Errorf("status(createTime error) = %v, want ownerUncertain", got)
	}
}

func TestOwnerStatusInvalidStoredIdentity(t *testing.T) {
	tests := []struct {
		name   string
		stored OwnerIdentity
	}{
		{"zero PID", OwnerIdentity{PID: 0, CreateTime: 1000}},
		{"negative PID", OwnerIdentity{PID: -1, CreateTime: 1000}},
		{"zero CreateTime", OwnerIdentity{PID: 100, CreateTime: 0}},
		{"negative CreateTime", OwnerIdentity{PID: 100, CreateTime: -1}},
		{"both zero", OwnerIdentity{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := systemProcesses().status(tt.stored); got != ownerUncertain {
				t.Errorf("status(%+v) = %v, want ownerUncertain", tt.stored, got)
			}
		})
	}
}

func TestOwnerStatusUncertainNeverStale(t *testing.T) {
	// An invalid stored identity must never be classified as stale,
	// even when the process table has the pid.
	procs := processes{exists: existsAs(true, nil), createTime: createdAt(1000, nil)}
	if got := procs.status(OwnerIdentity{PID: 100, CreateTime: 0}); got == ownerStale {
		t.Errorf("status(invalid stored) = %v, must not be ownerStale", got)
	}
}
