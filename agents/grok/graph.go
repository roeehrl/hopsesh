package grok

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// GraphProfile describes Grok Build's subagent and side-chat fork graph support.
func (*Module) GraphProfile(agent.Install) ir.GraphProfile {
	return ir.GraphProfile{
		NativeSubagents:   true,
		WakeableSubagents: false,
		NativeForks:       true,
		PerChildAppend:    false,
		ParentFirst:       true,
		MaxDepth:          8,
	}
}

// DiscoverGraph discovers child subagents and native forks attached to root.
func (m *Module) DiscoverGraph(ctx context.Context, h agent.Host, in agent.Install, root agent.Summary, opts agent.GraphOptions) (agent.GraphSummary, error) {
	if err := versionGate(in); err != nil {
		return agent.GraphSummary{}, err
	}
	gs := agent.GraphSummary{
		Root: root.Key,
	}
	idx := readDaemonIndex(ctx, h, in)
	rootID := string(root.Key.Session)
	maxDepth := opts.MaxDepth
	if maxDepth <= 0 {
		maxDepth = 8
	}
	seen := map[string]bool{rootID: true}
	var walk func(parentID string, depth int)
	walk = func(parentID string, depth int) {
		if depth > maxDepth {
			return
		}
		if opts.IncludeChildren {
			for _, cid := range idx.childByParent[parentID] {
				if seen[cid] || idx.deletePending[cid] {
					continue
				}
				seen[cid] = true
				csum, ok := childSummaryFor(ctx, h, in, cid, idx)
				if !ok {
					continue
				}
				gs.Nodes = append(gs.Nodes, agent.GraphNodeSummary{
					Key:         csum.Key,
					ParentID:    agent.SessionID(parentID),
					RootID:      root.Key.Session,
					Edge:        ir.EdgeSubagent,
					Depth:       depth,
					Title:       csum.Title,
					Role:        "subagent",
					SpawnCallID: idx.toolByChild[cid],
					Workspace:   ir.WorkspaceRef{CWD: csum.CWD},
					Summary:     csum,
				})
				walk(cid, depth+1)
			}
		}
		if opts.IncludeForks {
			var forkIDs []string
			for fid, fp := range idx.forkParent {
				if fp == parentID && !seen[fid] && !idx.deletePending[fid] {
					forkIDs = append(forkIDs, fid)
				}
			}
			sort.Strings(forkIDs)
			for _, fid := range forkIDs {
				seen[fid] = true
				fsum, ok := childSummaryFor(ctx, h, in, fid, idx)
				if !ok {
					continue
				}
				gs.Nodes = append(gs.Nodes, agent.GraphNodeSummary{
					Key:       fsum.Key,
					ParentID:  agent.SessionID(parentID),
					RootID:    root.Key.Session,
					Edge:      ir.EdgeFork,
					Depth:     depth,
					Title:     fsum.Title,
					Role:      "fork",
					Workspace: ir.WorkspaceRef{CWD: fsum.CWD},
					Summary:   fsum,
				})
				walk(fid, depth+1)
			}
		}
	}
	walk(rootID, 1)

	// Discover shared notes under hopsesh/grok/trees/<root>/notes/.
	notesDir := h.Path().Join(in.Root(rootGrok), "hopsesh", string(id), "trees", rootID, "notes")
	if entries, err := h.FS().ReadDir(notesDir); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				gs.NotePaths = append(gs.NotePaths, h.Path().Join(notesDir, e.Name()))
			}
		}
		sort.Strings(gs.NotePaths)
	}
	return gs, nil
}

func childSummaryFor(ctx context.Context, h agent.Host, in agent.Install, cid string, idx daemonIndex) (agent.Summary, bool) {
	meta, _, merr := readMeta(h, in, cid)
	if merr != nil {
		if _, _, _, derr := readSessionMetaFromDB(ctx, h, in, cid); derr != nil {
			return agent.Summary{}, false
		}
	}
	subCount := countDescendants(cid, idx.childByParent)
	sum, err := buildSummary(ctx, h, in, cid, meta, idx.configs[cid].WorkspacePaths, subCount, idx.forkParent[cid])
	if err != nil {
		return agent.Summary{}, false
	}
	return sum, true
}

// ReadGraph lifts root and all discovered children into an ir.SessionGraph.
func (m *Module) ReadGraph(ctx context.Context, h agent.Host, in agent.Install, root agent.Summary, cursors map[agent.SessionID]ir.Cursor, opts agent.GraphOptions) (ir.SessionGraph, error) {
	var gs agent.GraphSummary
	var err error
	if opts.Summary != nil {
		gs = *opts.Summary
	} else {
		gs, err = m.DiscoverGraph(ctx, h, in, root, opts)
		if err != nil {
			return ir.SessionGraph{}, err
		}
	}
	total := 1 + len(gs.Nodes)
	if opts.Progress != nil {
		opts.Progress(0, total, root.Title)
	}
	rootSeg, err := m.Read(ctx, h, in, root, cursors[root.Key.Session])
	if err != nil {
		return ir.SessionGraph{}, err
	}
	g := ir.SessionGraph{
		RootID: string(root.Key.Session),
		Nodes: []ir.SessionNode{{
			ID:        string(root.Key.Session),
			RootID:    string(root.Key.Session),
			Title:     root.Title,
			Workspace: ir.WorkspaceRef{CWD: root.CWD},
			Segment:   rootSeg,
		}},
	}
	done := 1
	if opts.Progress != nil {
		opts.Progress(done, total, root.Title)
	}
	for _, ch := range gs.Nodes {
		if err := ctx.Err(); err != nil {
			return ir.SessionGraph{}, err
		}
		if opts.Skip[string(ch.Summary.Key.Session)] {
			done++
			if opts.Progress != nil {
				opts.Progress(done, total, ch.Summary.Title)
			}
			continue
		}
		seg, rerr := m.Read(ctx, h, in, ch.Summary, cursors[ch.Summary.Key.Session])
		if rerr != nil {
			return ir.SessionGraph{}, rerr
		}
		g.Nodes = append(g.Nodes, ir.SessionNode{
			ID:          string(ch.Summary.Key.Session),
			ParentID:    string(ch.ParentID),
			RootID:      string(root.Key.Session),
			Edge:        ch.Edge,
			Depth:       ch.Depth,
			Name:        ch.Name,
			Title:       ch.Title,
			Role:        ch.Role,
			TypeName:    ch.TypeName,
			SpawnCallID: ch.SpawnCallID,
			Workspace:   ch.Workspace,
			Segment:     seg,
		})
		done++
		if opts.Progress != nil {
			opts.Progress(done, total, ch.Summary.Title)
		}
	}
	for _, np := range gs.NotePaths {
		data, nerr := h.FS().ReadFile(np, ir.CeilingRecordBytes)
		if nerr != nil {
			continue
		}
		name := h.Path().Base(np)
		g.Notes = append(g.Notes, ir.SharedArtifact{
			Name:    name,
			RelPath: name,
			Content: data,
		})
	}
	return g, nil
}

// WriteChild materializes a child subagent or fork session as a native Grok Build
// session.sqlite + meta.json with lineage recorded in its hopsesh convfile header.
func (m *Module) WriteChild(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	if req.Mode != ir.WriteNew {
		return ir.WriteResult{}, fmt.Errorf("%w: hopsesh does not append to existing Grok Build child sessions", agent.ErrUnsupported)
	}
	sid := writtenID(req)
	if sid == "" {
		sid = m.NewSessionID(in, req.Header.Created)
	}
	rootID := req.RootID
	parentID := req.ParentID
	forkParent := req.ForkFromID
	if req.Edge == ir.EdgeFork {
		if forkParent == "" {
			forkParent = parentID
		}
		parentID = ""
		rootID = ""
	}
	cf, err := renderConvFile(req, sid, rootID, parentID, "", forkParent, 0, req.Header.Created)
	if err != nil {
		return ir.WriteResult{}, err
	}
	return m.placeAndInstallConvFile(ctx, h, in, cf)
}

// FinalizeGraph writes any shared notes under hopsesh/grok/trees/<root>/notes/.
func (*Module) FinalizeGraph(_ context.Context, h agent.Host, in agent.Install, rootKey agent.SessionKey, _ []agent.WrittenChild, notes []ir.SharedArtifact) error {
	if len(notes) == 0 {
		return nil
	}
	dir := h.Path().Join(in.Root(rootGrok), "hopsesh", string(id), "trees", string(rootKey.Session), "notes")
	for _, n := range notes {
		name := strings.TrimSpace(n.Name)
		if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			continue
		}
		if err := h.FS().WriteFile(h.Path().Join(dir, name), n.Content, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// VerifyNativeFork confirms a fork session shares parent lineage cleanly.
func (m *Module) VerifyNativeFork(ctx context.Context, h agent.Host, in agent.Install, parent, child agent.Summary) ([]agent.NativeInheritance, error) {
	if child.NativeParent != parent.Key.Session {
		return nil, fmt.Errorf("the Grok Build session %s is not a native fork of %s", child.Key.Session, parent.Key.Session)
	}
	pSeg, err := m.Read(ctx, h, in, parent, ir.Cursor{})
	if err != nil {
		return nil, err
	}
	cSeg, err := m.Read(ctx, h, in, child, ir.Cursor{})
	if err != nil {
		return nil, err
	}
	var out []agent.NativeInheritance
	limit := min(len(pSeg.Nodes), len(cSeg.Nodes))
	for i := range limit {
		if pSeg.Nodes[i].ID != cSeg.Nodes[i].ID {
			break
		}
		pa, ca := "", ""
		if pSeg.Nodes[i].Native != nil {
			pa = pSeg.Nodes[i].Native.Anchor
		}
		if cSeg.Nodes[i].Native != nil {
			ca = cSeg.Nodes[i].Native.Anchor
		}
		out = append(out, agent.NativeInheritance{
			ParentAnchor: pa,
			ChildAnchor:  ca,
			Hash:         string(pSeg.Nodes[i].ID),
		})
	}
	return out, nil
}
