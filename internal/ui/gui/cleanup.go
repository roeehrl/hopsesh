package gui

import (
	"context"
	"time"

	"github.com/roeehrl/hopsesh/internal/app"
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
