package admission

import (
	"errors"
	"testing"
)

func TestCurrentOwnerNeedsACompleteIdentity(t *testing.T) {
	for name, tc := range map[string]struct {
		pid        int
		createTime int64
		err        error
	}{
		"no pid":                 {pid: 0, createTime: 1000},
		"failed lookup":          {pid: 100, createTime: 1000, err: errors.New("no process")},
		"zero creation time":     {pid: 100, createTime: 0},
		"negative creation time": {pid: 100, createTime: -1},
	} {
		procs := processes{
			self:       func() int { return tc.pid },
			createTime: func(int) (int64, error) { return tc.createTime, tc.err },
		}
		if owner, err := procs.current(); err == nil || owner != (OwnerIdentity{}) {
			t.Errorf("%s: current() = %+v, %v, want no identity and an error", name, owner, err)
		}
	}
}

// Only proof that the owner is gone may cost it its ticket.
func TestOwnerStatus(t *testing.T) {
	stored := OwnerIdentity{PID: 100, CreateTime: 1000}
	failed := errors.New("lookup failed")
	for name, tc := range map[string]struct {
		stored        OwnerIdentity
		exists        bool
		existsErr     error
		createTime    int64
		createTimeErr error
		want          ownerState
	}{
		"same process":                  {stored: stored, exists: true, createTime: 1000, want: ownerSame},
		"process gone":                  {stored: stored, want: ownerStale},
		"pid reused":                    {stored: stored, exists: true, createTime: 9999, want: ownerStale},
		"existence unknown":             {stored: stored, existsErr: failed, want: ownerUncertain},
		"creation time unreadable":      {stored: stored, exists: true, createTime: 9999, createTimeErr: failed, want: ownerUncertain},
		"creation time zero":            {stored: stored, exists: true, want: ownerUncertain},
		"stored pid zero":               {stored: OwnerIdentity{CreateTime: 1000}, want: ownerUncertain},
		"stored pid negative":           {stored: OwnerIdentity{PID: -1, CreateTime: 1000}, want: ownerUncertain},
		"stored creation time zero":     {stored: OwnerIdentity{PID: 100}, want: ownerUncertain},
		"stored creation time negative": {stored: OwnerIdentity{PID: 100, CreateTime: -1}, want: ownerUncertain},
		"nothing stored":                {want: ownerUncertain},
	} {
		procs := processes{
			exists:     func(int) (bool, error) { return tc.exists, tc.existsErr },
			createTime: func(int) (int64, error) { return tc.createTime, tc.createTimeErr },
		}
		if got := procs.status(tc.stored); got != tc.want {
			t.Errorf("%s: status(%+v) = %v, want %v", name, tc.stored, got, tc.want)
		}
	}
}
