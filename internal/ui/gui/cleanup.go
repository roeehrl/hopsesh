package gui

import (
	"context"
	"errors"
	"time"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// DeleteOldCopy permanently deletes a moved-out old copy and retires its return
// slot on the active copy's lineage manifest so future move-backs start cleanly.
func (a *App) DeleteOldCopy(machine, key string, force bool) (*app.DeleteOldCopyResult, error) {
	doneSelection := a.beginSelection()
	defer doneSelection()
	core := a.snapshot()
	a.mu.Lock()
	e, err := a.find(machine, key)
	inv := a.inv
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	inv, e, err = a.selectionInventory(ctx, core, inv, e)
	if err != nil {
		return nil, err
	}
	return core.DeleteOldCopy(ctx, inv, e.Machine, e.Session.Key.String(), app.DeleteOldCopyOptions{Force: force})
}

// PlanCleanup is what cleaning up the old copies of a session would do; nothing changes.
// It scans every allowed machine afresh, as hopsesh cleanup does: copies may be anywhere,
// and a copy whose transcript was deleted is found from the lineage left of it.
func (a *App) PlanCleanup(machine, key string, del, force bool) (*app.CopyCleanupPlan, error) {
	inv, plan, err := a.planCleanup(machine, key, del, force)
	if inv != nil {
		inv.Close()
	}
	return plan, err
}

// CleanupCopies plans the cleanup again on a fresh scan and carries it out.
func (a *App) CleanupCopies(machine, key string, del, force bool) (*app.CopyCleanupResult, error) {
	doneSelection := a.beginSelection()
	defer doneSelection()
	inv, plan, err := a.planCleanup(machine, key, del, force)
	if inv != nil {
		defer inv.Close()
	}
	if err != nil {
		return nil, err
	}
	if plan.Actionable() == 0 {
		return &app.CopyCleanupResult{Mode: plan.Mode}, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	return a.snapshot().CleanupCopies(ctx, inv, plan, app.CopyCleanupOptions{Delete: del, Force: force})
}

func (a *App) planCleanup(machine, key string, del, force bool) (*app.Inventory, *app.CopyCleanupPlan, error) {
	core := a.snapshot()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	inv := core.Scan(ctx, app.ScanOptions{NoCache: true, SkipGit: true})
	opts := app.CopyCleanupOptions{Delete: del, Force: force}
	k, err := agent.ParseKey(key)
	if err != nil {
		return inv, nil, err
	}
	ref := app.Ref{Machine: machine, Agent: k.Agent, Profile: k.Profile, Query: string(k.Session)}
	named, err := inv.Find(ref)
	if errors.Is(err, agent.ErrNotFound) {
		plan, gerr := core.PlanGoneCopyCleanup(ctx, inv, ref, opts)
		if gerr == nil || !errors.Is(gerr, agent.ErrNotFound) {
			return inv, plan, gerr
		}
	}
	if err != nil {
		return inv, nil, err
	}
	plan, err := core.PlanCopyCleanup(ctx, inv, named, opts)
	return inv, plan, err
}
