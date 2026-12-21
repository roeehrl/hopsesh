package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Copies whose transcript is gone. An agent (or its desktop app) can delete a session's
// transcript and leave hopsesh's files beside it: Claude Desktop does when a session is
// deleted there. The lineage left behind still says which conversation the copy was, so
// cleanup offers those files with the family's other copies, and a copy named by its id
// is found from them even though no listing shows it any more.

// RelationGone is the relation of a copy whose transcript was deleted: only hopsesh's files are left.
const RelationGone = "transcript-gone"

// goneCopy is a copy whose transcript is gone, found from the hopsesh files left of it.
type goneCopy struct {
	machine   string
	agentName string
	in        agent.Install
	key       agent.SessionKey
	paths     []string
	lin       *lineage.Manifest
	replica   lineage.ReplicaID
}

// goneCopies lists the copies whose transcript is gone on the machines inv reached. Only a
// copy whose lineage names it is listed: other files are never offered.
func (a *App) goneCopies(ctx context.Context, inv *Inventory) []goneCopy {
	var out []goneCopy
	for _, m := range inv.Machines {
		if m == nil || m.host == nil {
			continue
		}
		fsys, err := m.host.FS(ctx)
		if err != nil {
			continue
		}
		for _, as := range m.Agents {
			byKey := map[agent.SessionKey]*goneCopy{}
			var order []agent.SessionKey
			for _, s := range as.Strays {
				if !s.Gone || s.Moved != "" {
					continue
				}
				k := agent.SessionKey{Agent: as.Agent, Profile: as.Install.ProfileID(), Session: s.Session}
				g := byKey[k]
				if g == nil {
					g = &goneCopy{machine: m.Name, agentName: as.Name, in: as.Install, key: k}
					byKey[k] = g
					order = append(order, k)
				}
				g.paths = append(g.paths, s.Path)
				if main, ok := strings.CutSuffix(s.Path, lineage.Suffix); ok {
					if lin, err := lineage.Read(fsys, main, a.Cfg.History.Limits()); err == nil && lin != nil {
						g.lin = lin
					}
				}
			}
			for _, k := range order {
				g := byKey[k]
				if g.lin == nil {
					continue
				}
				for _, r := range g.lin.Replicas {
					if r.Key.Agent == k.Agent && r.Key.Session == k.Session && r.Location == m.Name {
						g.replica = r.ID
						if r.Line == g.lin.Branch {
							break
						}
					}
				}
				if g.replica == "" {
					for _, r := range g.lin.Replicas {
						if r.Key.Agent == k.Agent && r.Key.Session == k.Session {
							g.replica = r.ID
							break
						}
					}
				}
				if g.replica != "" {
					out = append(out, *g)
				}
			}
		}
	}
	return out
}

// findGone is the copy with a deleted transcript that r names: by its id, or the prefix of
// one.
func (a *App) findGone(ctx context.Context, inv *Inventory, r Ref) (goneCopy, error) {
	q := strings.ToLower(r.Query)
	var exact, prefix []goneCopy
	for _, g := range a.goneCopies(ctx, inv) {
		if (r.Machine != "" && r.Machine != g.machine) || (r.Agent != "" && r.Agent != g.key.Agent) {
			continue
		}
		id := strings.ToLower(string(g.key.Session))
		switch {
		case id == q:
			exact = append(exact, g)
		case q != "" && strings.HasPrefix(id, q):
			prefix = append(prefix, g)
		}
	}
	for _, set := range [][]goneCopy{exact, prefix} {
		switch len(set) {
		case 0:
			continue
		case 1:
			return set[0], nil
		}
		var names []string
		for _, g := range set {
			names = append(names, g.machine+":"+g.key.String())
		}
		return goneCopy{}, fmt.Errorf("%w: %s", ErrAmbiguous, strings.Join(names, ", "))
	}
	return goneCopy{}, fmt.Errorf("%w: no session matches %q", agent.ErrNotFound, r.Query)
}

// goneDestination is the copy with a deleted transcript that named moved on to, through
// copies that are still there.
func (a *App) goneDestination(ctx context.Context, inv *Inventory, named Entry) (goneCopy, bool) {
	e := named
	for range 32 {
		d := e.Departure
		if d == nil || d.Status == "forked" || d.Cloud != "" {
			return goneCopy{}, false
		}
		if next, ok := findEntryExact(inv, d.Machine, d.Key); ok {
			e = next
			continue
		}
		k, err := agent.ParseKey(d.Key)
		if err != nil {
			return goneCopy{}, false
		}
		for _, g := range a.goneCopies(ctx, inv) {
			if g.machine == d.Machine && g.key.Agent == k.Agent && g.key.Session == k.Session {
				return g, true
			}
		}
		return goneCopy{}, false
	}
	return goneCopy{}, false
}

// entry is the gone copy as an inventory entry: its lineage, no transcript.
func (g goneCopy) entry() Entry {
	return Entry{Machine: g.machine, Agent: g.key.Agent, AgentName: g.agentName, Session: agent.Summary{Key: g.key}, Lineage: g.lin}
}

// item is the gone copy as a cleanup item: its hopsesh files are archived (or deleted).
func (g goneCopy) item(mode string) CleanupCopy {
	branch := ""
	for _, r := range g.lin.Replicas {
		if r.ID == g.replica {
			branch = r.Line
		}
	}
	return CleanupCopy{
		ID: g.machine + ":" + g.key.String(), Kind: "gone", Machine: g.machine, Agent: g.key.Agent, AgentName: g.agentName,
		Key: g.key.String(), Branch: branch, Relation: RelationGone, Files: len(g.paths), Action: mode,
		Reason: "its transcript was deleted; only hopsesh's lineage files are left",
		gone:   &g,
	}
}

// replicaOf reports whether lin names e as one of its copies: same session on the same
// machine (endpoint and installation, when both are known).
func (a *App) replicaOf(inv *Inventory, lin *lineage.Manifest, e Entry) (lineage.Replica, bool) {
	if lin == nil {
		return lineage.Replica{}, false
	}
	m := inv.Machine(e.Machine)
	endpoint, binding := "", ""
	if m != nil && m.host != nil {
		endpoint = m.host.Facts.Endpoint
		if in, ok := m.InstallProfile(e.Agent, e.Session.Key.Profile); ok {
			binding = in.BindingID()
		}
	}
	for _, r := range lin.Replicas {
		if r.Key.Agent != e.Session.Key.Agent || r.Key.Session != e.Session.Key.Session {
			continue
		}
		if endpoint != "" && r.Endpoint != "" && r.Endpoint != endpoint {
			continue
		}
		if endpoint == "" && r.Location != e.Machine {
			continue
		}
		if binding != "" && r.Binding != "" && r.Binding != binding {
			continue
		}
		return r, true
	}
	return lineage.Replica{}, false
}

// PlanGoneCopyCleanup plans cleaning up after a copy whose transcript was deleted, named by
// r. Nothing continues the conversation any more, so its other copies are taken only with
// force; the deleted copy's own files are kept while any of them stays, so the copy can
// still be named.
func (a *App) PlanGoneCopyCleanup(ctx context.Context, inv *Inventory, r Ref, o CopyCleanupOptions) (*CopyCleanupPlan, error) {
	if inv == nil {
		return nil, errors.New("no inventory available; refresh first")
	}
	g, err := a.findGone(ctx, inv, r)
	if err != nil {
		return nil, err
	}
	return a.planCleanup(ctx, inv, g.entry(), g.entry(), &g, o)
}

// cleanupGone archives (or deletes) the hopsesh files left of a copy whose transcript is
// gone.
func (a *App) cleanupGone(ctx context.Context, inv *Inventory, j *journal.Journal, g *goneCopy, del bool) error {
	m := inv.Machine(g.machine)
	if m == nil || m.host == nil {
		return errors.New(g.machine + " was not reached")
	}
	if m.host.IsSnapshot() {
		return errors.New("a snapshot is not changed")
	}
	fsys, err := m.host.FS(ctx)
	if err != nil {
		return err
	}
	for _, p := range g.paths {
		if err := cleanupPathAllowed(p, g.in, m.Local); err != nil {
			return err
		}
	}
	j.AddKey(g.key)
	pa := m.host.Path()
	for _, p := range g.paths {
		if del {
			if _, err := removeTree(fsys, pa, p); err != nil {
				return fmt.Errorf("removing %s: %w", p, err)
			}
			continue
		}
		if _, err := j.Archive(fsys, g.machine, p, m.Local); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("archiving %s: %w", p, err)
		}
	}
	return nil
}
