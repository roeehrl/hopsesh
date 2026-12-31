package opencode

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// GraphProfile describes OpenCode's native parent_id subagent hierarchy and fork_session_id
// links. OpenCode cannot append to an existing session, so updates create replacement
// rollover copies and require parents to be imported before children.
func (*Module) GraphProfile(agent.Install) ir.GraphProfile {
	return ir.GraphProfile{
		NativeSubagents:   true,
		WakeableSubagents: false,
		NativeForks:       true,
		PerChildAppend:    false,
		ParentFirst:       true,
		MaxDepth:          4,
	}
}

// DiscoverGraph discovers a root OpenCode session's child sessions (recursively via
// session_v2.parent_id or /api/session fallback plus active tree-manifest child links when
// a parent rolled over), optional native or tree-manifest forks, and shared notes under
// {data}/hopsesh/opencode/trees/<rootID>/notes/.
func (m *Module) DiscoverGraph(ctx context.Context, h agent.Host, in agent.Install, root agent.Summary, opts agent.GraphOptions) (agent.GraphSummary, error) {
	rows, err := m.allRows(ctx, h, in)
	if err != nil {
		if notRun(err) {
			return m.discoverPlacedGraph(ctx, h, in, root, opts), nil
		}
		return agent.GraphSummary{}, err
	}

	titles := customTitles(ctx, h, in)
	byID := make(map[string]listed, len(rows))
	subChildren := map[string][]string{}
	forkChildren := map[string][]string{}
	for _, r := range rows {
		byID[r.ID] = r
		if r.ParentID != "" && r.ParentID != r.ID {
			subChildren[r.ParentID] = append(subChildren[r.ParentID], r.ID)
		} else if r.ForkSessionID != "" && r.ForkSessionID != r.ID {
			forkChildren[r.ForkSessionID] = append(forkChildren[r.ForkSessionID], r.ID)
		}
	}

	rootID := string(root.Key.Session)
	rootRow, hasRoot := byID[rootID]
	if !hasRoot {
		return agent.GraphSummary{}, fmt.Errorf("%w: no OpenCode session %s", agent.ErrNotFound, root.Key.Session)
	}

	// Sort child slices deterministically by creation time then ID.
	sortChildIDs := func(m map[string][]string) {
		for p, kids := range m {
			slices.SortFunc(kids, func(a, b string) int {
				if ca, cb := byID[a].Created, byID[b].Created; ca != cb {
					return cmp.Compare(ca, cb)
				}
				return cmp.Compare(a, b)
			})
			m[p] = kids
		}
	}
	sortChildIDs(subChildren)
	sortChildIDs(forkChildren)

	// Merge active child/fork replicas recorded in hopsesh's tree manifest beside root so
	// untouched children on prior imports stay attached after a rollover, and forks are found.
	manifestKids, manifestForks := readTreeLinks(h, in, root.Key.Session)
	if opts.IncludeChildren {
		for _, cid := range manifestKids {
			r, ok := byID[cid]
			if cid != rootID && ok && !slices.Contains(subChildren[rootID], cid) {
				if r.ParentID == "" || byID[r.ParentID].ID == "" {
					subChildren[rootID] = append(subChildren[rootID], cid)
				}
			}
		}
	}
	if opts.IncludeForks {
		for _, fid := range manifestForks {
			r, ok := byID[fid]
			if fid != rootID && ok && !slices.Contains(forkChildren[rootID], fid) {
				if r.ForkSessionID == "" || byID[r.ForkSessionID].ID == "" {
					forkChildren[rootID] = append(forkChildren[rootID], fid)
				}
			}
		}
	}

	summarizeRow := func(r listed) agent.Summary {
		subCount := len(family(subChildren, r.ID))
		sum := summaryOf(h, in, r, subCount)
		if r.HasTitle && titles[r.ID] == r.Title && sum.TitleSource == "generated" {
			sum.TitleSource = "custom"
		}
		if sum.Title == "" {
			sum.Title = r.ID
		}
		return sum
	}

	rootSum := summarizeRow(rootRow)
	if rootSum.CWD == "" {
		rootSum.CWD = root.CWD
	}

	nodes := []agent.GraphNodeSummary{{
		Key:       rootSum.Key,
		RootID:    rootSum.Key.Session,
		Depth:     0,
		Title:     rootSum.Title,
		Workspace: ir.WorkspaceRef{CWD: rootSum.CWD},
		Summary:   rootSum,
	}}

	seen := map[string]bool{rootID: true}
	if opts.IncludeChildren || opts.IncludeForks {
		type candidate struct {
			id   string
			edge ir.EdgeKind
		}
		queue := []int{0}
		for len(queue) > 0 {
			curIdx := queue[0]
			queue = queue[1:]
			cur := nodes[curIdx]
			if opts.MaxDepth > 0 && cur.Depth >= opts.MaxDepth {
				continue
			}
			curID := string(cur.Key.Session)

			var candidates []candidate
			if opts.IncludeChildren {
				for _, cid := range subChildren[curID] {
					candidates = append(candidates, candidate{id: cid, edge: ir.EdgeSubagent})
				}
			}
			if opts.IncludeForks {
				for _, fid := range forkChildren[curID] {
					candidates = append(candidates, candidate{id: fid, edge: ir.EdgeFork})
				}
			}

			for _, cand := range candidates {
				cid := cand.id
				if seen[cid] {
					continue
				}
				r, ok := byID[cid]
				if !ok {
					continue
				}
				seen[cid] = true
				csum := summarizeRow(r)
				if csum.CWD == "" {
					csum.CWD = cur.Workspace.CWD
				}
				nodes = append(nodes, agent.GraphNodeSummary{
					Key:       csum.Key,
					ParentID:  cur.Key.Session,
					RootID:    rootSum.Key.Session,
					Edge:      cand.edge,
					Depth:     cur.Depth + 1,
					Name:      r.Agent,
					Title:     firstNonEmptyStr(csum.Title, cid),
					Role:      r.Agent,
					Workspace: ir.WorkspaceRef{CWD: csum.CWD},
					Summary:   csum,
				})
				queue = append(queue, len(nodes)-1)
			}
		}
	}

	if len(opts.OnlyChildren) > 0 {
		nodes = filterGraphNodes(nodes, opts.OnlyChildren)
	}

	ids := make([]agent.SessionID, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.Key.Session)
	}
	if liveMap, lerr := m.Live(ctx, h, in, ids); lerr == nil {
		for i := range nodes {
			nodes[i].Live = liveMap[nodes[i].Key.Session]
		}
	}

	return agent.GraphSummary{
		Root:      rootSum.Key,
		Nodes:     nodes,
		NotePaths: discoverSharedNotePaths(h, in, rootSum.Key.Session),
	}, nil
}

// ReadGraph lifts an entire OpenCode session graph (root, child subagent sessions, optional
// forks, and shared notes) into IR, reading each node from its own cursor.
func (m *Module) ReadGraph(ctx context.Context, h agent.Host, in agent.Install, root agent.Summary, cursors map[agent.SessionID]ir.Cursor, opts agent.GraphOptions) (ir.SessionGraph, error) {
	var gs agent.GraphSummary
	if opts.Summary != nil {
		gs = *opts.Summary
	} else {
		var err error
		gs, err = m.DiscoverGraph(ctx, h, in, root, opts)
		if err != nil {
			return ir.SessionGraph{}, err
		}
	}
	nodes := make([]ir.SessionNode, 0, len(gs.Nodes))
	total := len(gs.Nodes)
	for i, gn := range gs.Nodes {
		if err := ctx.Err(); err != nil {
			return ir.SessionGraph{}, err
		}
		if i > 0 && opts.Skip[string(gn.Key.Session)] {
			continue
		}
		if opts.Progress != nil {
			label := gn.Title
			if label == "" {
				label = gn.Name
			}
			if label == "" {
				label = string(gn.Key.Session)
			}
			opts.Progress(i+1, total, label)
		}
		var from ir.Cursor
		if cursors != nil {
			from = cursors[gn.Key.Session]
		}
		seg, err := m.Read(ctx, h, in, gn.Summary, from)
		if err != nil {
			return ir.SessionGraph{}, fmt.Errorf("reading %s: %w", gn.Key.Session, err)
		}
		nodes = append(nodes, ir.SessionNode{
			ID:           string(gn.Key.Session),
			ParentID:     string(gn.ParentID),
			RootID:       string(gs.Root.Session),
			Edge:         gn.Edge,
			Depth:        gn.Depth,
			Name:         gn.Name,
			Title:        gn.Title,
			Role:         gn.Role,
			TypeName:     gn.TypeName,
			Status:       gn.Status,
			StatusDetail: gn.StatusDetail,
			SpawnCallID:  gn.SpawnCallID,
			Workspace:    gn.Workspace,
			Segment:      seg,
		})
	}

	notesRoot := sharedNotesDir(h, in, gs.Root.Session)
	var notes []ir.SharedArtifact
	maxRead := ir.LimitsFrom(ctx).NativeFileBytes
	for _, np := range gs.NotePaths {
		b, err := h.FS().ReadFile(np, maxRead)
		if err != nil {
			continue
		}
		rel, ok := h.Path().Rel(notesRoot, np)
		if !ok {
			rel = h.Path().Base(np)
		}
		rel = strings.ReplaceAll(rel, `\`, "/")
		notes = append(notes, ir.SharedArtifact{
			RelPath: rel,
			Name:    h.Path().Base(np),
			Content: b,
		})
	}

	return ir.SessionGraph{
		RootID: string(gs.Root.Session),
		Nodes:  nodes,
		Notes:  notes,
	}, nil
}

// WriteChild imports a new OpenCode child or fork session.
func (m *Module) WriteChild(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	return m.Write(ctx, h, in, req)
}

// FinalizeGraph writes shared artifacts into {data}/hopsesh/opencode/trees/<rootID>/notes/.
func (m *Module) FinalizeGraph(_ context.Context, h agent.Host, in agent.Install, rootKey agent.SessionKey, _ []agent.WrittenChild, notes []ir.SharedArtifact) error {
	if in.Root(rootData) == "" || len(notes) == 0 {
		return nil
	}
	base := sharedNotesDir(h, in, rootKey.Session)
	for _, note := range notes {
		rel := strings.TrimPrefix(path.Clean(strings.ReplaceAll(note.RelPath, `\`, "/")), "/")
		if rel == "" || rel == "." || strings.HasPrefix(rel, "../") {
			continue
		}
		dst := h.Path().Join(append([]string{base}, strings.Split(rel, "/")...)...)
		if err := h.FS().WriteFile(dst, note.Content, 0o600); err != nil {
			return fmt.Errorf("writing shared note %s: %w", dst, err)
		}
	}
	return nil
}

func (m *Module) allRows(ctx context.Context, h agent.Host, in agent.Install) ([]listed, error) {
	r, ok, err := openSQL(ctx, h, in)
	if ok {
		if err == nil {
			rows, rerr := r.list(ctx)
			if rerr == nil {
				return rows, nil
			}
			err = rerr
		}
		if errors.Is(err, agent.ErrNotInstalled) {
			return nil, fmt.Errorf("%w: OpenCode has no session database", agent.ErrNotFound)
		}
		if !readUnsupported(err) {
			return nil, err
		}
	}
	all, err := apiSessions(ctx, h, probeService(ctx, h))
	if err != nil {
		return nil, err
	}
	rows := make([]listed, 0, len(all))
	for _, s := range all {
		rows = append(rows, listed{session: s})
	}
	return rows, nil
}

func (m *Module) discoverPlacedGraph(ctx context.Context, h agent.Host, in agent.Install, root agent.Summary, opts agent.GraphOptions) agent.GraphSummary {
	rootSum := root
	if rootSum.Key.Agent == "" {
		rootSum.Key.Agent = id
	}
	if rootSum.Key.Profile == "" {
		rootSum.Key.Profile = in.ProfileID()
	}
	if rootSum.Path == "" {
		rootSum.Path = anchorOf(h, in, rootSum.Key.Session)
	}
	nodes := []agent.GraphNodeSummary{{
		Key:       rootSum.Key,
		RootID:    rootSum.Key.Session,
		Depth:     0,
		Title:     rootSum.Title,
		Workspace: ir.WorkspaceRef{CWD: rootSum.CWD},
		Summary:   rootSum,
	}}
	if opts.IncludeChildren {
		dir := strings.TrimSuffix(anchorOf(h, in, rootSum.Key.Session), ".jsonl") + ".children"
		if entries, err := h.FS().ReadDir(dir); err == nil {
			slices.SortFunc(entries, func(a, b fs.FileInfo) int { return cmp.Compare(a.Name(), b.Name()) })
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
					continue
				}
				cidStr := strings.TrimSuffix(e.Name(), ".jsonl")
				if cidStr == "" || cidStr == string(rootSum.Key.Session) {
					continue
				}
				childPath := h.Path().Join(dir, e.Name())
				csum := agent.Summary{
					Key:   sessionKey(in, cidStr),
					Path:  childPath,
					CWD:   rootSum.CWD,
					Title: cidStr,
				}
				var role string
				if sess, _, rerr := readFile(ctx, h, childPath); rerr == nil {
					if d := nativeDir(h, sess.Directory); d != "" {
						csum.CWD = d
					}
					if !untitled(sess) {
						csum.Title = sess.Title
						csum.TitleSource = "custom"
					}
					role = sess.Agent
				}
				nodes = append(nodes, agent.GraphNodeSummary{
					Key:       csum.Key,
					ParentID:  rootSum.Key.Session,
					RootID:    rootSum.Key.Session,
					Edge:      ir.EdgeSubagent,
					Depth:     1,
					Name:      role,
					Title:     firstNonEmptyStr(csum.Title, cidStr),
					Role:      role,
					Workspace: ir.WorkspaceRef{CWD: csum.CWD},
					Summary:   csum,
				})
			}
		}
	}
	if len(opts.OnlyChildren) > 0 {
		nodes = filterGraphNodes(nodes, opts.OnlyChildren)
	}
	return agent.GraphSummary{
		Root:      rootSum.Key,
		Nodes:     nodes,
		NotePaths: discoverSharedNotePaths(h, in, rootSum.Key.Session),
	}
}

func sharedNotesDir(h agent.Host, in agent.Install, rootID agent.SessionID) string {
	return h.Path().Join(in.Root(rootData), "hopsesh", string(id), "trees", string(rootID), "notes")
}

func isNoteRel(sid agent.SessionID, rel string) (string, bool) {
	prefix := "hopsesh/" + string(id) + "/trees/" + string(sid) + "/notes/"
	rest, ok := strings.CutPrefix(rel, prefix)
	if !ok || rest == "" {
		return "", false
	}
	return rest, true
}

func discoverSharedNotePaths(h agent.Host, in agent.Install, rootID agent.SessionID) []string {
	var out []string
	base := sharedNotesDir(h, in, rootID)
	walkRegularFiles(h.FS(), h.Path(), base, "", func(rel string, _ int64) {
		if rel != "" {
			out = append(out, h.Path().Join(append([]string{base}, strings.Split(rel, "/")...)...))
		}
	})
	return out
}

func walkRegularFiles(fsys agent.FS, pa agent.Path, dir, relRoot string, emit func(rel string, size int64)) {
	entries, err := fsys.ReadDir(dir)
	if err != nil {
		return
	}
	slices.SortFunc(entries, func(a, b fs.FileInfo) int { return cmp.Compare(a.Name(), b.Name()) })
	for _, e := range entries {
		rel := e.Name()
		if relRoot != "" {
			rel = path.Join(relRoot, e.Name())
		}
		full := pa.Join(dir, e.Name())
		if e.IsDir() {
			walkRegularFiles(fsys, pa, full, rel, emit)
			continue
		}
		if e.Mode().IsRegular() {
			emit(rel, e.Size())
		}
	}
}

func readTreeLinks(h agent.Host, in agent.Install, rootID agent.SessionID) (children []string, forks []string) {
	b, err := h.FS().ReadFile(anchorOf(h, in, rootID)+".hopsesh-tree.json", ir.CeilingLineageBytes)
	if err != nil {
		return nil, nil
	}
	var tm struct {
		RootFamily string `json:"rootFamily"`
		Nodes      []struct {
			NodeFamily string      `json:"nodeFamily"`
			Edge       ir.EdgeKind `json:"edge"`
			Replicas   []struct {
				Key        agent.SessionKey  `json:"key"`
				ReplacedBy *agent.SessionKey `json:"replacedBy"`
			} `json:"replicas"`
		} `json:"nodes"`
	}
	if json.Unmarshal(b, &tm) != nil {
		return nil, nil
	}
	for _, n := range tm.Nodes {
		if n.NodeFamily == tm.RootFamily {
			continue
		}
		for _, rep := range n.Replicas {
			if rep.ReplacedBy != nil || rep.Key.Agent != id || rep.Key.Profile != in.ProfileID() || rep.Key.Session == "" {
				continue
			}
			sid := string(rep.Key.Session)
			if n.Edge == ir.EdgeFork {
				if !slices.Contains(forks, sid) {
					forks = append(forks, sid)
				}
			} else if !slices.Contains(children, sid) {
				children = append(children, sid)
			}
		}
	}
	return children, forks
}

func filterGraphNodes(nodes []agent.GraphNodeSummary, selectors []string) []agent.GraphNodeSummary {
	if len(nodes) == 0 {
		return nil
	}
	byID := make(map[agent.SessionID]agent.GraphNodeSummary, len(nodes))
	for _, n := range nodes {
		byID[n.Key.Session] = n
	}
	keep := map[agent.SessionID]bool{nodes[0].Key.Session: true}
	matches := func(n agent.GraphNodeSummary) bool {
		sid := string(n.Key.Session)
		for _, sel := range selectors {
			sel = strings.TrimSpace(sel)
			if sel == "" {
				continue
			}
			if sid == sel || strings.EqualFold(n.Name, sel) || strings.EqualFold(n.Title, sel) ||
				strings.EqualFold(n.Role, sel) || (len(sel) >= 4 && strings.HasPrefix(sid, sel)) {
				return true
			}
		}
		return false
	}
	for _, n := range nodes[1:] {
		if matches(n) {
			cur := n.Key.Session
			for cur != "" && !keep[cur] {
				keep[cur] = true
				cur = byID[cur].ParentID
			}
		}
	}
	out := make([]agent.GraphNodeSummary, 0, len(nodes))
	for _, n := range nodes {
		if keep[n.Key.Session] {
			out = append(out, n)
		}
	}
	return out
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
