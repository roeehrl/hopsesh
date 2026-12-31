package codex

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

// GraphProfile describes Codex's native thread_spawn subagent and forked_from_id support.
func (*Module) GraphProfile(agent.Install) ir.GraphProfile {
	return ir.GraphProfile{
		NativeSubagents:   true,
		WakeableSubagents: false,
		NativeForks:       true,
		PerChildAppend:    true,
		ParentFirst:       true,
		MaxDepth:          4,
	}
}

type rolloutIndexEntry struct {
	r        rollout
	meta     meta
	parentID string
	depth    int
	nickname string
	role     string
	isSub    bool
}

// DiscoverGraph discovers a root Codex thread's spawned subagent threads (thread_spawn
// recursively), optional native/tree-manifest forks (forked_from_id), and shared notes
// under hopsesh/codex/trees/<rootID>/notes/.
func (m *Module) DiscoverGraph(ctx context.Context, h agent.Host, in agent.Install, root agent.Summary, opts agent.GraphOptions) (agent.GraphSummary, error) {
	files, err := rollouts(h, in)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return agent.GraphSummary{}, err
		}
		files = nil
	}
	replaced, _ := earlierRollouts(h.Path(), files)
	files = slices.DeleteFunc(files, func(r rollout) bool { return replaced[r.path] != "" })
	slices.SortFunc(files, func(a, b rollout) int {
		if c := b.info.ModTime().Compare(a.info.ModTime()); c != 0 {
			return c
		}
		return cmp.Compare(a.path, b.path)
	})

	titles := names(h, in)
	byID := map[string]rolloutIndexEntry{}
	for _, r := range files {
		head, herr := readHead(h, r.path)
		if herr != nil {
			continue
		}
		mt, merr := firstMeta(head)
		if merr != nil {
			continue
		}
		if _, dup := byID[mt.ID]; dup {
			continue
		}
		parentID, depth, nick, role, isSub := parseSubagentSource(mt.Source)
		byID[mt.ID] = rolloutIndexEntry{
			r:        r,
			meta:     mt,
			parentID: parentID,
			depth:    depth,
			nickname: nick,
			role:     role,
			isSub:    isSub,
		}
	}

	rootID := string(root.Key.Session)
	rootEntry, hasRoot := byID[rootID]
	if !hasRoot && root.Path != "" {
		if fi, serr := h.FS().Stat(root.Path); serr == nil {
			if head, herr := readHead(h, root.Path); herr == nil {
				if mt, merr := firstMeta(head); merr == nil {
					parentID, depth, nick, role, isSub := parseSubagentSource(mt.Source)
					rootEntry = rolloutIndexEntry{
						r:        rollout{path: root.Path, info: fi},
						meta:     mt,
						parentID: parentID,
						depth:    depth,
						nickname: nick,
						role:     role,
						isSub:    isSub,
					}
					byID[rootID] = rootEntry
					hasRoot = true
				}
			}
		}
	}
	if !hasRoot {
		return agent.GraphSummary{}, fmt.Errorf("%w: no Codex thread %s", agent.ErrNotFound, root.Key.Session)
	}

	subChildren := map[string][]string{}
	forkChildren := map[string][]string{}
	for cid, entry := range byID {
		if cid == rootID {
			continue
		}
		if entry.isSub && entry.parentID != "" && entry.parentID != cid {
			subChildren[entry.parentID] = append(subChildren[entry.parentID], cid)
		} else if !entry.isSub && entry.meta.ForkedFromID != "" && entry.meta.ForkedFromID != cid {
			forkChildren[entry.meta.ForkedFromID] = append(forkChildren[entry.meta.ForkedFromID], cid)
		}
	}
	sortIDs := func(m map[string][]string) {
		for p, kids := range m {
			slices.SortFunc(kids, func(a, b string) int {
				ta, tb := byID[a].meta.Timestamp, byID[b].meta.Timestamp
				if ta != tb {
					return cmp.Compare(ta, tb)
				}
				return cmp.Compare(a, b)
			})
			m[p] = kids
		}
	}
	sortIDs(subChildren)
	sortIDs(forkChildren)

	treeForks := map[string][]string{}
	if opts.IncludeForks {
		for _, fl := range readTreeForkIDs(h, in, rootEntry.r.path) {
			if fl != rootID && !slices.Contains(forkChildren[rootID], fl) {
				if _, ok := byID[fl]; ok {
					treeForks[rootID] = append(treeForks[rootID], fl)
				}
			}
		}
		slices.Sort(treeForks[rootID])
	}

	summarizeEntry := func(entry rolloutIndexEntry) agent.Summary {
		s, _, serr := summarizeRollout(h, entry.r, true)
		if serr != nil || s == nil {
			s = &agent.Summary{
				NativeParent: agent.SessionID(entry.meta.ForkedFromID),
				Key:          agent.SessionKey{Agent: id, Profile: in.ProfileID(), Session: agent.SessionID(entry.meta.ID)},
				CWD:          entry.meta.CWD,
				Size:         entry.r.info.Size(),
				Path:         entry.r.path,
				AgentVersion: entry.meta.CLIVersion,
				LastActivity: entry.r.info.ModTime().UTC(),
				Account:      entry.meta.CreatorAccountID,
				Kinds:        kinds(entry.meta),
			}
			if entry.meta.Git != nil {
				s.GitBranch = entry.meta.Git.Branch
			}
		}
		s.Key.Profile = in.ProfileID()
		if t := titles[string(s.Key.Session)]; t != "" {
			s.Title, s.TitleSource = t, "custom"
			if l, orig, ok := agent.StripLegacyLabel(t); ok {
				s.LegacyLabel, s.Title = &l, orig
			}
		}
		return *s
	}

	rootSum := summarizeEntry(rootEntry)
	if rootSum.Title == "" && root.Title != "" {
		rootSum.Title = root.Title
	}
	if rootSum.CWD == "" {
		rootSum.CWD = root.CWD
	}

	nodes := []agent.GraphNodeSummary{{
		Key:       rootSum.Key,
		RootID:    rootSum.Key.Session,
		Depth:     0,
		Title:     rootSum.Title,
		Workspace: ir.WorkspaceRef{CWD: rootSum.CWD, GitBranch: rootSum.GitBranch},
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
				for _, fl := range forkChildren[curID] {
					candidates = append(candidates, candidate{id: fl, edge: ir.EdgeFork})
				}
				for _, fl := range treeForks[curID] {
					candidates = append(candidates, candidate{id: fl, edge: ir.EdgeFork})
				}
			}

			for _, cand := range candidates {
				cid := cand.id
				if seen[cid] {
					continue
				}
				entry, ok := byID[cid]
				if !ok {
					continue
				}
				seen[cid] = true
				csum := summarizeEntry(entry)
				title := firstNonEmptyStr(csum.Title, entry.nickname, entry.role, cid)
				csum.Title = title
				depth := cur.Depth + 1
				if cand.edge != ir.EdgeFork && entry.depth > depth {
					depth = entry.depth
				}

				nodes = append(nodes, agent.GraphNodeSummary{
					Key:      csum.Key,
					ParentID: cur.Key.Session,
					RootID:   rootSum.Key.Session,
					Edge:     cand.edge,
					Depth:    depth,
					Name:     entry.nickname,
					Title:    title,
					Role:     entry.role,
					Workspace: ir.WorkspaceRef{
						CWD:       csum.CWD,
						GitBranch: csum.GitBranch,
					},
					Summary: csum,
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

// ReadGraph lifts an entire Codex session graph (root, spawned subagent threads, optional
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

// WriteChild writes or appends a Codex subagent or fork rollout.
func (m *Module) WriteChild(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	return m.Write(ctx, h, in, req)
}

// FinalizeGraph writes shared artifacts into {home}/hopsesh/codex/trees/<rootID>/notes/.
func (m *Module) FinalizeGraph(_ context.Context, h agent.Host, in agent.Install, rootKey agent.SessionKey, _ []agent.WrittenChild, notes []ir.SharedArtifact) error {
	if in.Root(home) == "" || len(notes) == 0 {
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

func sharedNotesDir(h agent.Host, in agent.Install, rootID agent.SessionID) string {
	return h.Path().Join(in.Root(home), "hopsesh", string(id), "trees", string(rootID), "notes")
}

func discoverSharedNotePaths(h agent.Host, in agent.Install, rootID agent.SessionID) []string {
	var out []string
	walkRegularFiles(h.FS(), h.Path(), sharedNotesDir(h, in, rootID), "", func(rel string, _ int64) {
		if rel != "" {
			out = append(out, h.Path().Join(append([]string{sharedNotesDir(h, in, rootID)}, strings.Split(rel, "/")...)...))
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

func readTreeForkIDs(h agent.Host, in agent.Install, rootPath string) []string {
	if rootPath == "" {
		return nil
	}
	b, err := h.FS().ReadFile(rootPath+".hopsesh-tree.json", ir.CeilingLineageBytes)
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

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
