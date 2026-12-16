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

// GraphNodeDepths returns each node's tree depth derived from ParentID links,
// falling back to 0 for roots and guarding against cycles.
func GraphNodeDepths(nodes []agent.GraphNodeSummary) map[agent.SessionID]int {
	parentOf := make(map[agent.SessionID]agent.SessionID, len(nodes))
	for _, n := range nodes {
		if n.ParentID != "" {
			parentOf[n.Key.Session] = n.ParentID
		}
	}
	depths := make(map[agent.SessionID]int, len(nodes))
	for _, n := range nodes {
		if n.Depth > 0 {
			depths[n.Key.Session] = n.Depth
			continue
		}
		d := 0
		cur := n.Key.Session
		seen := map[agent.SessionID]bool{cur: true}
		for {
			p, ok := parentOf[cur]
			if !ok || p == "" || seen[p] {
				break
			}
			seen[p] = true
			d++
			cur = p
		}
		depths[n.Key.Session] = d
	}
	return depths
}

// DiscoverTreeSelected returns the session graph summary rooted at e, scanning
// e.Machine on demand when inv does not currently hold a live host handle (e.g.
// after an inventory snapshot has been closed or when e is cached).
func (a *App) DiscoverTreeSelected(ctx context.Context, inv *Inventory, e Entry, opts agent.GraphOptions) (agent.GraphSummary, error) {
	if !e.Location.IsCloud() && (e.Cached || inv == nil || inv.Machine(e.Machine) == nil || inv.Machine(e.Machine).host == nil) {
		fresh := a.Scan(ctx, ScanOptions{SkipGit: true, Hosts: []string{e.Machine}})
		defer fresh.Close()
		for _, cand := range fresh.Entries {
			if cand.Machine == e.Machine && cand.Session.Key == e.Session.Key {
				e = cand
				break
			}
		}
		return a.DiscoverTree(ctx, fresh, e, opts)
	}
	return a.DiscoverTree(ctx, inv, e, opts)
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
loop:
	for _, e := range entries {
		if ctx.Err() != nil {
			break loop
		}
		e := e
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break loop
		}
		wg.Add(1)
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
