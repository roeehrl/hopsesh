package claude

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

type desktopSessionMeta struct {
	SessionID    string `json:"sessionId"`
	CLISessionID string `json:"cliSessionId"`
	Title        string `json:"title"`
	CWD          string `json:"cwd"`
	OriginCWD    string `json:"originCwd"`
	IsArchived   bool   `json:"isArchived"`
	SpawnedFrom  *struct {
		SessionID   string `json:"sessionId"`
		TaskID      string `json:"taskId"`
		Title       string `json:"title"`
		SideSession bool   `json:"sideSession"`
		UserFork    bool   `json:"userFork"`
		Name        string `json:"name"`
	} `json:"spawnedFrom"`
	StartChain *struct {
		FirstSessionID string `json:"firstSessionId"`
		Depth          int    `json:"depth"`
	} `json:"startChain"`
	WorkedBranches  []string `json:"workedBranches"`
	PostTurnSummary *struct {
		StatusCategory string          `json:"status_category"`
		StatusDetail   string          `json:"status_detail"`
		NeedsAction    json.RawMessage `json:"needs_action"`
	} `json:"postTurnSummary"`
	SessionPermissionUpdates []struct {
		Type        string   `json:"type"`
		Directories []string `json:"directories"`
	} `json:"sessionPermissionUpdates"`
}

type desktopIndex struct {
	byDesktopID map[string]desktopSessionMeta
	byCLIID     map[string]desktopSessionMeta
	children    map[string][]desktopSessionMeta // keyed by spawnedFrom.sessionId
}

type subagentMetaJSON struct {
	AgentType   string `json:"agentType"`
	Description string `json:"description"`
	ToolUseID   string `json:"toolUseId"`
	SpawnDepth  int    `json:"spawnDepth"`
}

type teamConfigJSON struct {
	LeadSessionID string `json:"leadSessionId"`
	Members       []struct {
		Name      string `json:"name"`
		AgentID   string `json:"agentId"`
		AgentType string `json:"agentType"`
		SessionID string `json:"sessionId"`
		CWD       string `json:"cwd"`
		Title     string `json:"title"`
	} `json:"members"`
}

func useDesktopStore(h agent.Host, in agent.Install) bool {
	if in.Profile != nil && !in.Profile.Default {
		return false
	}
	if userConfigDir(h) == "" && in.NativeDefaultRoot != "" && in.Root(home) != "" && in.Root(home) != in.NativeDefaultRoot {
		return false
	}
	return h.Facts().Home != ""
}

type cachedDesktopFile struct {
	size    int64
	modTime time.Time
	meta    desktopSessionMeta
	valid   bool
}

type desktopFileCache struct {
	mu    sync.Mutex
	files map[string]cachedDesktopFile
}

func newDesktopFileCache() *desktopFileCache {
	return &desktopFileCache{files: map[string]cachedDesktopFile{}}
}

func (c *desktopFileCache) get(key string, size int64, modTime time.Time) (desktopSessionMeta, bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.files[key]
	if !ok || e.size != size || !e.modTime.Equal(modTime) {
		return desktopSessionMeta{}, false, false
	}
	return e.meta, e.valid, true
}

func (c *desktopFileCache) put(key string, size int64, modTime time.Time, meta desktopSessionMeta, valid bool) {
	c.mu.Lock()
	c.files[key] = cachedDesktopFile{size: size, modTime: modTime, meta: meta, valid: valid}
	c.mu.Unlock()
}

func (m *Module) loadDesktopIndex(ctx context.Context, h agent.Host, in agent.Install) desktopIndex {
	idx := desktopIndex{
		byDesktopID: map[string]desktopSessionMeta{},
		byCLIID:     map[string]desktopSessionMeta{},
		children:    map[string][]desktopSessionMeta{},
	}
	if !useDesktopStore(h, in) {
		return idx
	}
	pa, fsys := h.Path(), h.FS()
	sessRoot := pa.Join(desktopData(h, h.Facts()), "claude-code-sessions")
	accts, err := fsys.ReadDir(sessRoot)
	if err != nil {
		return idx
	}
	for _, a := range accts {
		if ctx.Err() != nil {
			return idx
		}
		if !a.IsDir() {
			continue
		}
		acctDir := pa.Join(sessRoot, a.Name())
		orgs, err := fsys.ReadDir(acctDir)
		if err != nil {
			continue
		}
		for _, o := range orgs {
			if ctx.Err() != nil {
				return idx
			}
			if !o.IsDir() {
				continue
			}
			orgDir := pa.Join(acctDir, o.Name())
			files, err := fsys.ReadDir(orgDir)
			if err != nil {
				continue
			}
			for _, f := range files {
				if ctx.Err() != nil {
					return idx
				}
				if f.IsDir() || !strings.HasPrefix(f.Name(), "local_") || !strings.HasSuffix(f.Name(), ".json") {
					continue
				}
				fullPath := pa.Join(orgDir, f.Name())
				cacheKey := h.Facts().Machine + "\x00" + fullPath
				var (
					meta  desktopSessionMeta
					valid bool
					hit   bool
				)
				if m != nil && m.desk != nil {
					meta, valid, hit = m.desk.get(cacheKey, f.Size(), f.ModTime())
				}
				if !hit {
					b, err := fsys.ReadFile(fullPath, 64<<20)
					if err != nil {
						continue
					}
					valid = json.Unmarshal(b, &meta) == nil && meta.SessionID != ""
					if m != nil && m.desk != nil {
						m.desk.put(cacheKey, f.Size(), f.ModTime(), meta, valid)
					}
				}
				if !valid {
					continue
				}
				idx.byDesktopID[meta.SessionID] = meta
				if meta.CLISessionID != "" {
					idx.byCLIID[meta.CLISessionID] = meta
				}
				if meta.SpawnedFrom != nil && meta.SpawnedFrom.SessionID != "" {
					idx.children[meta.SpawnedFrom.SessionID] = append(idx.children[meta.SpawnedFrom.SessionID], meta)
				}
			}
		}
	}
	for k := range idx.children {
		slices.SortStableFunc(idx.children[k], func(a, b desktopSessionMeta) int {
			return cmp.Compare(a.SessionID, b.SessionID)
		})
	}
	return idx
}

func (m desktopSessionMeta) addedDirs() []string {
	var dirs []string
	seen := map[string]bool{}
	for _, u := range m.SessionPermissionUpdates {
		if u.Type != "addDirectories" {
			continue
		}
		for _, d := range u.Directories {
			if d != "" && !seen[d] {
				seen[d] = true
				dirs = append(dirs, d)
			}
		}
	}
	return dirs
}

func (m desktopSessionMeta) workspace(fallbackBranch string) ir.WorkspaceRef {
	branch := fallbackBranch
	if branch == "" && len(m.WorkedBranches) > 0 {
		branch = m.WorkedBranches[0]
	}
	cwd := m.CWD
	if cwd == "" {
		cwd = m.OriginCWD
	}
	return ir.WorkspaceRef{
		CWD:          cwd,
		OriginCWD:    m.OriginCWD,
		AddedDirs:    m.addedDirs(),
		GitBranch:    branch,
		WorktreeRoot: worktreeRoot(cwd),
	}
}

func locateCLIJSONL(fsys agent.FS, pa agent.Path, homeRoot, cliID string, hintCWDs ...string) string {
	if cliID == "" || homeRoot == "" {
		return ""
	}
	projects := pa.Join(homeRoot, "projects")
	checked := map[string]bool{}
	tryDir := func(cwd string) string {
		if cwd == "" {
			return ""
		}
		slug := Slug(cwd)
		if checked[slug] {
			return ""
		}
		checked[slug] = true
		p := pa.Join(projects, slug, cliID+".jsonl")
		if _, err := fsys.Stat(p); err == nil {
			return p
		}
		return ""
	}
	for _, cwd := range hintCWDs {
		if p := tryDir(cwd); p != "" {
			return p
		}
		if wr := worktreeRoot(cwd); wr != "" {
			if p := tryDir(wr); p != "" {
				return p
			}
		}
	}
	dirs, err := fsys.ReadDir(projects)
	if err != nil {
		return ""
	}
	for _, d := range dirs {
		if !d.IsDir() || checked[d.Name()] {
			continue
		}
		p := pa.Join(projects, d.Name(), cliID+".jsonl")
		if _, err := fsys.Stat(p); err == nil {
			return p
		}
	}
	return ""
}

// DiscoverGraph discovers Claude Desktop side-sessions, native and desktop user forks,
// in-session subagents, teammates, and shared side-session-notes attached to root.
func (m *Module) DiscoverGraph(ctx context.Context, h agent.Host, in agent.Install, root agent.Summary, opts agent.GraphOptions) (agent.GraphSummary, error) {
	pa, fsys := h.Path(), h.FS()
	homeRoot := in.Root(home)
	if homeRoot == "" {
		homeRoot = in.Root("root")
	}
	desk := m.loadDesktopIndex(ctx, h, in)

	rootMeta, hasRootMeta := desk.byCLIID[string(root.Key.Session)]
	if !hasRootMeta {
		rootMeta, hasRootMeta = desk.byDesktopID[string(root.Key.Session)]
	}
	rootWS := ir.WorkspaceRef{
		CWD:          root.CWD,
		GitBranch:    root.GitBranch,
		WorktreeRoot: nonEmptyStr(root.WorktreeRoot, worktreeRoot(root.CWD)),
	}
	if hasRootMeta {
		mws := rootMeta.workspace(root.GitBranch)
		if rootWS.CWD == "" {
			rootWS.CWD = mws.CWD
		}
		rootWS.OriginCWD = mws.OriginCWD
		rootWS.AddedDirs = mws.AddedDirs
		if rootWS.GitBranch == "" {
			rootWS.GitBranch = mws.GitBranch
		}
	}
	rootTitle := pickNodeTitle(root.Title, root.TitleSource, rootMeta.Title, "")
	rootNode := agent.GraphNodeSummary{
		Key:       root.Key,
		RootID:    root.Key.Session,
		Depth:     0,
		Title:     rootTitle,
		DesktopID: rootMeta.SessionID,
		Workspace: rootWS,
		Summary:   root,
	}
	if hasRootMeta && rootMeta.PostTurnSummary != nil {
		rootNode.Status = rootMeta.PostTurnSummary.StatusCategory
		rootNode.StatusDetail = rootMeta.PostTurnSummary.StatusDetail
	}

	nodes := []agent.GraphNodeSummary{rootNode}
	seenIDs := map[string]bool{string(root.Key.Session): true}
	if rootNode.DesktopID != "" {
		seenIDs[rootNode.DesktopID] = true
	}

	// Pre-index CLI forks only if forks are requested.
	var cliForksByParent map[string][]agent.Summary
	if opts.IncludeForks && homeRoot != "" {
		cliForksByParent = scanCLIForks(ctx, fsys, pa, homeRoot, in.ProfileID())
	}

	for q := 0; q < len(nodes); q++ {
		if err := ctx.Err(); err != nil {
			return agent.GraphSummary{}, err
		}
		cur := nodes[q]
		if opts.MaxDepth > 0 && cur.Depth >= opts.MaxDepth {
			continue
		}

		// 1. Claude Desktop spawnedFrom children (side-sessions and user forks).
		var deskKids []desktopSessionMeta
		if cur.DesktopID != "" {
			deskKids = append(deskKids, desk.children[cur.DesktopID]...)
		}
		deskKids = append(deskKids, desk.children[string(cur.Key.Session)]...)
		for _, dm := range deskKids {
			edge := ir.EdgeSpawned
			if dm.SpawnedFrom != nil && dm.SpawnedFrom.UserFork {
				edge = ir.EdgeFork
			}
			if edge == ir.EdgeFork && !opts.IncludeForks {
				continue
			}
			if edge != ir.EdgeFork && !opts.IncludeChildren {
				continue
			}
			sid := nonEmptyStr(dm.CLISessionID, dm.SessionID)
			if seenIDs[sid] || seenIDs[dm.SessionID] {
				continue
			}
			seenIDs[sid] = true
			seenIDs[dm.SessionID] = true

			p := locateCLIJSONL(fsys, pa, homeRoot, dm.CLISessionID, dm.CWD, dm.OriginCWD, cur.Workspace.CWD)
			var childSum agent.Summary
			if p != "" {
				if fi, err := fsys.Stat(p); err == nil {
					if info, err := summarize(fsys, pa, p, fi, nil); err == nil {
						childSum = info.summary()
						childSum.Key.Profile = in.ProfileID()
					}
				}
			}
			if childSum.Key.Session == "" {
				childSum = agent.Summary{
					Key:       agent.SessionKey{Agent: id, Profile: in.ProfileID(), Session: agent.SessionID(sid)},
					Title:     dm.Title,
					CWD:       dm.CWD,
					GitBranch: firstNonEmpty(dm.WorkedBranches),
					Path:      p,
				}
			}
			ws := dm.workspace(childSum.GitBranch)
			if ws.CWD == "" {
				ws.CWD = childSum.CWD
			}
			var name, status, detail string
			if dm.SpawnedFrom != nil {
				name = dm.SpawnedFrom.Name
			}
			title := pickNodeTitle(childSum.Title, childSum.TitleSource, dm.Title, name)
			if dm.PostTurnSummary != nil {
				status = dm.PostTurnSummary.StatusCategory
				detail = dm.PostTurnSummary.StatusDetail
			}
			nodes = append(nodes, agent.GraphNodeSummary{
				Key:          childSum.Key,
				ParentID:     cur.Key.Session,
				RootID:       root.Key.Session,
				Edge:         edge,
				Depth:        cur.Depth + 1,
				Name:         name,
				Title:        title,
				Status:       status,
				StatusDetail: detail,
				DesktopID:    dm.SessionID,
				Workspace:    ws,
				Summary:      childSum,
			})
		}

		// 2. CLI derived-from forks.
		if opts.IncludeForks {
			for _, fsum := range cliForksByParent[string(cur.Key.Session)] {
				if seenIDs[string(fsum.Key.Session)] {
					continue
				}
				seenIDs[string(fsum.Key.Session)] = true
				nodes = append(nodes, agent.GraphNodeSummary{
					Key:      fsum.Key,
					ParentID: cur.Key.Session,
					RootID:   root.Key.Session,
					Edge:     ir.EdgeFork,
					Depth:    cur.Depth + 1,
					Title:    fsum.Title,
					Workspace: ir.WorkspaceRef{
						CWD:          fsum.CWD,
						GitBranch:    fsum.GitBranch,
						WorktreeRoot: fsum.WorktreeRoot,
					},
					Summary: fsum,
				})
			}
		}

		// 3. In-session subagents (<dir>/<sid>/subagents/agent-*.jsonl).
		if opts.IncludeChildren && cur.Summary.Path != "" {
			subDir := pa.Join(pa.Dir(cur.Summary.Path), string(cur.Key.Session), "subagents")
			if entries, err := fsys.ReadDir(subDir); err == nil {
				slices.SortFunc(entries, func(a, b fs.FileInfo) int { return cmp.Compare(a.Name(), b.Name()) })
				for _, e := range entries {
					if err := ctx.Err(); err != nil {
						return agent.GraphSummary{}, err
					}
					if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") || strings.Contains(e.Name(), ".orphaned-") {
						continue
					}
					stem := strings.TrimSuffix(e.Name(), ".jsonl")
					if seenIDs[stem] {
						continue
					}
					seenIDs[stem] = true
					filePath := pa.Join(subDir, e.Name())
					var meta subagentMetaJSON
					if mb, err := fsys.ReadFile(pa.Join(subDir, stem+".meta.json"), 256<<10); err == nil {
						_ = json.Unmarshal(mb, &meta)
					}
					var subInfo *info
					if info, err := summarize(fsys, pa, filePath, e, nil); err == nil {
						subInfo = info
					}
					cwd := cur.Workspace.CWD
					branch := cur.Workspace.GitBranch
					var lastAct time.Time
					var sz int64
					var ver string
					if subInfo != nil {
						if subInfo.CWD != "" {
							cwd = subInfo.CWD
						}
						if subInfo.GitBranch != "" {
							branch = subInfo.GitBranch
						}
						lastAct = subInfo.LastActivity
						sz = subInfo.Size
						ver = subInfo.Version
					}
					key := agent.SessionKey{Agent: id, Profile: in.ProfileID(), Session: agent.SessionID(stem)}
					title := nonEmptyStr(meta.Description, meta.AgentType, stem)
					depth := cur.Depth + 1
					if meta.SpawnDepth > depth {
						depth = meta.SpawnDepth
					}
					nodes = append(nodes, agent.GraphNodeSummary{
						Key:         key,
						ParentID:    cur.Key.Session,
						RootID:      root.Key.Session,
						Edge:        ir.EdgeSubagent,
						Depth:       depth,
						Name:        stem,
						Title:       title,
						Role:        meta.Description,
						TypeName:    meta.AgentType,
						SpawnCallID: meta.ToolUseID,
						Workspace: ir.WorkspaceRef{
							CWD:          cwd,
							GitBranch:    branch,
							WorktreeRoot: worktreeRoot(cwd),
						},
						Summary: agent.Summary{
							Key:          key,
							Title:        title,
							CWD:          cwd,
							LastActivity: lastAct,
							Size:         sz,
							GitBranch:    branch,
							AgentVersion: ver,
							WorktreeRoot: worktreeRoot(cwd),
							Path:         filePath,
						},
					})
				}
			}
		}

		// 4. Teams & Teammates (<home>/teams/*/config.json) on root.
		if opts.IncludeChildren && cur.Depth == 0 && homeRoot != "" {
			teamsDir := pa.Join(homeRoot, "teams")
			if tDirs, err := fsys.ReadDir(teamsDir); err == nil {
				for _, td := range tDirs {
					if !td.IsDir() {
						continue
					}
					b, err := fsys.ReadFile(pa.Join(teamsDir, td.Name(), "config.json"), 1<<20)
					if err != nil {
						continue
					}
					var tc teamConfigJSON
					if json.Unmarshal(b, &tc) != nil {
						continue
					}
					if tc.LeadSessionID != string(root.Key.Session) && (rootNode.DesktopID == "" || tc.LeadSessionID != rootNode.DesktopID) {
						continue
					}
					for _, mb := range tc.Members {
						sid := nonEmptyStr(mb.SessionID, mb.AgentID)
						if sid == "" || seenIDs[sid] {
							continue
						}
						seenIDs[sid] = true
						p := locateCLIJSONL(fsys, pa, homeRoot, mb.SessionID, mb.CWD, rootWS.CWD)
						key := agent.SessionKey{Agent: id, Profile: in.ProfileID(), Session: agent.SessionID(sid)}
						title := nonEmptyStr(mb.Title, mb.Name, mb.AgentType, sid)
						nodes = append(nodes, agent.GraphNodeSummary{
							Key:       key,
							ParentID:  root.Key.Session,
							RootID:    root.Key.Session,
							Edge:      ir.EdgeTeammate,
							Depth:     1,
							Name:      mb.Name,
							Title:     title,
							TypeName:  mb.AgentType,
							Workspace: ir.WorkspaceRef{CWD: nonEmptyStr(mb.CWD, rootWS.CWD), WorktreeRoot: worktreeRoot(mb.CWD)},
							Summary:   agent.Summary{Key: key, Title: title, CWD: nonEmptyStr(mb.CWD, rootWS.CWD), Path: p},
						})
					}
				}
			}
		}
	}

	if len(opts.OnlyChildren) > 0 {
		nodes = filterGraphNodes(nodes, opts.OnlyChildren)
	}

	// Shared notes: side-session-notes/<rootDesktopID>/* and any hopsesh-returned tree notes.
	var notePaths []string
	noteSeen := map[string]bool{}
	var addNotesDir func(dir string)
	addNotesDir = func(dir string) {
		entries, err := fsys.ReadDir(dir)
		if err != nil {
			return
		}
		slices.SortFunc(entries, func(a, b fs.FileInfo) int { return cmp.Compare(a.Name(), b.Name()) })
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			p := pa.Join(dir, e.Name())
			if e.IsDir() {
				addNotesDir(p)
				continue
			}
			if !noteSeen[p] {
				noteSeen[p] = true
				notePaths = append(notePaths, p)
			}
		}
	}
	if rootNode.DesktopID != "" && useDesktopStore(h, in) {
		addNotesDir(pa.Join(desktopData(h, h.Facts()), "side-session-notes", rootNode.DesktopID))
	}
	if homeRoot != "" {
		addNotesDir(pa.Join(homeRoot, "hopsesh", "trees", string(root.Key.Session), "notes"))
	}

	// Probe live activity across all discovered IDs.
	var probeIDs []agent.SessionID
	probeSeen := map[agent.SessionID]bool{}
	for _, n := range nodes {
		if !probeSeen[n.Key.Session] {
			probeSeen[n.Key.Session] = true
			probeIDs = append(probeIDs, n.Key.Session)
		}
		if n.DesktopID != "" {
			did := agent.SessionID(n.DesktopID)
			if !probeSeen[did] {
				probeSeen[did] = true
				probeIDs = append(probeIDs, did)
			}
		}
	}
	if live, err := m.Live(ctx, h, in, probeIDs); err == nil {
		for i := range nodes {
			li := live[nodes[i].Key.Session]
			if li.State != agent.Live && nodes[i].DesktopID != "" {
				if dli := live[agent.SessionID(nodes[i].DesktopID)]; dli.State == agent.Live {
					li = dli
				}
			}
			nodes[i].Live = li
		}
	}

	return agent.GraphSummary{
		Root:      root.Key,
		Nodes:     nodes,
		NotePaths: notePaths,
	}, nil
}

// ReadGraph lifts the full Claude session graph (root, side-sessions, subagents, teammates,
// optional forks, and shared notes) into IR from per-node cursors.
func (m *Module) ReadGraph(ctx context.Context, h agent.Host, in agent.Install, root agent.Summary, cursors map[agent.SessionID]ir.Cursor, opts agent.GraphOptions) (ir.SessionGraph, error) {
	var (
		summary agent.GraphSummary
		err     error
	)
	if opts.Summary != nil {
		summary = *opts.Summary
	} else {
		summary, err = m.DiscoverGraph(ctx, h, in, root, opts)
		if err != nil {
			return ir.SessionGraph{}, err
		}
	}
	g := ir.SessionGraph{
		RootID: string(root.Key.Session),
		Nodes:  make([]ir.SessionNode, 0, len(summary.Nodes)),
	}
	total := len(summary.Nodes)
	for i, n := range summary.Nodes {
		if err := ctx.Err(); err != nil {
			return ir.SessionGraph{}, err
		}
		if i > 0 && opts.Skip[string(n.Key.Session)] {
			continue
		}
		if opts.Progress != nil {
			label := n.Title
			if label == "" {
				label = n.Name
			}
			if label == "" {
				label = string(n.Key.Session)
			}
			opts.Progress(i+1, total, label)
		}
		cur := cursors[n.Key.Session]
		var seg ir.Segment
		switch {
		case i == 0:
			seg, err = m.Read(ctx, h, in, root, cur)
		case n.Summary.Path == "":
			seg = ir.Segment{Header: ir.Header{
				Agent:     string(id),
				SessionID: string(n.Key.Session),
				CWD:       n.Workspace.CWD,
				Title:     n.Title,
				GitBranch: n.Workspace.GitBranch,
			}}
		case n.Edge == ir.EdgeSubagent || strings.Contains(toSlash(n.Summary.Path), "/subagents/"):
			seg, err = readSegment(ctx, h, in, n.Summary, cur, true)
		default:
			seg, err = readSegment(ctx, h, in, n.Summary, cur, false)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return ir.SessionGraph{}, err
		}
		if seg.Header.Title == "" {
			seg.Header.Title = n.Title
		}
		if seg.Header.CWD == "" {
			seg.Header.CWD = n.Workspace.CWD
		}
		if seg.Header.GitBranch == "" {
			seg.Header.GitBranch = n.Workspace.GitBranch
		}
		g.Nodes = append(g.Nodes, ir.SessionNode{
			ID:           string(n.Key.Session),
			ParentID:     string(n.ParentID),
			RootID:       string(n.RootID),
			Edge:         n.Edge,
			Depth:        n.Depth,
			Name:         n.Name,
			Title:        nonEmptyStr(n.Title, seg.Header.Title),
			Role:         n.Role,
			TypeName:     n.TypeName,
			Status:       n.Status,
			StatusDetail: n.StatusDetail,
			SpawnCallID:  n.SpawnCallID,
			Workspace:    n.Workspace,
			Segment:      seg,
		})
	}

	pa, fsys := h.Path(), h.FS()
	for _, np := range summary.NotePaths {
		b, err := fsys.ReadFile(np, ir.CeilingRecordBytes)
		if err != nil {
			continue
		}
		g.Notes = append(g.Notes, ir.SharedArtifact{
			Name:    pa.Base(np),
			RelPath: pa.Base(np),
			Content: b,
		})
	}
	if err := g.Validate(); err != nil {
		return ir.SessionGraph{}, err
	}
	return g, nil
}

func scanCLIForks(ctx context.Context, fsys agent.FS, pa agent.Path, homeRoot, profile string) map[string][]agent.Summary {
	out := map[string][]agent.Summary{}
	projects := pa.Join(homeRoot, "projects")
	dirs, err := fsys.ReadDir(projects)
	if err != nil {
		return out
	}
	for _, d := range dirs {
		if ctx.Err() != nil {
			return out
		}
		if !d.IsDir() {
			continue
		}
		dir := pa.Join(projects, d.Name())
		entries, err := fsys.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if ctx.Err() != nil {
				return out
			}
			n := e.Name()
			if e.IsDir() || !strings.HasSuffix(n, ".jsonl") || strings.Contains(n, ".orphaned-") {
				continue
			}
			p := pa.Join(dir, n)
			info, err := summarize(fsys, pa, p, e, nil)
			if err != nil || info.IsSidechain || !info.HasMessages || info.NativeParent == "" {
				continue
			}
			sum := info.summary()
			sum.Key.Profile = profile
			out[string(info.NativeParent)] = append(out[string(info.NativeParent)], sum)
		}
	}
	return out
}

func filterGraphNodes(nodes []agent.GraphNodeSummary, selectors []string) []agent.GraphNodeSummary {
	if len(nodes) == 0 {
		return nil
	}
	byID := map[agent.SessionID]agent.GraphNodeSummary{}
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
			if sid == sel || n.DesktopID == sel || strings.EqualFold(n.Name, sel) ||
				strings.EqualFold(n.Title, sel) || (len(sel) >= 4 && strings.HasPrefix(sid, sel)) {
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

func pickNodeTitle(sumTitle, sumSource, deskTitle, name string) string {
	if sumTitle != "" && (sumSource == "custom" || sumSource == "generated") {
		return sumTitle
	}
	return nonEmptyStr(deskTitle, sumTitle, name)
}

func nonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func firstNonEmpty(vals []string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
