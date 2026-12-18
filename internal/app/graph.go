package app

import (
	"context"
	"sync"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func singleGraphSummary(e Entry) agent.GraphSummary {
	return agent.GraphSummary{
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
}

// DiscoverTree returns the session graph summary rooted at e. When the module
// does not implement GraphDiscoverer or the source host is unavailable (e.g. a
// cached listing), it returns a single-node summary containing only e.
func (a *App) DiscoverTree(ctx context.Context, inv *Inventory, e Entry, opts agent.GraphOptions) (agent.GraphSummary, error) {
	single := singleGraphSummary(e)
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

// DiscoverTreeSelected returns the session graph summary rooted at e, opening a
// scoped host handle for e.Machine on demand when inv is nil, cached, or detached
// (e.g. after an inventory snapshot has been closed or copied without transports).
func (a *App) DiscoverTreeSelected(ctx context.Context, inv *Inventory, e Entry, opts agent.GraphOptions) (agent.GraphSummary, error) {
	if e.Location.IsCloud() {
		return singleGraphSummary(e), nil
	}
	if !e.Cached && inv != nil {
		if src := inv.Machine(e.Machine); src != nil && src.host != nil {
			return a.DiscoverTree(ctx, inv, e, opts)
		}
	}
	mod, ok := a.Module(e.Agent)
	if !ok {
		return singleGraphSummary(e), nil
	}
	gd, ok := mod.(agent.GraphDiscoverer)
	if !ok {
		return singleGraphSummary(e), nil
	}
	m, err := a.accountMachine(ctx, e.Machine)
	if err != nil {
		return singleGraphSummary(e), err
	}
	defer m.Close()

	bh, err := m.For(ctx, mod.Spec(), agent.Install{}, nil)
	if err != nil {
		return singleGraphSummary(e), err
	}
	base, err := mod.Detect(ctx, bh)
	if err != nil {
		return singleGraphSummary(e), err
	}

	sin := base
	profID := e.Session.Key.Profile
	if profID != "" || mod.Spec().Accounts != nil {
		if installs, perr := a.profileInstalls(ctx, m, mod, base, false, true); perr == nil {
			for _, cand := range installs {
				if cand.ProfileID() == profID {
					sin = cand
					break
				}
			}
		}
	}
	if sin.ProfileID() != profID && e.Profile != nil && !e.Profile.Default && e.Profile.Root != "" {
		p := *e.Profile
		pinned := mod.Spec().PinMain(base, p.Root)
		pinned.Profile = &p
		if ph, perr := m.For(ctx, mod.Spec(), pinned, nil); perr == nil {
			if det, derr := mod.Detect(ctx, ph); derr == nil {
				pinned = det
			}
		}
		pinned.Profile = &p
		sin = pinned
	}

	h, err := m.For(ctx, mod.Spec(), sin, nil)
	if err != nil {
		return singleGraphSummary(e), err
	}
	lctx := a.limited(ctx)
	if e.Session.Path == "" {
		if listing, lerr := mod.List(lctx, h, sin); lerr == nil {
			for _, s := range listing.Sessions {
				s.Key.Profile = sin.ProfileID()
				if s.Key == e.Session.Key {
					e.Session = s
					break
				}
			}
		}
	}
	return gd.DiscoverGraph(lctx, h, sin, e.Session, opts)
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
