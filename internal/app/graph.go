package app

import (
	"context"
	"sync"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// DiscoverTree returns the session graph summary rooted at e. When the module
// does not implement GraphDiscoverer or the source host is unavailable (e.g. a
// cached listing), it returns a single-node summary containing only e.
func (a *App) DiscoverTree(ctx context.Context, inv *Inventory, e Entry, opts agent.GraphOptions) (agent.GraphSummary, error) {
	single := agent.GraphSummary{
		Root: e.Session.Key,
		Nodes: []agent.GraphNodeSummary{{
			Key:       e.Session.Key,
			RootID:    e.Session.Key.Session,
			Title:     e.Session.Title,
			Workspace: ir.WorkspaceRef{CWD: e.Session.CWD, GitBranch: e.Session.GitBranch, WorktreeRoot: e.Session.WorktreeRoot},
			Summary:   e.Session,
			Live:      e.Live,
		}},
	}
	if inv == nil || e.Location.IsCloud() {
		return single, nil
	}
	src := inv.Machine(e.Machine)
	if src == nil || src.host == nil {
		return single, nil
	}
	mod, ok := a.Module(e.Agent)
	if !ok {
		return single, nil
	}
	gd, ok := mod.(agent.GraphDiscoverer)
	if !ok {
		return single, nil
	}
	sin, ok := src.InstallProfile(e.Agent, e.Session.Key.Profile)
	if !ok {
		return single, nil
	}
	h, err := src.host.For(ctx, mod.Spec(), sin, nil)
	if err != nil {
		return single, err
	}
	ctx = a.limited(ctx)
	return gd.DiscoverGraph(ctx, h, sin, e.Session, opts)
}

// DiscoverTrees discovers session graphs for all entries concurrently, keyed by
// EntryIdentity(e.Machine, e.Session.Key.String()).
func (a *App) DiscoverTrees(ctx context.Context, inv *Inventory, entries []Entry, opts agent.GraphOptions) map[string]agent.GraphSummary {
	out := make(map[string]agent.GraphSummary, len(entries))
	if len(entries) == 0 {
		return out
	}
	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		sem = make(chan struct{}, 8)
	)
	for _, e := range entries {
		e := e
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			tr, err := a.DiscoverTree(ctx, inv, e, opts)
			if err != nil {
				return
			}
			key := EntryIdentity(e.Machine, e.Session.Key.String())
			mu.Lock()
			out[key] = tr
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out
}
