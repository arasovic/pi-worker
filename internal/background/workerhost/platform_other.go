//go:build !darwin && !linux

package workerhost

const debugOpenFlags = 0

// ownerLost is not reached: no host runs on this platform.
func ownerLost(_ int, stopped <-chan struct{}) bool {
	<-stopped
	return false
}
