// Package appctl quits an agent's desktop app before a transfer and opens it again after
// (--restart-app), for an app that has a session of the transfer open. Processes are
// reached only through a Controller, so tests never quit or signal a real program.
package appctl

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Controller quits, finds and opens apps and signals processes on this machine.
type Controller interface {
	// Running says whether the app (by the name the OS knows it by) is running.
	Running(ctx context.Context, app string) (bool, error)
	// Quit asks the app to quit, as the person would (on macOS: quit app "<app>"): it
	// saves what it has to and ends its own helpers.
	Quit(ctx context.Context, app string) error
	// Launch opens the app (on macOS: open -a "<app>").
	Launch(ctx context.Context, app string) error
	// Alive says whether the process is still running.
	Alive(ctx context.Context, pid int) bool
	// Terminate asks the process to exit (SIGTERM).
	Terminate(ctx context.Context, pid int) error
}

// Target is an app to quit and open again, with the processes that hold the transfer's
// sessions open.
type Target struct {
	App string
	// AppPIDs are the app's own processes holding them: they end with the app, and one
	// that outlives it (a language server left behind) is asked to exit.
	AppPIDs []int
	// Companions are other processes holding them that are asked to exit and are not
	// started again (agy remote-control serve).
	Companions []int
	// Same says the process is still the one the plan saw (the app's, or a companion), not
	// another program that got its number since: one that is not is left alone. nil: no check.
	Same func(ctx context.Context, pid int) bool
}

// alive: the process runs and is still the one the plan saw.
func (r Restart) alive(ctx context.Context, t Target, pid int) bool {
	return r.Ctl.Alive(ctx, pid) && (t.Same == nil || t.Same(ctx, pid))
}

// Defaults for Restart.
const (
	DefaultTimeout = 30 * time.Second
	DefaultPoll    = 250 * time.Millisecond
)

// Restart quits apps around a transfer.
type Restart struct {
	Ctl      Controller
	Timeout  time.Duration // how long to wait for them to go (DefaultTimeout)
	Poll     time.Duration // how often to look (DefaultPoll)
	Progress func(string)  // optional
	// Now and Sleep are the clock (time.Now and a context-aware sleep): tests replace them.
	Now   func() time.Time
	Sleep func(ctx context.Context, d time.Duration) error
}

// ErrStillRunning means an app or a process holding a session did not go within the
// timeout; nothing was transferred.
var ErrStillRunning = errors.New("still running")

// Around quits the targets' apps and stops their companions, waits until all of them are
// gone (up to the timeout), runs fn, and opens again every app it quit: also when the wait
// or fn fails. An app that was not running is not opened; a companion is never started.
func (r Restart) Around(ctx context.Context, targets []Target, fn func(context.Context) error) (err error) {
	r.defaults()
	targets = merge(targets)
	var quit []string
	defer func() {
		// Open them again whatever happened, even if ctx was cancelled.
		rctx := context.WithoutCancel(ctx)
		for _, app := range quit {
			r.step("opening " + app + " again")
			if lerr := r.Ctl.Launch(rctx, app); lerr != nil {
				err = errors.Join(err, fmt.Errorf("could not open %s again: %w; open it yourself", app, lerr))
			}
		}
	}()
	running := map[string]bool{}
	for _, t := range targets {
		on, rerr := r.Ctl.Running(ctx, t.App)
		if rerr != nil {
			return fmt.Errorf("cannot tell whether %s is running: %w", t.App, rerr)
		}
		running[t.App] = on
	}
	for _, t := range targets {
		if !running[t.App] {
			continue
		}
		r.step("quitting " + t.App)
		// Counted as quit before asking: a quit that fails half way still gets the app
		// opened again.
		quit = append(quit, t.App)
		if qerr := r.Ctl.Quit(ctx, t.App); qerr != nil {
			return fmt.Errorf("could not quit %s: %w; nothing was transferred", t.App, qerr)
		}
	}
	for _, t := range targets {
		for _, pid := range t.Companions {
			if r.alive(ctx, t, pid) {
				r.step(fmt.Sprintf("stopping process %d, which has the session open", pid))
				if terr := r.Ctl.Terminate(ctx, pid); terr != nil && r.alive(ctx, t, pid) {
					return fmt.Errorf("could not stop process %d: %w; nothing was transferred", pid, terr)
				}
			}
		}
	}
	if werr := r.wait(ctx, targets); werr != nil {
		return werr
	}
	return fn(ctx)
}

// wait waits until every target's app has quit and every process holding a session has
// exited; an app's process that outlives its app is asked to exit once.
func (r Restart) wait(ctx context.Context, targets []Target) error {
	deadline := r.Now().Add(r.Timeout)
	asked := map[int]bool{}
	for {
		var left []string
		for _, t := range targets {
			on, err := r.Ctl.Running(ctx, t.App)
			if err != nil {
				return fmt.Errorf("cannot tell whether %s is running: %w", t.App, err)
			}
			if on {
				left = append(left, t.App)
				continue
			}
			for _, pid := range t.AppPIDs {
				if !r.alive(ctx, t, pid) {
					continue
				}
				if !asked[pid] {
					asked[pid] = true
					r.step(fmt.Sprintf("stopping %s's process %d, left after it quit", t.App, pid))
					_ = r.Ctl.Terminate(ctx, pid)
				}
				left = append(left, fmt.Sprintf("%s's process %d", t.App, pid))
			}
			for _, pid := range t.Companions {
				if r.alive(ctx, t, pid) {
					left = append(left, fmt.Sprintf("process %d", pid))
				}
			}
		}
		if len(left) == 0 {
			return nil
		}
		if !r.Now().Before(deadline) {
			return fmt.Errorf("%w after %s: %s; nothing was transferred", ErrStillRunning, r.Timeout, strings.Join(left, ", "))
		}
		if err := r.Sleep(ctx, r.Poll); err != nil {
			return err
		}
	}
}

func (r *Restart) defaults() {
	if r.Timeout <= 0 {
		r.Timeout = DefaultTimeout
	}
	if r.Poll <= 0 {
		r.Poll = DefaultPoll
	}
	if r.Now == nil {
		r.Now = time.Now
	}
	if r.Sleep == nil {
		r.Sleep = func(ctx context.Context, d time.Duration) error {
			t := time.NewTimer(d)
			defer t.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-t.C:
				return nil
			}
		}
	}
}

func (r Restart) step(s string) {
	if r.Progress != nil {
		r.Progress(s)
	}
}

// merge joins targets of the same app.
func merge(ts []Target) []Target {
	var out []Target
	for _, t := range ts {
		i := slices.IndexFunc(out, func(o Target) bool { return o.App == t.App })
		if i < 0 {
			out = append(out, Target{App: t.App, Same: t.Same})
			i = len(out) - 1
		}
		for _, pid := range t.AppPIDs {
			if !slices.Contains(out[i].AppPIDs, pid) {
				out[i].AppPIDs = append(out[i].AppPIDs, pid)
			}
		}
		for _, pid := range t.Companions {
			if !slices.Contains(out[i].Companions, pid) {
				out[i].Companions = append(out[i].Companions, pid)
			}
		}
	}
	return out
}
