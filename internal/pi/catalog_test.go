package pi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/arasovic/pi-worker/internal/testutil/fakepi/script"
)

// catalogScript answers the catalog request with steps.
func catalogScript(steps ...script.Step) *script.Script {
	return &script.Script{Triggers: map[string][]script.Step{"get_available_models": steps}}
}

func TestCatalogListsSortedModelsAskingOnlyForTheCatalog(t *testing.T) {
	logPath := setupFakePiEnv(t, catalogScript(reply(`{"models":[
		{"provider":"zeta","id":"last"},{"provider":"open-ai","id":"gpt.4o-mini"},{"provider":"acme","id":"model:free"},
		{"provider":"acme","id":"mo del"},{"provider":"ac/me","id":"model"},{"provider":"acme","id":"a"}]}`)))

	models, err := NewCatalog(fakePiBin).List(context.Background(), CatalogRequest{Workspace: t.TempDir()})
	if err != nil {
		t.Fatalf("List = %v", err)
	}
	// Entries no selector can name are kept, for the caller to count.
	want := []ModelProjection{
		{Provider: "ac/me", ID: "model"}, {Provider: "acme", ID: "a"}, {Provider: "acme", ID: "mo del"},
		{Provider: "acme", ID: "model:free"}, {Provider: "open-ai", ID: "gpt.4o-mini"}, {Provider: "zeta", ID: "last"},
	}
	if !slices.Equal(models, want) {
		t.Errorf("models = %v, want %v", models, want)
	}
	if got := readRequestLog(logPath); !slices.Equal(got, []string{"get_available_models"}) {
		t.Errorf("requests = %v, want only the catalog", got)
	}
}

func cancelledContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}

func expiredContext() context.Context {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	cancel()
	return ctx
}

func TestCatalogErrors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing-pi")
	tests := []struct {
		name       string
		executable string
		ctx        context.Context
		data       string
		want       string
		is         error
	}{
		{name: "empty catalog", data: `{"models":[]}`, want: "pi not ready: get_available_models returned an empty catalog; verify Pi compatibility and provider login"},
		{name: "cannot start", executable: missing, want: "pi not ready: unable to start Pi: fork/exec " + missing + ": no such file or directory"},
		{name: "malformed", data: `{"models":"not-an-array"}`, want: "protocol error: malformed get_available_models data: "},
		{name: "null models", data: `{"models":null}`, want: "protocol error: get_available_models data missing models array"},
		{name: "cancelled", executable: missing, ctx: cancelledContext(), is: context.Canceled},
		{name: "deadline passed", executable: missing, ctx: expiredContext(), is: context.DeadlineExceeded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupFakePiEnv(t, catalogScript(reply(tt.data)))
			if tt.executable == "" {
				tt.executable = fakePiBin
			}
			if tt.ctx == nil {
				tt.ctx = context.Background()
			}
			_, err := NewCatalog(tt.executable).List(tt.ctx, CatalogRequest{Workspace: t.TempDir()})
			var readiness *ReadinessError
			var protocol *ProtocolError
			switch {
			case tt.is != nil:
				if !errors.Is(err, tt.is) {
					t.Errorf("List = %v, want %v", err, tt.is)
				}
			case !errors.As(err, &readiness) && !errors.As(err, &protocol), !strings.HasPrefix(err.Error(), tt.want):
				t.Errorf("List = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestCatalogEndedContextWinsAndRemovesTheSession(t *testing.T) {
	tests := []struct {
		name string
		step script.Step
		// open makes the context and the debug sink that may end it.
		open func() (context.Context, context.CancelFunc, *DebugSink)
		want error
	}{
		{
			name: "deadline during the request",
			step: script.Step{SleepMS: 10_000},
			open: func() (context.Context, context.CancelFunc, *DebugSink) {
				ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
				return ctx, cancel, nil
			},
			want: context.DeadlineExceeded,
		},
		{
			name: "cancelled after the response",
			step: reply(`{"models":[{"provider":"acme","id":"a"}]}`),
			open: func() (context.Context, context.CancelFunc, *DebugSink) {
				ctx, cancel := context.WithCancel(context.Background())
				return ctx, cancel, NewDebugSink(cancelOnLine{"rpc=get_available_models status=completed", cancel})
			},
			want: context.Canceled,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			setupFakePiEnv(t, catalogScript(tt.step))
			workspace, sessions := t.TempDir(), t.TempDir()
			t.Setenv("TMPDIR", sessions)
			ctx, cancel, debug := tt.open()
			defer cancel()

			models, err := NewCatalog(fakePiBin).List(ctx, CatalogRequest{Workspace: workspace, Debug: debug})

			if !errors.Is(err, tt.want) {
				t.Errorf("List = (%v, %v), want %v", models, err, tt.want)
			}
			if left, err := os.ReadDir(sessions); err != nil || len(left) != 0 {
				t.Errorf("session directories left behind: %v %v", left, err)
			}
		})
	}
}
