package pi

// ProcessIdentity names a process across pid reuse. CreateTime is in
// milliseconds since the Unix epoch.
type ProcessIdentity struct {
	PID        int
	CreateTime int64
}
