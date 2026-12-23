package runlog

// LockState is what one probe of a run directory's owner lock found.
type LockState int

const (
	// LockUnknown: the probe could not tell — the file could not be
	// opened or locked for a reason other than absence or contention.
	// Readers treat it as alive.
	LockUnknown LockState = iota
	// LockHeld: another process holds the owner lock.
	LockHeld
	// LockFree: the lock file exists and nobody holds it; the owner
	// is gone.
	LockFree
	// LockAbsent: the run directory has no owner lock file.
	LockAbsent
)
