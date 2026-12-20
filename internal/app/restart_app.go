package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/roeehrl/hopsesh/internal/core/appctl"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// applyRestartingApps carries out a plan whose sessions a desktop app has open
// (--restart-app, move.Plan.AppRestarts): it quits the apps and stops their companions,
// waits for them to go, reads again what is open, plans again from that, applies the new
// plan, and opens the apps again, also when the transfer fails. The new plan must still be
// the same kind of transfer into the same folder, with nothing open any more.
func (a *App) applyRestartingApps(ctx context.Context, p *move.Plan, in move.Input, progress func(string)) (*move.Result, error) {
	targets := make([]appctl.Target, 0, len(p.AppRestarts))
	for _, r := range p.AppRestarts {
		targets = append(targets, appctl.Target{App: r.App, AppPIDs: r.AppPIDs, Companions: r.Companions, Same: sameHolder(ctx, in, r)})
	}
	ctl := a.AppControl
	if ctl == nil {
		ctl = appctl.System{}
	}
	var res *move.Result
	err := appctl.Restart{Ctl: ctl, Timeout: a.AppQuitTimeout, Progress: progress}.Around(ctx, targets, func(ctx context.Context) error {
		if err := move.RefreshLive(ctx, &in); err != nil {
			return fmt.Errorf("reading again what is open: %w", err)
		}
		opt := p.Options
		opt.OperationID = p.OperationID
		fresh, err := move.Build(ctx, in, opt)
		if err != nil {
			return err
		}
		if len(fresh.AppRestarts) > 0 {
			var open []string
			for _, r := range fresh.AppRestarts {
				open = append(open, r.App+" still has "+strings.Join(r.Sessions, ", ")+" open")
			}
			return fmt.Errorf("%s after it was quit; nothing was transferred", strings.Join(open, "; "))
		}
		if len(fresh.Blockers) > 0 {
			return fmt.Errorf("%w: %s", move.ErrBlocked, strings.Join(fresh.Blockers, "; "))
		}
		if fresh.Kind != p.Kind || fresh.Target.CWD != p.Target.CWD || fresh.Placement.Key.Agent != p.Placement.Key.Agent {
			return fmt.Errorf("the transfer changed while %s quit; nothing was transferred: review a fresh plan", appNamesOf(p.AppRestarts))
		}
		*p = *fresh
		res, err = move.Apply(ctx, p, in, move.Env{StateDir: a.StateDir, Audit: a.Audit, Progress: progress, Step: a.Steps})
		return err
	})
	return res, err
}

// sameHolder says a process number the plan saw is still the app's own process or its
// companion (not another program that got the number since), by its name and command
// line now: what the app restart may stop.
func sameHolder(ctx context.Context, in move.Input, r move.AppRestart) func(context.Context, int) bool {
	var side move.Side
	switch {
	case in.Target.Module != nil && in.Target.Module.Spec().ID == r.Agent && in.Target.Machine != nil && in.Target.Machine.Name == r.Machine:
		side = in.Target
	case in.Source.Module != nil && in.Source.Module.Spec().ID == r.Agent && in.Source.Machine != nil && in.Source.Machine.Name == r.Machine:
		side = in.Source
	default:
		return func(context.Context, int) bool { return false }
	}
	h, err := side.Machine.For(ctx, side.Module.Spec(), side.Install, nil)
	if err != nil || h.Procs() == nil {
		return func(context.Context, int) bool { return false }
	}
	ar, ok := side.Module.(agent.AppRestarter)
	if !ok {
		return func(context.Context, int) bool { return false }
	}
	app, ok := ar.DesktopApp(h, side.Install)
	if !ok {
		return func(context.Context, int) bool { return false }
	}
	return func(ctx context.Context, pid int) bool {
		names, _ := h.Procs().Names(ctx, []int{pid})
		var command string
		if pc, ok := h.Procs().(agent.ProcCommands); ok {
			cmds, _ := pc.Commands(ctx, []int{pid})
			command = cmds[pid]
		}
		name := names[pid]
		if name == "" && command == "" {
			return false // gone, or cannot be told: left alone
		}
		return (app.Owns != nil && app.Owns(name, command)) || (app.Companion != nil && app.Companion(name, command))
	}
}

func appNamesOf(rs []move.AppRestart) string {
	var names []string
	for _, r := range rs {
		dup := false
		for _, n := range names {
			dup = dup || n == r.App
		}
		if !dup {
			names = append(names, r.App)
		}
	}
	return strings.Join(names, " and ")
}
