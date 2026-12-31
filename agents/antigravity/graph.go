package antigravity

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

type subagentSidecarJSON struct {
	ConversationID     string `json:"conversationId"`
	SubagentDescriptor struct {
		TypeName string `json:"typeName"`
		Role     string `json:"role"`
	} `json:"subagentDescriptor"`
	State          string   `json:"state"`
	SpawnStepIndex int      `json:"spawnStepIndex"`
	WorkspaceUris  []string `json:"workspaceUris,omitempty"`
}

// GraphProfile describes Antigravity's native subagent capabilities.
func (*Module) GraphProfile(agent.Install) ir.GraphProfile {
	return ir.GraphProfile{
		NativeSubagents:   true,
		WakeableSubagents: true,
		NativeForks:       false,
		PerChildAppend:    false,
		ParentFirst:       false,
		MaxDepth:          4,
	}
}

// DiscoverGraph discovers a root Antigravity conversation's child subagent conversations
// recursively (via trajectory_metadata_blob parent/root ids, conversation_summaries.db
// parent links, and brain/<parent>/.system_generated/subagents/<child>.json descriptors),
// optional hopsesh fork links, and shared notes under trees/<rootID>/notes/.
func (m *Module) DiscoverGraph(ctx context.Context, h agent.Host, in agent.Install, root agent.Summary, opts agent.GraphOptions) (agent.GraphSummary, error) {
	if err := versionGate(in); err != nil {
		return agent.GraphSummary{}, err
	}
	if _, err := sqlOf(h); err != nil {
		return singleGraphSummary(root), nil
	}

	st, err := locate(h, in, root.Key.Session)
	if err != nil {
		return agent.GraphSummary{}, err
	}
	convs, err := conversations(h, st)
	if err != nil {
		return agent.GraphSummary{}, err
	}
	rootID := string(root.Key.Session)
	if convs[rootID] == nil {
		return agent.GraphSummary{}, fmt.Errorf("%w: no Antigravity conversation %s", agent.ErrNotFound, root.Key.Session)
	}

	rows := summaries(ctx, h, st)
	annos := annotationInfos(h, st)

	readCache := map[string]conv{}
	readErrors := map[string]error{}
	loadConv := func(sid string) (conv, bool) {
		if c, ok := readCache[sid]; ok {
			return c, true
		}
		if _, failed := readErrors[sid]; failed {
			return conv{}, false
		}
		c, rerr := readConv(ctx, h, st.db(h, sid))
		if rerr != nil {
			readErrors[sid] = rerr
			return conv{}, false
		}
		readCache[sid] = c
		return c, true
	}

	parentOf := map[string]string{}
	rootOf := map[string]string{}
	for _, sid := range sortedIDs(convs) {
		if r, ok := rows[sid]; ok && r.ID != "" {
			if r.Parent != "" {
				parentOf[sid] = r.Parent
			}
			// Always read full metadata if it's root, a child, or missing parent info when
			// cache may not record subagent metadata yet.
			if sid != rootID && r.Parent == "" && !r.child() {
				continue
			}
		}
		if c, ok := loadConv(sid); ok {
			if c.Trajectory.ParentID != "" {
				parentOf[sid] = c.Trajectory.ParentID
			}
			if c.Trajectory.RootID != "" {
				rootOf[sid] = c.Trajectory.RootID
			}
		}
	}

	// Load brain sidecar descriptors for each parent encountered.
	sidecarByParentChild := map[string]map[string]subagentSidecarJSON{}
	loadSidecars := func(parentID string) map[string]subagentSidecarJSON {
		if m, ok := sidecarByParentChild[parentID]; ok {
			return m
		}
		out := map[string]subagentSidecarJSON{}
		dir := h.Path().Join(st.Dir, "brain", parentID, ".system_generated", "subagents")
		entries, err := h.FS().ReadDir(dir)
		if err == nil {
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
					continue
				}
				b, rerr := h.FS().ReadFile(h.Path().Join(dir, e.Name()), 16<<20)
				if rerr != nil {
					continue
				}
				var sc subagentSidecarJSON
				if json.Unmarshal(b, &sc) == nil {
					cid := sc.ConversationID
					if cid == "" {
						cid = strings.TrimSuffix(e.Name(), ".json")
						sc.ConversationID = cid
					}
					if cid != "" {
						out[cid] = sc
					}
				}
			}
		}
		sidecarByParentChild[parentID] = out
		return out
	}

	// Build parent -> sorted direct child IDs index.
	childrenByParent := map[string][]string{}
	addChildEdge := func(p, child string) {
		if p == "" || child == "" || p == child || convs[child] == nil {
			return
		}
		if !slices.Contains(childrenByParent[p], child) {
			childrenByParent[p] = append(childrenByParent[p], child)
		}
	}
	for _, sid := range sortedIDs(convs) {
		if p := parentOf[sid]; p != "" {
			addChildEdge(p, sid)
		} else if rootOf[sid] == rootID && sid != rootID {
			addChildEdge(rootID, sid)
		}
	}

	// Seed child edges from brain sidecars recursively starting from rootID so
	// conversations without cached summary parent rows are still discovered.
	walkSidecars := func() {
		visited := map[string]bool{rootID: true}
		q := []string{rootID}
		for len(q) > 0 {
			pid := q[0]
			q = q[1:]
			sidecars := loadSidecars(pid)
			var scIDs []string
			for cid := range sidecars {
				if convs[cid] != nil {
					scIDs = append(scIDs, cid)
				}
			}
			slices.Sort(scIDs)
			for _, cid := range scIDs {
				addChildEdge(pid, cid)
			}
			for _, cid := range childrenByParent[pid] {
				if !visited[cid] {
					visited[cid] = true
					q = append(q, cid)
				}
			}
		}
	}
	walkSidecars()

	countDescendants := func(start string) int {
		seenDesc := map[string]bool{start: true}
		q := []string{start}
		for len(q) > 0 {
			cur := q[0]
			q = q[1:]
			for _, c := range childrenByParent[cur] {
				if !seenDesc[c] {
					seenDesc[c] = true
					q = append(q, c)
				}
			}
		}
		return len(seenDesc) - 1
	}

	// Fallback when summaries cache has rows with empty parent_conversation_id / nesting
	// and sidecars did not account for all expected subagents.
	if opts.IncludeChildren && root.Subagents > 0 && countDescendants(rootID) < root.Subagents {
		added := false
		for _, sid := range sortedIDs(convs) {
			if sid == rootID {
				continue
			}
			if _, ok := readCache[sid]; ok {
				continue
			}
			if _, failed := readErrors[sid]; failed {
				continue
			}
			if c, ok := loadConv(sid); ok {
				if c.Trajectory.ParentID != "" {
					addChildEdge(c.Trajectory.ParentID, sid)
					added = true
				} else if c.Trajectory.RootID == rootID {
					addChildEdge(rootID, sid)
					added = true
				}
			}
		}
		if added {
			walkSidecars()
		}
	}

	// Also surface root-sidecar, tree-manifest, and lineage fork links if requested.
	forkLinks := map[string][]string{}
	if opts.IncludeForks {
		for _, fl := range readTreeForkIDs(h, in, root.Key.Session) {
			if fl != rootID && convs[fl] != nil && !slices.Contains(forkLinks[rootID], fl) {
				forkLinks[rootID] = append(forkLinks[rootID], fl)
			}
		}
		for _, fl := range readLineageForkIDs(h, in, root.Key.Session, convs) {
			if fl != rootID && convs[fl] != nil && !slices.Contains(forkLinks[rootID], fl) {
				forkLinks[rootID] = append(forkLinks[rootID], fl)
			}
		}
	}

	rootConv, _ := loadConv(rootID)
	rootRow := rows[rootID]
	rootSubCount := len(childrenByParent[rootID])
	rootSum := summaryOf(h, in, convs[rootID], rootRow, rootConv, readAnnotation(h, st, rootID, annos), rootSubCount)
	if rootSum.Title == "" && root.Title != "" {
		rootSum.Title = root.Title
	}
	rootWS := workspaceFromTrajectory(h, rootConv, rootSum.CWD, subagentSidecarJSON{})
	if rootWS.CWD == "" {
		rootWS.CWD = nonEmptyStr(rootSum.CWD, root.CWD)
	}
	if rootSum.CWD == "" {
		rootSum.CWD = rootWS.CWD
	}

	nodes := []agent.GraphNodeSummary{{
		Key:       rootSum.Key,
		RootID:    root.Key.Session,
		Depth:     0,
		Title:     rootSum.Title,
		Workspace: rootWS,
		Summary:   rootSum,
	}}

	seen := map[string]bool{rootID: true}
	if opts.IncludeChildren || opts.IncludeForks {
		type edgeCandidate struct {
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

			var candidates []edgeCandidate
			if opts.IncludeChildren {
				sidecars := loadSidecars(curID)
				for _, cid := range childrenByParent[curID] {
					candidates = append(candidates, edgeCandidate{id: cid, edge: ir.EdgeSubagent})
				}
				var scIDs []string
				for cid := range sidecars {
					if !slices.Contains(childrenByParent[curID], cid) {
						scIDs = append(scIDs, cid)
					}
				}
				slices.Sort(scIDs)
				for _, cid := range scIDs {
					if convs[cid] != nil {
						candidates = append(candidates, edgeCandidate{id: cid, edge: ir.EdgeSubagent})
					}
				}
			}
			if opts.IncludeForks {
				var flIDs = slices.Clone(forkLinks[curID])
				slices.Sort(flIDs)
				for _, fl := range flIDs {
					candidates = append(candidates, edgeCandidate{id: fl, edge: ir.EdgeFork})
				}
			}

			sidecars := sidecarByParentChild[curID]
			for _, cand := range candidates {
				cid := cand.id
				if seen[cid] || convs[cid] == nil {
					continue
				}
				seen[cid] = true
				c, _ := loadConv(cid)
				row := rows[cid]
				sc := sidecars[cid]
				childCount := len(childrenByParent[cid])
				csum := summaryOf(h, in, convs[cid], row, c, readAnnotation(h, st, cid, annos), childCount)
				ws := workspaceFromTrajectory(h, c, csum.CWD, sc)
				if ws.CWD == "" {
					ws.CWD = csum.CWD
				}
				if csum.CWD == "" {
					csum.CWD = ws.CWD
				}
				role := firstNonEmptyStr(sc.SubagentDescriptor.Role, c.Trajectory.SubagentRole)
				typeName := firstNonEmptyStr(sc.SubagentDescriptor.TypeName, c.Trajectory.SubagentType)
				title := firstNonEmptyStr(csum.Title, role, typeName, cid)
				csum.Title = title
				status := firstNonEmptyStr(runStatus(row.Status), sidecarRunStatus(sc.State))
				depth := cur.Depth + 1
				if c.Trajectory.Nesting > depth && cand.edge != ir.EdgeFork {
					depth = c.Trajectory.Nesting
				}

				nodes = append(nodes, agent.GraphNodeSummary{
					Key:       csum.Key,
					ParentID:  cur.Key.Session,
					RootID:    root.Key.Session,
					Edge:      cand.edge,
					Depth:     depth,
					Name:      role,
					Title:     title,
					Role:      role,
					TypeName:  typeName,
					Status:    status,
					Workspace: ws,
					Summary:   csum,
				})
				queue = append(queue, len(nodes)-1)
			}
		}
	}

	if len(opts.OnlyChildren) > 0 {
		nodes = filterGraphNodes(nodes, opts.OnlyChildren)
	}

	// Probe Live() once across all selected nodes.
	ids := make([]agent.SessionID, 0, len(nodes))
	for _, n := range nodes {
		ids = append(ids, n.Key.Session)
	}
	if liveMap, err := m.Live(ctx, h, in, ids); err == nil {
		for i := range nodes {
			nodes[i].Live = liveMap[nodes[i].Key.Session]
			if li := &nodes[i].Live; li.State == agent.Live && li.Status == "" {
				// The summaries cache has no row for it (a subagent): its sidecar says.
				switch nodes[i].Status {
				case "idle":
					li.Status = "idle"
				case "busy", "working":
					li.Status = "working"
				}
			}
		}
	}

	return agent.GraphSummary{
		Root:      rootSum.Key,
		Nodes:     nodes,
		NotePaths: discoverSharedNotePaths(h, in, root.Key.Session),
	}, nil
}

// ReadGraph lifts an entire Antigravity session graph (root, subagents, optional forks,
// and shared notes) into IR, reading each node from its own cursor.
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
			opts.Progress(i+1, total, firstNonEmptyStr(gn.Title, gn.Name, string(gn.Key.Session)))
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

	notesRoot := sharedNotesDir(h, in, root.Key.Session)
	var notes []ir.SharedArtifact
	maxRead := ir.LimitsFrom(ctx).NativeFileBytes
	for _, np := range gs.NotePaths {
		b, err := h.FS().ReadFile(np, maxRead)
		if err != nil {
			continue
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(np, notesRoot), h.Path().Sep())
		rel = strings.ReplaceAll(rel, `\`, "/")
		if rel == "" {
			rel = path.Base(strings.ReplaceAll(np, `\`, "/"))
		}
		notes = append(notes, ir.SharedArtifact{
			Name:    path.Base(rel),
			RelPath: rel,
			Content: b,
		})
	}

	g := ir.SessionGraph{
		RootID: string(gs.Root.Session),
		Nodes:  nodes,
		Notes:  notes,
	}
	if err := g.Validate(); err != nil {
		return ir.SessionGraph{}, err
	}
	return g, nil
}

// WriteChild writes a child subagent or fork conversation into agy's store.
func (m *Module) WriteChild(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	if req.Edge != ir.EdgeFork && req.ParentID != "" && !uuidRE(req.ParentID) {
		return ir.WriteResult{}, fmt.Errorf("antigravity parent id %q is not a UUID", req.ParentID)
	}
	if req.RootID != "" && !uuidRE(req.RootID) {
		return ir.WriteResult{}, fmt.Errorf("antigravity root id %q is not a UUID", req.RootID)
	}
	return m.Write(ctx, h, in, req)
}

// FinalizeGraph writes Antigravity's native .system_generated/subagents/<child>.json
// descriptors for each non-fork child so manage_subagents & send_message can discover and
// wake children, writes shared notes under trees/<rootID>/notes/, and drops any stale
// conversation_summaries.db cache.
func (m *Module) FinalizeGraph(ctx context.Context, h agent.Host, in agent.Install, rootKey agent.SessionKey, children []agent.WrittenChild, notes []ir.SharedArtifact) error {
	sts := stores(h, in)
	if len(sts) == 0 {
		return fmt.Errorf("antigravity: no store root configured")
	}
	st := sts[0]
	if found, err := locate(h, in, rootKey.Session); err == nil {
		st = found
	}
	for idx, child := range children {
		if child.Edge == ir.EdgeFork {
			continue
		}
		parentID := string(child.ParentID)
		if parentID == "" {
			parentID = string(rootKey.Session)
		}
		desc := subagentSidecarJSON{
			ConversationID: string(child.TargetID),
			State:          "SUBAGENT_STATE_ALIVE",
			SpawnStepIndex: idx + 1,
		}
		desc.SubagentDescriptor.TypeName = firstNonEmptyStr(child.TypeName, "general")
		desc.SubagentDescriptor.Role = firstNonEmptyStr(child.Role, child.Name, child.Title, string(child.TargetID))
		if child.CWD != "" {
			desc.WorkspaceUris = []string{fileURI(h, child.CWD)}
		}
		b, err := json.Marshal(desc)
		if err != nil {
			return err
		}
		sidecar := h.Path().Join(st.Dir, "brain", parentID, ".system_generated", "subagents", string(child.TargetID)+".json")
		if child.Unchanged {
			if _, err := h.FS().Stat(sidecar); err == nil {
				continue
			}
		}
		if err := h.FS().WriteFile(sidecar, b, 0o600); err != nil {
			return fmt.Errorf("writing subagent descriptor %s: %w", sidecar, err)
		}
	}

	root := in.Root(rootGemini)
	for _, note := range notes {
		rel := strings.TrimPrefix(path.Clean(strings.ReplaceAll(note.RelPath, `\`, "/")), "/")
		if rel == "" || rel == "." || strings.HasPrefix(rel, "../") {
			continue
		}
		dst := h.Path().Join(append([]string{root, "hopsesh", string(id), "trees", string(rootKey.Session), "notes"}, strings.Split(rel, "/")...)...)
		if err := h.FS().WriteFile(dst, note.Content, 0o600); err != nil {
			return fmt.Errorf("writing shared note %s: %w", dst, err)
		}
	}

	if sq, ok := agent.HostSQL(h); ok {
		if mk, ok := sq.(agent.SQLMaker); ok {
			_ = mk.RemoveDB(ctx, st.summariesDB(h))
		}
	}
	return nil
}

func singleGraphSummary(root agent.Summary) agent.GraphSummary {
	return agent.GraphSummary{
		Root: root.Key,
		Nodes: []agent.GraphNodeSummary{{
			Key:       root.Key,
			RootID:    root.Key.Session,
			Title:     root.Title,
			Workspace: ir.WorkspaceRef{CWD: root.CWD, GitBranch: root.GitBranch},
			Summary:   root,
		}},
	}
}

func workspaceFromTrajectory(h agent.Host, c conv, fallbackCWD string, sc subagentSidecarJSON) ir.WorkspaceRef {
	var ws ir.WorkspaceRef
	ws.GitBranch = c.Trajectory.Branch
	seen := map[string]bool{}
	add := func(u string) {
		p := uriPath(h, u)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		if ws.CWD == "" {
			ws.CWD = p
		} else {
			ws.AddedDirs = append(ws.AddedDirs, p)
		}
	}
	for _, u := range c.Trajectory.Workspaces {
		add(u)
	}
	for _, u := range sc.WorkspaceUris {
		add(u)
	}
	if ws.CWD == "" {
		ws.CWD = fallbackCWD
	}
	return ws
}

func sharedNotesDir(h agent.Host, in agent.Install, rootID agent.SessionID) string {
	return h.Path().Join(in.Root(rootGemini), "hopsesh", string(id), "trees", string(rootID), "notes")
}

func discoverSharedNotePaths(h agent.Host, in agent.Install, rootID agent.SessionID) []string {
	rootDir := sharedNotesDir(h, in, rootID)
	var out []string
	var walk func(dir string)
	walk = func(dir string) {
		entries, err := h.FS().ReadDir(dir)
		if err != nil {
			return
		}
		slices.SortFunc(entries, func(a, b fs.FileInfo) int { return cmp.Compare(a.Name(), b.Name()) })
		for _, e := range entries {
			p := h.Path().Join(dir, e.Name())
			if e.IsDir() {
				walk(p)
			} else if e.Mode().IsRegular() {
				out = append(out, p)
			}
		}
	}
	walk(rootDir)
	return out
}

func readLineageForkIDs(h agent.Host, in agent.Install, rootID agent.SessionID, convs map[string]*dbFile) []string {
	type linDoc struct {
		Family   string `json:"family"`
		Branch   string `json:"branch"`
		Branches []struct {
			ID     string `json:"id"`
			Parent string `json:"parent"`
		} `json:"branches"`
	}
	readLin := func(sid string) (linDoc, bool) {
		b, err := h.FS().ReadFile(anchorOf(h, in, agent.SessionID(sid))+".hopsesh.json", ir.CeilingLineageBytes)
		if err != nil {
			return linDoc{}, false
		}
		var doc linDoc
		if json.Unmarshal(b, &doc) != nil || doc.Family == "" || doc.Branch == "" {
			return linDoc{}, false
		}
		return doc, true
	}
	rootLin, ok := readLin(string(rootID))
	if !ok {
		return nil
	}
	rootParents := make(map[string]string, len(rootLin.Branches))
	for _, b := range rootLin.Branches {
		if b.ID != "" && b.Parent != "" {
			rootParents[b.ID] = b.Parent
		}
	}
	var out []string
	for _, cid := range sortedIDs(convs) {
		if cid == string(rootID) {
			continue
		}
		cLin, ok := readLin(cid)
		if !ok || cLin.Family != rootLin.Family || cLin.Branch == rootLin.Branch {
			continue
		}
		parents := make(map[string]string, len(rootParents)+len(cLin.Branches))
		for k, v := range rootParents {
			parents[k] = v
		}
		for _, b := range cLin.Branches {
			if b.ID != "" && b.Parent != "" {
				parents[b.ID] = b.Parent
			}
		}
		cur := cLin.Branch
		seen := map[string]bool{}
		for cur != "" && !seen[cur] {
			seen[cur] = true
			if cur == rootLin.Branch {
				out = append(out, cid)
				break
			}
			cur = parents[cur]
		}
	}
	return out
}

func readTreeForkIDs(h agent.Host, in agent.Install, rootID agent.SessionID) []string {
	b, err := h.FS().ReadFile(anchorOf(h, in, rootID)+".hopsesh-tree.json", ir.CeilingLineageBytes)
	if err != nil {
		return nil
	}
	var tm struct {
		Nodes []struct {
			Edge     ir.EdgeKind `json:"edge"`
			Replicas []struct {
				Key        agent.SessionKey  `json:"key"`
				ReplacedBy *agent.SessionKey `json:"replacedBy"`
			} `json:"replicas"`
		} `json:"nodes"`
	}
	if json.Unmarshal(b, &tm) != nil {
		return nil
	}
	var out []string
	for _, n := range tm.Nodes {
		if n.Edge != ir.EdgeFork {
			continue
		}
		for _, r := range n.Replicas {
			if r.ReplacedBy == nil && r.Key.Agent == id && r.Key.Profile == in.ProfileID() && r.Key.Session != "" {
				out = append(out, string(r.Key.Session))
			}
		}
	}
	return out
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

func sidecarRunStatus(state string) string {
	switch state {
	case "SUBAGENT_STATE_ALIVE":
		return "idle"
	case "SUBAGENT_STATE_RUNNING":
		return "busy"
	}
	return ""
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func nonEmptyStr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
