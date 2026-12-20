package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/move"
)

// recordingApps is an appctl.Controller over a made-up app: nothing real is quit.
type recordingApps struct {
	running bool
	calls   []string
}

func (r *recordingApps) Running(context.Context, string) (bool, error) { return r.running, nil }
func (r *recordingApps) Quit(_ context.Context, app string) error {
	r.calls = append(r.calls, "quit "+app)
	r.running = false
	return nil
}
func (r *recordingApps) Launch(_ context.Context, app string) error {
	r.calls = append(r.calls, "launch "+app)
	r.running = true
	return nil
}
func (r *recordingApps) Alive(context.Context, int) bool { return false }
func (r *recordingApps) Terminate(context.Context, int) error {
	r.calls = append(r.calls, "term")
	return nil
}

// A plan that restarts an app goes through the restart: the app is quit, the transfer is
// planned again (here that fails), and the app is opened again all the same.
func TestApplyRestartsTheAppAroundAFailedTransfer(t *testing.T) {
	ctl := &recordingApps{running: true}
	a := &App{AppControl: ctl, AppQuitTimeout: time.Second, StateDir: t.TempDir()}
	p := &move.Plan{
		Kind:        move.KindMove,
		AppRestarts: []move.AppRestart{{Agent: "antigravity", App: "Antigravity", Machine: "here", Sessions: []string{"x"}}},
		// Options that make planning again fail at once.
		Options: move.Options{NewReplica: true, TargetSession: "x"},
	}
	_, err := a.applyRestartingApps(context.Background(), p, move.Input{}, nil)
	if err == nil || !strings.Contains(err.Error(), "a new session cannot also select") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(ctl.calls, ", "); got != "quit Antigravity, launch Antigravity" {
		t.Fatalf("calls: %s", got)
	}
}
