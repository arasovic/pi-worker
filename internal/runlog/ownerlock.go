package runlog

// LockState is what one probe of a run directory's owner lock found.
type LockState int

const (
	// LockUnknown means that the probe could not tell. Readers treat it as alive.
	LockUnknown LockState = iota
	// LockHeld means that a process holds the lock.
	LockHeld
	// LockFree means that the lock file has no holder, so the owner is gone.
	LockFree
	// LockAbsent means that the run directory has no lock file.
	LockAbsent
)
