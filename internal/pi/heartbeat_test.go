package pi

import (
	"testing"
	"testing/synctest"
	"time"
)

// lineChan is a writer that sends each line to the test.
type lineChan chan string

func (c lineChan) Write(line []byte) (int, error) {
	c <- string(line)
	return len(line), nil
}

func TestHeartbeatReportsSilenceUntilStopped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		lines := make(lineChan, 8)
		scope := NewDebugSink(lines).Worker(1)
		// expect lets d pass and compares what was written since the last call.
		expect := func(d time.Duration, want string) {
			t.Helper()
			time.Sleep(d)
			synctest.Wait()
			got := ""
			for len(lines) > 0 {
				got += <-lines
			}
			if got != want {
				t.Errorf("lines = %q, want %q", got, want)
			}
		}
		stop := scope.startHeartbeat(func() bool { return true })
		expect(heartbeatInterval-1, "")
		expect(1, "[pi-worker +30s] worker=1 phase=waiting-for-pi last-phase=starting silence=30s process=alive\n")
		expect(heartbeatInterval, "[pi-worker +1m0s] worker=1 phase=waiting-for-pi last-phase=starting silence=30s process=alive\n")

		// A line of the worker's own starts the silence again.
		time.Sleep(5 * time.Second)
		scope.Log(debugModelThinking, "elapsed=65s")
		expect(heartbeatInterval-1, "[pi-worker +1m5s] worker=1 phase=model-thinking elapsed=65s\n")
		expect(1, "[pi-worker +1m35s] worker=1 phase=waiting-for-pi last-phase=model-thinking silence=30s process=alive\n")

		stop()
		stop()
		expect(time.Hour, "")

		// A process that is gone gets no line. synctest fails the test if the
		// goroutine is left behind.
		_ = scope.startHeartbeat(func() bool { return false })
		expect(time.Hour, "")
	})
}
