package move

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// AppRestart is a desktop app that has sessions of the transfer open, which hopsesh quits
// before the transfer and reopens after it (--restart-app, Options.RestartApp). The app
// layer does the quitting and reopening (internal/core/appctl); the plan only says what.
type AppRestart struct {
	Agent   agent.ID `json:"agent"`
	App     string   `json:"app"` // as the OS knows it ("Antigravity")
	Machine string   `json:"machine"`
	// Sessions are what it has open, for people ("Acceptance (92e1cdca)").
	Sessions []string `json:"sessions"`
	// AppPIDs are the app's processes that hold them (stopped if they outlive the app).
	AppPIDs []int `json:"appPids,omitempty"`
	// Companions are other processes that hold them and that hopsesh stops, and does not
	// start again (agy remote-control serve).
	Companions []int `json:"companions,omitempty"`
	// Working: one of them is in the middle of a turn, which quitting the app ends.
	Working bool `json:"working,omitempty"`
}

// idleInApp: the session is open only because a desktop app has it loaded, and it is not
// in the middle of a turn. Such a session moves as it is now: a transfer only reads the
// copy it takes (in one read transaction where the agent keeps a database) and never
// writes the source's conversation, so whatever the app writes to it later (its next
// save, a new turn) stays with the copy left behind, as for an open root session.
func idleInApp(li agent.LiveInfo) bool {
	if li.State != agent.Live || !li.App || li.Status != "idle" {
		return false
	}
	for _, lp := range li.Procs {
		if !lp.App {
			return false // a terminal has it open too, where a prompt may come at any time
		}
	}
	return true
}

// appHold says whether quitting and reopening the agent's desktop app frees an open
// session on side's machine: the machine is this one, the agent has a desktop app hopsesh
// can drive, and every process that holds the session is the app's or a companion it may
// stop. ok false: something else holds it (an agy in a terminal), and restarting the app
// would not help.
func appHold(ctx context.Context, side Side, h agent.Host, li agent.LiveInfo) (app agent.DesktopApp, appPIDs, companions []int, ok bool) {
	if li.State != agent.Live || side.Machine == nil || !side.Machine.Local || h == nil {
		return app, nil, nil, false
	}
	ar, isApp := side.Module.(agent.AppRestarter)
	if !isApp {
		return app, nil, nil, false
	}
	if app, ok = ar.DesktopApp(h, side.Install); !ok {
		return app, nil, nil, false
	}
	if len(li.Procs) == 0 {
		// The agent cannot name the holders: restarting frees it only when it is the app's.
		return app, nil, nil, li.App
	}
	var names, commands map[int]string
	if pr := h.Procs(); pr != nil {
		pids := make([]int, 0, len(li.Procs))
		for _, lp := range li.Procs {
			pids = append(pids, lp.PID)
		}
		names, _ = pr.Names(ctx, pids)
		if pc, isPC := pr.(agent.ProcCommands); isPC {
			commands, _ = pc.Commands(ctx, pids)
		}
	}
	for _, lp := range li.Procs {
		n, c := names[lp.PID], commands[lp.PID]
		switch {
		case app.Owns != nil && app.Owns(n, c), app.Owns == nil && lp.App:
			// The app's own process, by its name and command line: not merely a process
			// the agent counts as an app's (an IDE's language server is not this app's).
			appPIDs = append(appPIDs, lp.PID)
		case app.Companion != nil && app.Companion(n, c):
			companions = append(companions, lp.PID)
		default:
			return app, nil, nil, false
		}
	}
	return app, appPIDs, companions, true
}

// addAppRestart records that app is quit and reopened around the transfer for a session
// it has open.
func (p *Plan) addAppRestart(side Side, app agent.DesktopApp, session string, appPIDs, companions []int, working bool) {
	id := side.Module.Spec().ID
	for i := range p.AppRestarts {
		r := &p.AppRestarts[i]
		if r.Agent == id && r.Machine == side.Machine.Name {
			r.Sessions = appendNew(r.Sessions, session)
			for _, pid := range appPIDs {
				r.AppPIDs = appendNewInt(r.AppPIDs, pid)
			}
			for _, pid := range companions {
				r.Companions = appendNewInt(r.Companions, pid)
			}
			r.Working = r.Working || working
			return
		}
	}
	p.AppRestarts = append(p.AppRestarts, AppRestart{Agent: id, App: app.Name, Machine: side.Machine.Name,
		Sessions: []string{session}, AppPIDs: slices.Clone(appPIDs), Companions: slices.Clone(companions), Working: working})
}

func appendNew(xs []string, x string) []string {
	if slices.Contains(xs, x) {
		return xs
	}
	return append(xs, x)
}

func appendNewInt(xs []int, x int) []int {
	if slices.Contains(xs, x) {
		return xs
	}
	return append(xs, x)
}

// restartAppNote is the plan's line for a session the app is quit and reopened for.
func restartAppNote(what, app string, working bool) string {
	s := fmt.Sprintf("%s is open in %s; hopsesh quits %s before the transfer and opens it again after (--restart-app)", what, app, app)
	if working {
		s += "; quitting it ends the turn it is in the middle of"
	}
	return s
}

// restartAppHint points a blocked open session at --restart-app, when that would free it.
func restartAppHint(what, app string) string {
	return fmt.Sprintf("%s is open in the %s desktop app; to let hopsesh quit %s, transfer, and open it again, pass --restart-app", what, app, app)
}

// liveChild is what an open sub-session (or fork) does to a tree transfer.
type liveChild int

const (
	childMoves  liveChild = iota // it moves (maybe after the app is restarted or it is stopped)
	childSkip                    // it is left out (--skip-live)
	childBlocks                  // the plan is blocked (a blocker the caller adds)
)

// liveChildGate decides for an open sub-session gn of the source's tree, in this order:
// --restart-app frees it when quitting the agent's desktop app does; --skip-live skips it
// as asked; one that is only loaded, idle, in a desktop app moves as it is now (a warning,
// see idleInApp); --stop-local quits one on this machine that the agent can stop; anything
// else blocks. srcHost may be nil.
func liveChildGate(ctx context.Context, p *Plan, in Input, opt Options, srcHost agent.Host, gn agent.GraphNodeSummary) liveChild {
	li := gn.Live
	sid := string(gn.Key.Session)
	what := fmt.Sprintf("sub-session %q (%s)", nonEmpty(gn.Title, sid), sid)
	app, appPIDs, companions, held := appHold(ctx, in.Source, srcHost, li)
	working := li.Status == "working" || li.Status == "busy"
	switch {
	case opt.RestartApp && held:
		p.addAppRestart(in.Source, app, what, appPIDs, companions, working)
		appendUniqueWarning(p, restartAppNote(what, app.Name, working))
		return childMoves
	case opt.SkipLive:
		return childSkip
	case idleInApp(li):
		appendUniqueWarning(p, fmt.Sprintf("%s is loaded in the desktop app on %s but idle: it moves as it is now, and anything the app adds to it later stays with the copy left behind", what, in.Source.Machine.Name))
		return childMoves
	case opt.StopLocal && !li.App && in.Source.Machine != nil && in.Source.Machine.Local && agent.Has(in.Source.Module, agent.CapStop):
		s := gn.Summary
		if s.Key.Session == "" {
			s.Key = gn.Key
		}
		if s.Key.Agent == "" {
			s.Key.Agent = in.Source.Module.Spec().ID
		}
		if s.Key.Profile == "" {
			s.Key.Profile = in.Source.Install.ProfileID()
		}
		p.StopSources = append(p.StopSources, s)
		appendUniqueWarning(p, fmt.Sprintf("%s is open on this machine; hopsesh quits it first (--stop-local)", what))
		return childMoves
	}
	if held {
		appendUniqueWarning(p, restartAppHint(what, app.Name))
	}
	return childBlocks
}

// stopSources quits the source's open sub-sessions --stop-local planned to (Plan.StopSources).
func stopSources(ctx context.Context, p *Plan, in Input, step func(string)) error {
	if len(p.StopSources) == 0 {
		return nil
	}
	stopper, ok := in.Source.Module.(agent.Stopper)
	if !ok {
		return fmt.Errorf("%s cannot quit an open session", in.Source.Module.Spec().Name)
	}
	h, err := in.Source.Machine.For(ctx, in.Source.Module.Spec(), in.Source.Install, nil)
	if err != nil {
		return err
	}
	for _, s := range p.StopSources {
		if step != nil {
			step(fmt.Sprintf("quitting the open sub-session %s", nonEmpty(s.Title, string(s.Key.Session))))
		}
		if err := stopper.Stop(ctx, h, in.Source.Install, s, 15*time.Second); err != nil {
			return fmt.Errorf("quitting the open sub-session %s: %w", s.Key.Session, err)
		}
	}
	return nil
}

// RefreshLive reads again whether the session and the copies at the target are open: after
// an app was quit (--restart-app), before planning again.
func RefreshLive(ctx context.Context, in *Input) error {
	if d, ok := in.Source.Module.(agent.LiveDetector); ok && in.Source.Machine != nil && in.Session.Key.Session != "" {
		h, err := in.Source.Machine.For(ctx, in.Source.Module.Spec(), in.Source.Install, nil)
		if err != nil {
			return err
		}
		live, err := d.Live(ctx, h, in.Source.Install, []agent.SessionID{in.Session.Key.Session})
		if err != nil {
			return err
		}
		in.Live = live[in.Session.Key.Session]
	}
	if len(in.Copies) == 0 {
		return nil
	}
	d, ok := in.Target.Module.(agent.LiveDetector)
	if !ok || in.Target.Machine == nil {
		return nil
	}
	h, err := in.Target.Machine.For(ctx, in.Target.Module.Spec(), in.Target.Install, nil)
	if err != nil {
		return err
	}
	ids := make([]agent.SessionID, 0, len(in.Copies))
	for _, c := range in.Copies {
		ids = append(ids, c.Summary.Key.Session)
	}
	live, err := d.Live(ctx, h, in.Target.Install, ids)
	if err != nil {
		return err
	}
	for i := range in.Copies {
		in.Copies[i].Live = live[in.Copies[i].Summary.Key.Session]
	}
	return nil
}

// hereCopy names the copy at the target in AppRestart.Sessions and in the plan's lines.
const hereCopy = "the copy of this session here"

// targetAppHold is appHold for a copy of the session at the target.
func targetAppHold(ctx context.Context, in Input, li agent.LiveInfo) (agent.DesktopApp, []int, []int, bool) {
	if li.State != agent.Live || in.Target.Machine == nil {
		return agent.DesktopApp{}, nil, nil, false
	}
	h, err := in.Target.Machine.For(ctx, in.Target.Module.Spec(), in.Target.Install, nil)
	if err != nil {
		return agent.DesktopApp{}, nil, nil, false
	}
	return appHold(ctx, in.Target, h, li)
}

// dropHereCopyRestart forgets the app restart (and its lines) for the copy at the target,
// once the plan no longer writes that copy (keep-both, a rollover).
func (p *Plan) dropHereCopyRestart() {
	kept := p.AppRestarts[:0]
	for _, r := range p.AppRestarts {
		r.Sessions = slices.DeleteFunc(r.Sessions, func(s string) bool { return s == hereCopy })
		if len(r.Sessions) > 0 {
			kept = append(kept, r)
		}
	}
	p.AppRestarts = kept
	if len(p.AppRestarts) == 0 {
		p.AppRestarts = nil
	}
	p.Warnings = slices.DeleteFunc(p.Warnings, func(w string) bool {
		return strings.HasPrefix(w, hereCopy+" is open in ")
	})
}

// appNames lists the apps of restarts, for a line ("Antigravity").
func appNames(rs []AppRestart) string {
	var names []string
	for _, r := range rs {
		names = appendNew(names, r.App)
	}
	return strings.Join(names, " and ")
}
