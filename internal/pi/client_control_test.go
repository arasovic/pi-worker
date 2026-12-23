package pi

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

// controlPeer is Pi's end of a pipe to one client whose prompt it accepted.
type controlPeer struct {
	client   *rpcClient
	conn     net.Conn
	requests chan request
}

func newControlPeer(t *testing.T, handler eventHandler) *controlPeer {
	t.Helper()
	server, conn := net.Pipe()
	peer := &controlPeer{client: newRPCClient(conn, conn, handler, nil), conn: server, requests: make(chan request)}
	stop := make(chan struct{})
	t.Cleanup(func() {
		close(stop)
		_ = peer.client.Close()
		_ = server.Close()
	})
	go func() {
		defer close(peer.requests)
		reader := newFrameReader(server, maxFrameBytes)
		for {
			frame, err := reader.ReadFrame()
			var req request
			if err != nil || json.Unmarshal(frame, &req) != nil {
				return
			}
			select {
			case peer.requests <- req:
			case <-stop:
				return
			}
		}
	}()

	prompted := make(chan error, 1)
	go func() { prompted <- peer.client.Prompt(context.Background(), "hello") }()
	peer.expect(t, request{ID: "r1", Type: requestPrompt, Message: "hello"})
	peer.send(t, accepted("r1", requestPrompt, ""))
	if err := receive(t, prompted); err != nil {
		t.Fatalf("Prompt = %v", err)
	}
	return peer
}

func (p *controlPeer) send(t *testing.T, frame string) {
	t.Helper()
	if _, err := p.conn.Write([]byte(frame + "\n")); err != nil {
		t.Fatalf("write %s: %v", frame, err)
	}
}

func (p *controlPeer) expect(t *testing.T, want request) {
	t.Helper()
	select {
	case got := <-p.requests:
		if got != want {
			t.Fatalf("request = %+v, want %+v", got, want)
		}
	case <-time.After(time.Second):
		t.Fatalf("no %s request arrived", want.Type)
	}
}

// expectNoMore closes the client's end and reports any request it had written.
func (p *controlPeer) expectNoMore(t *testing.T) {
	t.Helper()
	_ = p.client.Close()
	for req := range p.requests {
		t.Errorf("unexpected request %+v", req)
	}
}

func (p *controlPeer) wait(ctx context.Context, controls <-chan WorkerControl) <-chan error {
	done := make(chan error, 1)
	go func() { done <- p.client.WaitSettledControlled(ctx, controls) }()
	return done
}

func receive(t *testing.T, results <-chan error) error {
	t.Helper()
	select {
	case err := <-results:
		return err
	case <-time.After(time.Second):
		t.Fatal("no result within 1s")
		return nil
	}
}

func steering(kind WorkerControlKind, message string) (WorkerControl, chan error) {
	result := make(chan error, 1)
	return WorkerControl{Kind: kind, Message: message, Result: result}, result
}

func TestControlledWaitSendsOneControlAtATime(t *testing.T) {
	handler := &recordingHandler{}
	peer := newControlPeer(t, handler)
	first, firstResult := steering(WorkerControlSteer, "change direction")
	second, secondResult := steering(WorkerControlAbort, "")
	controls := make(chan WorkerControl, 2)
	controls <- first
	controls <- second
	done := peer.wait(context.Background(), controls)

	peer.expect(t, request{ID: "r2", Type: requestSteer, Message: "change direction"})
	peer.send(t, `{"type":"message_update"}`)
	select {
	case req := <-peer.requests:
		t.Fatalf("request %+v sent before the first was answered", req)
	case <-time.After(100 * time.Millisecond):
	}
	peer.send(t, accepted("r2", requestSteer, ""))
	if err := receive(t, firstResult); err != nil {
		t.Errorf("steer result = %v", err)
	}
	peer.expect(t, request{ID: "r3", Type: requestAbort})
	// The turn settles first. The wait still needs the control's response.
	peer.send(t, settledFrame)
	select {
	case err := <-done:
		t.Fatalf("wait returned %v with a control pending", err)
	case <-time.After(100 * time.Millisecond):
	}
	peer.send(t, rejected("r3", requestAbort, "boom"))
	if err := receive(t, secondResult); err == nil || err.Error() != "task failed: abort: boom" {
		t.Errorf("abort result = %v, want the rejection", err)
	}
	if err := receive(t, done); err != nil {
		t.Errorf("wait = %v", err)
	}
	if want := []string{"message_update", "agent_settled"}; !slices.Equal(handler.types, want) {
		t.Errorf("events = %v, want %v", handler.types, want)
	}
}

func TestControlledWaitFailureReachesThePendingControl(t *testing.T) {
	send := func(frame string) func(*testing.T, *controlPeer, context.CancelFunc) {
		return func(t *testing.T, peer *controlPeer, _ context.CancelFunc) { peer.send(t, frame) }
	}
	tests := []struct {
		name string
		fail func(*testing.T, *controlPeer, context.CancelFunc)
		want string
	}{
		{"another command", send(accepted("r2", requestAbort, "")), "does not match"},
		{"an answered request id", send(accepted("r1", requestSteer, "")), "unknown request id"},
		{"a malformed frame", send("{not json"), "protocol error: malformed frame"},
		{"the stream closes", func(_ *testing.T, peer *controlPeer, _ context.CancelFunc) { _ = peer.conn.Close() }, "pi rpc stream failed"},
		{"the context ends", func(_ *testing.T, _ *controlPeer, cancel context.CancelFunc) { cancel() }, "context canceled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			peer := newControlPeer(t, nil)
			control, result := steering(WorkerControlSteer, "change direction")
			controls := make(chan WorkerControl, 1)
			controls <- control
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := peer.wait(ctx, controls)
			peer.expect(t, request{ID: "r2", Type: requestSteer, Message: "change direction"})

			tt.fail(t, peer, cancel)

			controlErr, waitErr := receive(t, result), receive(t, done)
			if controlErr == nil || controlErr != waitErr || !strings.Contains(waitErr.Error(), tt.want) {
				t.Errorf("control = %v, wait = %v, want both %q", controlErr, waitErr, tt.want)
			}
		})
	}
}

func TestControlledWaitRefusesControlsWithoutWriting(t *testing.T) {
	full := make(chan error, 1)
	full <- nil
	tests := []struct {
		name    string
		control WorkerControl
		result  chan error // nil when the result channel itself is refused
		want    string
	}{
		{"empty steer", WorkerControl{Kind: WorkerControlSteer}, make(chan error, 1), "task failed: steer message must be non-empty"},
		{"unknown kind", WorkerControl{Kind: "interrupt"}, make(chan error, 1), `task failed: unknown worker control kind "interrupt"`},
		{"no result channel", WorkerControl{Kind: WorkerControlAbort}, nil, "task failed: WorkerControl.Result channel is nil"},
		{"unbuffered result", WorkerControl{Kind: WorkerControlAbort, Result: make(chan error)}, nil, "task failed: WorkerControl.Result channel is not buffered"},
		{"full result", WorkerControl{Kind: WorkerControlAbort, Result: full}, nil, "task failed: WorkerControl.Result channel is not empty"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			peer := newControlPeer(t, nil)
			if tt.result != nil {
				tt.control.Result = tt.result
			}
			controls := make(chan WorkerControl, 1)
			controls <- tt.control
			done := peer.wait(context.Background(), controls)

			var err error
			if tt.result == nil {
				err = receive(t, done)
			} else {
				// The control alone is refused and the wait goes on.
				err = receive(t, tt.result)
				peer.send(t, settledFrame)
				if waitErr := receive(t, done); waitErr != nil {
					t.Errorf("wait = %v", waitErr)
				}
			}
			var taskErr *TaskError
			if !errors.As(err, &taskErr) || err.Error() != tt.want {
				t.Errorf("error = %v, want %q", err, tt.want)
			}
			peer.expectNoMore(t)
		})
	}
}

func TestControlledWaitWithoutControlsWaitsForSettlement(t *testing.T) {
	closed := make(chan WorkerControl)
	close(closed)
	for name, controls := range map[string]<-chan WorkerControl{"nil channel": nil, "closed channel": closed} {
		t.Run(name, func(t *testing.T) {
			peer := newControlPeer(t, nil)
			done := peer.wait(context.Background(), controls)
			peer.send(t, settledFrame)
			if err := receive(t, done); err != nil {
				t.Errorf("wait = %v", err)
			}
		})
	}
}

func TestControlledWaitTakesAReadSettlementBeforeTheNextControl(t *testing.T) {
	peer := newControlPeer(t, nil)
	peer.send(t, settledFrame)
	for deadline := time.Now().Add(time.Second); len(peer.client.frameResults) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the settlement was not read")
		}
	}
	control, result := steering(WorkerControlSteer, "change direction")
	controls := make(chan WorkerControl, 1)
	controls <- control

	if err := receive(t, peer.wait(context.Background(), controls)); err != nil {
		t.Errorf("wait = %v", err)
	}
	if len(result) != 0 {
		t.Errorf("control result = %v, want the control left unsent", <-result)
	}
	peer.expectNoMore(t)
}
