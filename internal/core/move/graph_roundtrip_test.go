package move

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

type rtHeader struct {
	ID       string      `json:"id"`
	ParentID string      `json:"parentId,omitempty"`
	RootID   string      `json:"rootId,omitempty"`
	Edge     ir.EdgeKind `json:"edge,omitempty"`
	Title    string      `json:"title,omitempty"`
	CWD      string      `json:"cwd,omitempty"`
	Role     string      `json:"role,omitempty"`
	TypeName string      `json:"typeName,omitempty"`
	Created  time.Time   `json:"created"`
}

type rtRecord struct {
	Anchor string  `json:"anchor"`
	Role   ir.Role `json:"role"`
	Text   string  `json:"text"`
}

type rtMockModule struct {
	agentID        agent.ID
	name           string
	perChildAppend bool
	portableAppend bool
	notesRoot      bool
}

func (m *rtMockModule) Spec() agent.Spec {
	return agent.Spec{
		ID:   m.agentID,
		Name: m.name,
		Roots: []agent.Root{{
			Name:    "home",
			Default: map[string]string{"*": "~/." + string(m.agentID)},
		}},
	}
}

func (m *rtMockModule) Detect(_ context.Context, h agent.Host) (agent.Install, error) {
	return agent.DefaultInstall(m.Spec(), h), nil
}

func (m *rtMockModule) rootDir(h agent.Host, in agent.Install) string {
	return in.Root("home")
}

func (m *rtMockModule) sessionPath(h agent.Host, in agent.Install, id string) string {
	return h.Path().Join(m.rootDir(h, in), "sessions", id+".jsonl")
}

func (m *rtMockModule) List(ctx context.Context, h agent.Host, in agent.Install) (agent.Listing, error) {
	dir := h.Path().Join(m.rootDir(h, in), "sessions")
	entries, err := h.FS().ReadDir(dir)
	if err != nil {
		return agent.Listing{}, nil
	}
	var out agent.Listing
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") || strings.Contains(e.Name(), ".hopsesh") {
			continue
		}
		p := h.Path().Join(dir, e.Name())
		hdr, recs, _, err := m.readFile(h, p)
		if err != nil {
			continue
		}
		out.Sessions = append(out.Sessions, agent.Summary{
			Key:          agent.SessionKey{Agent: m.agentID, Profile: in.ProfileID(), Session: agent.SessionID(hdr.ID)},
			Title:        hdr.Title,
			CWD:          hdr.CWD,
			Path:         p,
			LastActivity: hdr.Created,
			Size:         int64(len(recs)),
		})
	}
	sort.Slice(out.Sessions, func(i, j int) bool { return out.Sessions[i].Key.Session < out.Sessions[j].Key.Session })
	return out, nil
}

func (m *rtMockModule) readFile(h agent.Host, p string) (rtHeader, []rtRecord, int64, error) {
	b, err := h.FS().ReadFile(p, 16<<20)
	if err != nil {
		return rtHeader{}, nil, 0, err
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) == 0 || lines[0] == "" {
		return rtHeader{}, nil, int64(len(b)), agent.ErrNotFound
	}
	var hdr rtHeader
	if err := json.Unmarshal([]byte(lines[0]), &hdr); err != nil {
		return rtHeader{}, nil, 0, err
	}
	var recs []rtRecord
	for _, l := range lines[1:] {
		if strings.TrimSpace(l) == "" {
			continue
		}
		var r rtRecord
		if err := json.Unmarshal([]byte(l), &r); err == nil {
			recs = append(recs, r)
		}
	}
	return hdr, recs, int64(len(b)), nil
}

func (m *rtMockModule) Read(_ context.Context, h agent.Host, in agent.Install, s agent.Summary, _ ir.Cursor) (ir.Segment, error) {
	p := s.Path
	if p == "" && s.Key.Session != "" {
		p = m.sessionPath(h, in, string(s.Key.Session))
	}
	hdr, recs, size, err := m.readFile(h, p)
	if err != nil {
		return ir.Segment{}, err
	}
	nodes := make([]ir.Node, 0, len(recs))
	var head ir.NodeID
	for _, r := range recs {
		actor := ir.User
		if r.Role == ir.RoleAgent {
			actor = ir.Agent
		}
		n := ir.Node{
			ID:     ir.NodeID(r.Anchor),
			Kind:   ir.KindMessage,
			Actor:  actor,
			Text:   r.Text,
			Native: &ir.Native{Format: string(m.agentID) + ".jsonl", Anchor: r.Anchor},
		}
		head = n.ID
		nodes = append(nodes, n)
	}
	return ir.Segment{
		Header: ir.Header{CWD: hdr.CWD, Title: hdr.Title, Created: hdr.Created},
		Nodes:  nodes,
		Cursor: ir.Cursor{Head: head, Offset: size},
	}, nil
}

func (m *rtMockModule) ContextCapacity(_ context.Context, _ agent.Host, _ agent.Install, s *agent.Summary) (ir.Capacity, error) {
	existing := 0
	if s != nil {
		existing = int(s.Size) * 100
	}
	return ir.Capacity{Window: ir.FallbackWindow, Existing: existing, Source: "mock"}, nil
}

func (m *rtMockModule) Profile(agent.Install) ir.Profile {
	return ir.Profile{
		Window:         ir.FallbackWindow,
		PortableAppend: m.portableAppend,
	}
}

func (m *rtMockModule) GraphProfile(agent.Install) ir.GraphProfile {
	return ir.GraphProfile{
		NativeSubagents: true,
		NativeForks:     true,
		PerChildAppend:  m.perChildAppend,
	}
}

func (m *rtMockModule) Write(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	return m.writeSession(ctx, h, in, req)
}

func (m *rtMockModule) WriteChild(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	return m.writeSession(ctx, h, in, req)
}

func (m *rtMockModule) writeSession(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	sid := req.SessionID
	if sid == "" {
		sid = newID()
	}
	p := req.TargetPath
	if p == "" {
		p = m.sessionPath(h, in, sid)
	}
	if req.Mode == ir.WriteAppend {
		if !m.portableAppend {
			return ir.WriteResult{}, agent.ErrUnsupported
		}
		_, existing, size, err := m.readFile(h, p)
		if err != nil {
			return ir.WriteResult{}, err
		}
		if size != req.Expect.Offset {
			return ir.WriteResult{}, fmt.Errorf("%w: offset %d != %d", agent.ErrDiverged, size, req.Expect.Offset)
		}
		var chunk bytes.Buffer
		var proj []ir.Projection
		lastHead := req.Expect.Head
		base := len(existing)
		for i, it := range req.Items {
			anchor := fmt.Sprintf("a-%s-%d", req.OperationID, base+i)
			rec := rtRecord{Anchor: anchor, Role: it.Role, Text: it.Text}
			lb, _ := json.Marshal(rec)
			chunk.Write(lb)
			chunk.WriteByte('\n')
			node := itemToNode(anchor, it)
			lastHead = ir.NodeID(anchor)
			proj = append(proj, ir.Projection{Anchor: anchor, Hash: ir.ContentHash(node), Coverage: it.Coverage, Fragments: it.Fragments, Generated: it.Generated, Fidelity: "native"})
		}
		if err := h.FS().Append(p, chunk.Bytes(), agent.AppendOptions{}); err != nil {
			return ir.WriteResult{}, err
		}
		newSize := size + int64(chunk.Len())
		return ir.WriteResult{
			SessionID:  sid,
			Path:       p,
			From:       size,
			To:         newSize,
			Cursor:     ir.Cursor{Head: lastHead, Offset: newSize},
			Projection: proj,
		}, nil
	}

	var buf bytes.Buffer
	hdr := rtHeader{
		ID:       sid,
		ParentID: req.ParentID,
		RootID:   req.RootID,
		Edge:     req.Edge,
		Title:    req.Header.Title,
		CWD:      req.Header.CWD,
		Role:     req.Role,
		TypeName: req.TypeName,
		Created:  time.Now().UTC().Truncate(time.Second),
	}
	if req.Header.Created.Unix() > 0 {
		hdr.Created = req.Header.Created.UTC()
	}
	hb, _ := json.Marshal(hdr)
	buf.Write(hb)
	buf.WriteByte('\n')
	var proj []ir.Projection
	var lastHead ir.NodeID
	for i, it := range req.Items {
		anchor := fmt.Sprintf("a-%s-%d", req.OperationID, i)
		rec := rtRecord{Anchor: anchor, Role: it.Role, Text: it.Text}
		lb, _ := json.Marshal(rec)
		buf.Write(lb)
		buf.WriteByte('\n')
		node := itemToNode(anchor, it)
		lastHead = ir.NodeID(anchor)
		proj = append(proj, ir.Projection{Anchor: anchor, Hash: ir.ContentHash(node), Coverage: it.Coverage, Fragments: it.Fragments, Generated: it.Generated, Fidelity: "native"})
	}
	if err := h.FS().WriteFile(p, buf.Bytes(), 0o600); err != nil {
		return ir.WriteResult{}, err
	}
	size := int64(buf.Len())
	return ir.WriteResult{
		SessionID:  sid,
		Path:       p,
		From:       0,
		To:         size,
		Cursor:     ir.Cursor{Head: lastHead, Offset: size},
		Projection: proj,
	}, nil
}

func itemToNode(anchor string, it ir.Item) ir.Node {
	actor := ir.User
	if it.Role == ir.RoleAgent {
		actor = ir.Agent
	}
	return ir.Node{
		ID:     ir.NodeID(anchor),
		Kind:   ir.KindMessage,
		Actor:  actor,
		Text:   it.Text,
		Native: &ir.Native{Anchor: anchor},
	}
}

func (m *rtMockModule) FinalizeGraph(_ context.Context, h agent.Host, in agent.Install, rootKey agent.SessionKey, _ []agent.WrittenChild, notes []ir.SharedArtifact) error {
	for _, n := range notes {
		rel := strings.TrimPrefix(filepath.ToSlash(n.RelPath), "/")
		dst := h.Path().Join(m.rootDir(h, in), "hopsesh", string(m.agentID), "trees", string(rootKey.Session), "notes", rel)
		if err := h.FS().WriteFile(dst, n.Content, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func (m *rtMockModule) DiscoverGraph(ctx context.Context, h agent.Host, in agent.Install, root agent.Summary, opts agent.GraphOptions) (agent.GraphSummary, error) {
	listing, err := m.List(ctx, h, in)
	if err != nil {
		return agent.GraphSummary{}, err
	}
	byID := map[string]agent.Summary{}
	headers := map[string]rtHeader{}
	for _, s := range listing.Sessions {
		hdr, _, _, rerr := m.readFile(h, s.Path)
		if rerr != nil {
			continue
		}
		byID[hdr.ID] = s
		headers[hdr.ID] = hdr
	}
	rootID := string(root.Key.Session)
	out := agent.GraphSummary{
		Root: root.Key,
		Nodes: []agent.GraphNodeSummary{{
			Key:       root.Key,
			RootID:    root.Key.Session,
			Title:     root.Title,
			Workspace: ir.WorkspaceRef{CWD: root.CWD},
			Summary:   root,
		}},
	}
	queue := []struct {
		id    string
		depth int
	}{{rootID, 0}}
	seen := map[string]bool{rootID: true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for id, hdr := range headers {
			if seen[id] || hdr.ParentID != cur.id {
				continue
			}
			edge := hdr.Edge
			if edge == "" {
				edge = ir.EdgeSubagent
			}
			if edge == ir.EdgeFork && !opts.IncludeForks {
				continue
			}
			if edge != ir.EdgeFork && !opts.IncludeChildren {
				continue
			}
			seen[id] = true
			s := byID[id]
			out.Nodes = append(out.Nodes, agent.GraphNodeSummary{
				Key:       s.Key,
				ParentID:  agent.SessionID(cur.id),
				RootID:    root.Key.Session,
				Edge:      edge,
				Depth:     cur.depth + 1,
				Title:     s.Title,
				Role:      hdr.Role,
				TypeName:  hdr.TypeName,
				Workspace: ir.WorkspaceRef{CWD: s.CWD},
				Summary:   s,
			})
			queue = append(queue, struct {
				id    string
				depth int
			}{id, cur.depth + 1})
		}
	}
	if m.notesRoot {
		notePath := h.Path().Join(m.rootDir(h, in), "notes", "handover.md")
		if _, err := h.FS().Stat(notePath); err == nil {
			out.NotePaths = append(out.NotePaths, notePath)
		}
	}
	return out, nil
}

func (m *rtMockModule) ReadGraph(ctx context.Context, h agent.Host, in agent.Install, root agent.Summary, cursors map[agent.SessionID]ir.Cursor, opts agent.GraphOptions) (ir.SessionGraph, error) {
	gs, err := m.DiscoverGraph(ctx, h, in, root, opts)
	if err != nil {
		return ir.SessionGraph{}, err
	}
	var nodes []ir.SessionNode
	for _, gn := range gs.Nodes {
		seg, err := m.Read(ctx, h, in, gn.Summary, cursors[gn.Key.Session])
		if err != nil {
			return ir.SessionGraph{}, err
		}
		nodes = append(nodes, ir.SessionNode{
			ID:        string(gn.Key.Session),
			ParentID:  string(gn.ParentID),
			RootID:    string(gs.Root.Session),
			Edge:      gn.Edge,
			Depth:     gn.Depth,
			Title:     gn.Title,
			Role:      gn.Role,
			TypeName:  gn.TypeName,
			Workspace: gn.Workspace,
			Segment:   seg,
		})
	}
	var notes []ir.SharedArtifact
	for _, np := range gs.NotePaths {
		if b, rerr := h.FS().ReadFile(np, 1<<20); rerr == nil {
			notes = append(notes, ir.SharedArtifact{Name: filepath.Base(np), RelPath: filepath.Base(np), Content: b})
		}
	}
	return ir.SessionGraph{RootID: string(root.Key.Session), Nodes: nodes, Notes: notes}, nil
}

func (m *rtMockModule) Live(_ context.Context, _ agent.Host, _ agent.Install, ids []agent.SessionID) (map[agent.SessionID]agent.LiveInfo, error) {
	out := make(map[agent.SessionID]agent.LiveInfo, len(ids))
	for _, id := range ids {
		out[id] = agent.LiveInfo{State: agent.Ended}
	}
	return out, nil
}

func (m *rtMockModule) Bundle(context.Context, agent.Host, agent.Install, agent.Summary) (agent.Bundle, error) {
	return agent.Bundle{}, agent.ErrUnsupported
}
func (m *rtMockModule) PlanMove(agent.Install, agent.Install, agent.Summary, agent.Bundle, agent.Placement) (agent.MovePlan, error) {
	return agent.MovePlan{}, agent.ErrUnsupported
}
func (m *rtMockModule) Verify(context.Context, agent.Host, agent.MovePlan, map[string]string, agent.Placement) error {
	return nil
}
func (m *rtMockModule) Resume(_ agent.Install, key agent.SessionKey, _ agent.Placement, _ agent.ResumeOptions) agent.Command {
	return agent.Command{Argv: []string{string(m.agentID), "-r", string(key.Session)}}
}

func seedRTSession(t *testing.T, dir, cwd string, hdr rtHeader, turns []rtRecord) string {
	t.Helper()
	p := filepath.Join(dir, "sessions", hdr.ID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	hdr.CWD = cwd
	if hdr.Created.IsZero() {
		hdr.Created = time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	}
	var buf bytes.Buffer
	hb, _ := json.Marshal(hdr)
	buf.Write(hb)
	buf.WriteByte('\n')
	for _, r := range turns {
		rb, _ := json.Marshal(r)
		buf.Write(rb)
		buf.WriteByte('\n')
	}
	if err := os.WriteFile(p, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func appendRTTurn(t *testing.T, path, anchor string, role ir.Role, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	rb, _ := json.Marshal(rtRecord{Anchor: anchor, Role: role, Text: text})
	_, _ = f.Write(append(rb, '\n'))
}

func TestGraphRoundTripAppendSkipNewAndUndo(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	alphaDir := filepath.Join(homeDir, ".alpha")
	betaDir := filepath.Join(homeDir, ".beta")
	stateDir := filepath.Join(t.TempDir(), "state")
	repoDir := filepath.Join(homeDir, "git", "demo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}

	alpha := &rtMockModule{agentID: "alpha", name: "Alpha", perChildAppend: true, portableAppend: true, notesRoot: true}
	beta := &rtMockModule{agentID: "beta", name: "Beta", perChildAppend: true, portableAppend: true}

	t0 := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	rootID := "a0000000-0000-4000-8000-000000000001"
	child1ID := "a0000000-0000-4000-8000-000000000002"
	child2ID := "a0000000-0000-4000-8000-000000000003"

	rootSrcPath := seedRTSession(t, alphaDir, repoDir, rtHeader{ID: rootID, Title: "Main", Created: t0}, []rtRecord{
		{Anchor: "r1", Role: ir.RoleUser, Text: "Root prompt"},
		{Anchor: "r2", Role: ir.RoleAgent, Text: "Root answer"},
	})
	seedRTSession(t, alphaDir, repoDir, rtHeader{ID: child1ID, ParentID: rootID, RootID: rootID, Edge: ir.EdgeSubagent, Title: "Child One", Role: "worker", TypeName: "research", Created: t0}, []rtRecord{
		{Anchor: "c1-1", Role: ir.RoleUser, Text: "Child1 task"},
		{Anchor: "c1-2", Role: ir.RoleAgent, Text: "Child1 initial"},
	})
	child2SrcPath := seedRTSession(t, alphaDir, repoDir, rtHeader{ID: child2ID, ParentID: rootID, RootID: rootID, Edge: ir.EdgeSubagent, Title: "Child Two", Role: "reviewer", TypeName: "research", Created: t0}, []rtRecord{
		{Anchor: "c2-1", Role: ir.RoleUser, Text: "Child2 task"},
		{Anchor: "c2-2", Role: ir.RoleAgent, Text: "Child2 initial"},
	})
	if err := os.MkdirAll(filepath.Join(alphaDir, "notes"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(alphaDir, "notes", "handover.md"), []byte("SHARED-ROUNDTRIP-NOTE\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	m := &host.Machine{
		Name:  "mac",
		Local: true,
		Facts: host.Facts{Home: homeDir, OS: "darwin", Endpoint: "ep-mac"},
	}
	alphaIn := agent.Install{Agent: "alpha", Present: true, Roots: map[string]string{"home": alphaDir}}
	betaIn := agent.Install{Agent: "beta", Present: true, Roots: map[string]string{"home": betaDir}}

	ah, err := m.For(ctx, alpha.Spec(), alphaIn, nil)
	if err != nil {
		t.Fatal(err)
	}
	alist, _ := alpha.List(ctx, ah, alphaIn)
	var rootSum agent.Summary
	for _, s := range alist.Sessions {
		if string(s.Key.Session) == rootID {
			rootSum = s
		}
	}

	// 1. Forward transfer: Alpha -> Beta with Notify: true.
	fwdIn := Input{
		Source:  Side{Machine: m, Module: alpha, Install: alphaIn},
		Session: rootSum,
		Target:  Side{Machine: m, Module: beta, Install: betaIn},
	}
	pFwd, err := Build(ctx, fwdIn, Options{TargetDir: repoDir, Worktree: WorktreeMain, Notify: true})
	if err != nil {
		t.Fatalf("forward Build: %v", err)
	}
	if len(pFwd.Blockers) > 0 {
		t.Fatalf("forward blockers: %v", pFwd.Blockers)
	}
	resFwd, err := Apply(ctx, pFwd, fwdIn, Env{StateDir: stateDir})
	if err != nil {
		t.Fatalf("forward Apply: %v", err)
	}

	// 2. Edit Beta child1, leave Beta root & child2 untouched, and spawn new Beta child3.
	var betaRootPath, betaChild1ID, betaChild1Path string
	for _, nr := range resFwd.Graph.Nodes {
		switch string(nr.SourceID) {
		case rootID:
			betaRootPath = nr.Path
		case child1ID:
			betaChild1ID = string(nr.TargetID)
			betaChild1Path = nr.Path
		}
	}

	// Verify TreeManifest and per-child receipts exist and mark all 3 source nodes Departed.
	osfs := host.LocalFS()
	tmSrc, err := lineage.ReadTree(osfs, rootSrcPath)
	if err != nil || tmSrc == nil || len(tmSrc.Nodes) != 3 {
		t.Fatalf("source TreeManifest = (%+v, %v)", tmSrc, err)
	}
	if pFwd.Graph.TreePath != lineage.TreePathFor(betaRootPath) {
		t.Fatalf("TreePath = %q, want %q", pFwd.Graph.TreePath, lineage.TreePathFor(betaRootPath))
	}
	tmDst, err := lineage.ReadTree(osfs, betaRootPath)
	if err != nil || tmDst == nil || tmDst.TreeID != tmSrc.TreeID {
		t.Fatalf("target TreeManifest = (%+v, %v)", tmDst, err)
	}
	c2SrcLin, err := lineage.Read(osfs, child2SrcPath)
	if err != nil || c2SrcLin == nil || c2SrcLin.TreeID != tmSrc.TreeID {
		t.Fatalf("child2 source lineage = (%+v, %v)", c2SrcLin, err)
	}
	_, c2SrcRepID, ok := c2SrcLin.Find(agent.SessionKey{Agent: "alpha", Session: agent.SessionID(child2ID)}, m.Name)
	if !ok {
		t.Fatal("child2 source replica missing")
	}
	if _, departed := c2SrcLin.Departed(c2SrcRepID); !departed {
		t.Fatal("expected child2 source to be marked Departed after Notify forward move")
	}
	appendRTTurn(t, betaChild1Path, "beta-new-1", ir.RoleUser, "Continue on child1 DELTA-NEW")
	appendRTTurn(t, betaChild1Path, "beta-new-2", ir.RoleAgent, "Done DELTA-NEW")
	betaChild3ID := "b0000000-0000-4000-8000-000000000099"
	seedRTSession(t, betaDir, repoDir, rtHeader{
		ID:       betaChild3ID,
		ParentID: string(pFwd.Placement.Key.Session),
		RootID:   string(pFwd.Placement.Key.Session),
		Edge:     ir.EdgeSubagent,
		Title:    "Spawned Child Three",
		Role:     "auditor",
		TypeName: "research",
		Created:  t0.Add(time.Minute),
	}, []rtRecord{
		{Anchor: "c3-1", Role: ir.RoleUser, Text: "Audit delta"},
		{Anchor: "c3-2", Role: ir.RoleAgent, Text: "Audit ok"},
	})
	_ = betaChild1ID

	// Record byte snapshots of Alpha root and Alpha child2 to prove zero bytes written.
	alphaRootBefore, _ := os.ReadFile(rootSrcPath)
	alphaChild2Before, _ := os.ReadFile(child2SrcPath)

	// Reload listings & manifests on both sides before returning Beta -> Alpha.
	bh, _ := m.For(ctx, beta.Spec(), betaIn, nil)
	blist, _ := beta.List(ctx, bh, betaIn)
	var betaRootSum agent.Summary
	for _, s := range blist.Sessions {
		if s.Key.Session == pFwd.Placement.Key.Session {
			betaRootSum = s
		}
	}
	betaRootLin, _ := lineage.Read(osfs, betaRootPath)
	alphaRootLin, _ := lineage.Read(osfs, rootSrcPath)

	// 3. Return trip: Beta -> Alpha.
	retIn := Input{
		Source:  Side{Machine: m, Module: beta, Install: betaIn},
		Session: betaRootSum,
		Lineage: betaRootLin,
		Target:  Side{Machine: m, Module: alpha, Install: alphaIn},
		Copies:  []Copy{{Summary: rootSum, Lineage: alphaRootLin}},
	}
	pRet, err := Build(ctx, retIn, Options{TargetDir: repoDir, Worktree: WorktreeMain, Notify: true})
	if err != nil {
		t.Fatalf("return Build: %v", err)
	}
	if len(pRet.Blockers) > 0 {
		t.Fatalf("return blockers: %v", pRet.Blockers)
	}
	if pRet.NoWork {
		t.Fatal("expected pRet.NoWork=false because children changed and departures clear")
	}

	actions := map[string]string{}
	for _, np := range pRet.Graph.Nodes {
		actions[string(np.SourceID)] = np.Action
	}
	if actions[string(pFwd.Placement.Key.Session)] != graphActionSame {
		t.Fatalf("expected root action=same, got %v", actions)
	}
	if actions[betaChild1ID] != graphActionAppend {
		t.Fatalf("expected child1 action=append, got %v", actions)
	}
	if actions[betaChild3ID] != graphActionNew {
		t.Fatalf("expected child3 action=new, got %v", actions)
	}

	resRet, err := Apply(ctx, pRet, retIn, Env{StateDir: stateDir})
	if err != nil {
		t.Fatalf("return Apply: %v", err)
	}

	// Untouched root and child2 must remain byte-for-byte identical.
	alphaRootAfter, _ := os.ReadFile(rootSrcPath)
	alphaChild2After, _ := os.ReadFile(child2SrcPath)
	if !bytes.Equal(alphaRootBefore, alphaRootAfter) {
		t.Fatal("untouched root was rewritten on return")
	}
	if !bytes.Equal(alphaChild2Before, alphaChild2After) {
		t.Fatal("untouched child2 was rewritten on return")
	}

	// Alpha child2 departure must be cleared (auto-unblocked!).
	c2AfterLin, _ := lineage.Read(osfs, child2SrcPath)
	if _, departed := c2AfterLin.Departed(c2SrcRepID); departed {
		t.Fatal("expected untouched child2 departure to be cleared on return")
	}
	// Root departure must also be cleared.
	rAfterLin, _ := lineage.Read(osfs, rootSrcPath)
	_, rRepID, _ := rAfterLin.Find(rootSum.Key, m.Name)
	if _, departed := rAfterLin.Departed(rRepID); departed {
		t.Fatal("expected untouched root departure to be cleared on return")
	}

	// Alpha child1 must have its original records PLUS the delta without duplicate Child1 initial records.
	c1Text, _ := os.ReadFile(filepath.Join(alphaDir, "sessions", child1ID+".jsonl"))
	if count := strings.Count(string(c1Text), "Child1 initial"); count != 1 {
		t.Fatalf("child1 original turn count = %d, want 1; content:\n%s", count, c1Text)
	}
	if !strings.Contains(string(c1Text), "DELTA-NEW") {
		t.Fatalf("child1 missing delta turn; content:\n%s", c1Text)
	}

	// Alpha child3 must exist as a newly created child session.
	var alphaChild3Path string
	for _, nr := range resRet.Graph.Nodes {
		if string(nr.SourceID) == betaChild3ID {
			alphaChild3Path = nr.Path
		}
	}
	if alphaChild3Path == "" {
		t.Fatalf("missing child3 result: %+v", resRet.Graph.Nodes)
	}
	if c3Text, rerr := os.ReadFile(alphaChild3Path); rerr != nil || !strings.Contains(string(c3Text), "Audit ok") {
		t.Fatalf("child3 file invalid (%v): %s", rerr, c3Text)
	}

	// 4. Undo return transfer cleanly restores child1, removes child3, and restores child2 departure.
	jRet, err := journal.Load(stateDir, resRet.Journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := jRet.Undo(ctx, reachOf(ctx, pRet, retIn), false); err != nil {
		t.Fatalf("undo return failed: %v", err)
	}
	if _, err := os.Stat(alphaChild3Path); !os.IsNotExist(err) {
		t.Fatalf("expected child3 removed after undo, stat=%v", err)
	}
	c1Undone, _ := os.ReadFile(filepath.Join(alphaDir, "sessions", child1ID+".jsonl"))
	if strings.Contains(string(c1Undone), "DELTA-NEW") {
		t.Fatalf("expected child1 delta reverted on undo:\n%s", c1Undone)
	}
	c2UndoneLin, _ := lineage.Read(osfs, child2SrcPath)
	if _, departed := c2UndoneLin.Departed(c2SrcRepID); !departed {
		t.Fatal("expected child2 Departed restored after undoing return")
	}

	// 5. Undo forward transfer refuses without --force (user added 139 bytes to Beta child1)
	// and succeeds cleanly with --force.
	jFwd, err := journal.Load(stateDir, resFwd.Journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := jFwd.Undo(ctx, reachOf(ctx, pFwd, fwdIn), false); err == nil || !strings.Contains(err.Error(), "changed since") {
		t.Fatalf("expected changed-since refusal on non-forced undo after Beta edits, got: %v", err)
	}
	if err := jFwd.Undo(ctx, reachOf(ctx, pFwd, fwdIn), true); err != nil {
		t.Fatalf("forced undo forward failed: %v", err)
	}
	if _, err := os.Stat(pFwd.Graph.TreePath); !os.IsNotExist(err) {
		t.Fatalf("expected target TreeManifest removed on undo, stat=%v", err)
	}
}

func TestGraphRoundTripRolloverAndDivergedKeepBoth(t *testing.T) {
	ctx := context.Background()
	homeDir := t.TempDir()
	alphaDir := filepath.Join(homeDir, ".alpha")
	gammaDir := filepath.Join(homeDir, ".gamma")
	stateDir := filepath.Join(t.TempDir(), "state")
	repoDir := filepath.Join(homeDir, "git", "demo")
	_ = os.MkdirAll(repoDir, 0o755)

	alpha := &rtMockModule{agentID: "alpha", name: "Alpha", perChildAppend: true, portableAppend: true}
	gamma := &rtMockModule{agentID: "gamma", name: "Gamma", perChildAppend: false, portableAppend: false}

	t0 := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	rootID := "a1000000-0000-4000-8000-000000000001"
	child1ID := "a1000000-0000-4000-8000-000000000002"
	child2ID := "a1000000-0000-4000-8000-000000000003"

	rootPath := seedRTSession(t, alphaDir, repoDir, rtHeader{ID: rootID, Title: "Root", Created: t0}, []rtRecord{{Anchor: "r1", Role: ir.RoleUser, Text: "Root"}})
	child1Path := seedRTSession(t, alphaDir, repoDir, rtHeader{ID: child1ID, ParentID: rootID, RootID: rootID, Edge: ir.EdgeSubagent, Title: "Child1", Created: t0}, []rtRecord{{Anchor: "c1", Role: ir.RoleUser, Text: "C1"}})
	child2Path := seedRTSession(t, alphaDir, repoDir, rtHeader{ID: child2ID, ParentID: rootID, RootID: rootID, Edge: ir.EdgeSubagent, Title: "Child2", Created: t0}, []rtRecord{{Anchor: "c2", Role: ir.RoleUser, Text: "C2"}})

	m := &host.Machine{Name: "mac", Local: true, Facts: host.Facts{Home: homeDir, OS: "darwin", Endpoint: "ep-mac"}}
	ain := agent.Install{Agent: "alpha", Present: true, Roots: map[string]string{"home": alphaDir}}
	gin := agent.Install{Agent: "gamma", Present: true, Roots: map[string]string{"home": gammaDir}}

	ah, _ := m.For(ctx, alpha.Spec(), ain, nil)
	alist, _ := alpha.List(ctx, ah, ain)
	var rootSum agent.Summary
	for _, s := range alist.Sessions {
		if string(s.Key.Session) == rootID {
			rootSum = s
		}
	}

	in := Input{Source: Side{Machine: m, Module: alpha, Install: ain}, Session: rootSum, Target: Side{Machine: m, Module: gamma, Install: gin}}
	p1, err := Build(ctx, in, Options{TargetDir: repoDir, Worktree: WorktreeMain})
	if err != nil {
		t.Fatal(err)
	}
	res1, err := Apply(ctx, p1, in, Env{StateDir: stateDir})
	if err != nil {
		t.Fatal(err)
	}

	var oldGammaChild1ID, gammaChild2Path string
	for _, nr := range res1.Graph.Nodes {
		if string(nr.SourceID) == child1ID {
			oldGammaChild1ID = string(nr.TargetID)
		}
		if string(nr.SourceID) == child2ID {
			gammaChild2Path = nr.Path
		}
	}

	// Alpha child1 moves ahead -> Gamma rollover. Also test Alpha child2 + Gamma child2 diverging.
	appendRTTurn(t, child1Path, "c1-more", ir.RoleUser, "C1 rollover turn")
	appendRTTurn(t, child2Path, "c2-alpha", ir.RoleUser, "Alpha edit")
	appendRTTurn(t, gammaChild2Path, "c2-gamma", ir.RoleUser, "Gamma conflicting edit")

	osfs := host.LocalFS()
	gh, _ := m.For(ctx, gamma.Spec(), gin, nil)
	glist, _ := gamma.List(ctx, gh, gin)
	var gammaRootCopy agent.Summary
	for _, s := range glist.Sessions {
		if s.Key.Session == p1.Placement.Key.Session {
			gammaRootCopy = s
		}
	}
	gammaRootLin, _ := lineage.Read(osfs, gammaRootCopy.Path)
	alphaRootLin, _ := lineage.Read(osfs, rootPath)
	alist, _ = alpha.List(ctx, ah, ain)
	for _, s := range alist.Sessions {
		if string(s.Key.Session) == rootID {
			rootSum = s
		}
	}

	in2 := Input{
		Source:  Side{Machine: m, Module: alpha, Install: ain},
		Session: rootSum,
		Lineage: alphaRootLin,
		Target:  Side{Machine: m, Module: gamma, Install: gin},
		Copies:  []Copy{{Summary: gammaRootCopy, Lineage: gammaRootLin}},
	}
	// Default blocks because child2 diverged.
	pBlocked, err := Build(ctx, in2, Options{TargetDir: repoDir, Worktree: WorktreeMain})
	if err != nil {
		t.Fatal(err)
	}
	if len(pBlocked.Blockers) == 0 || !strings.Contains(strings.Join(pBlocked.Blockers, "\n"), "Child2") {
		t.Fatalf("expected blocker naming diverged Child2, got %v", pBlocked.Blockers)
	}

	// KeepBoth forks Child2 while Child1 performs rollover cleanly.
	pKB, err := Build(ctx, in2, Options{TargetDir: repoDir, Worktree: WorktreeMain, Conflict: ConflictKeepBoth})
	if err != nil {
		t.Fatal(err)
	}
	if len(pKB.Blockers) > 0 {
		t.Fatalf("expected no blockers with KeepBoth, got %v", pKB.Blockers)
	}
	actions := map[string]string{}
	for _, np := range pKB.Graph.Nodes {
		actions[string(np.SourceID)] = np.Action
	}
	if actions[child1ID] != graphActionRollover {
		t.Fatalf("expected child1 rollover on !PerChildAppend module, got %v", actions)
	}
	if actions[child2ID] != graphActionNew {
		t.Fatalf("expected diverged child2 to become forked new under KeepBoth, got %v", actions)
	}

	res2, err := Apply(ctx, pKB, in2, Env{StateDir: stateDir})
	if err != nil {
		t.Fatalf("Apply KeepBoth: %v", err)
	}
	var newGammaRootPath, newGammaChild1ID string
	for _, nr := range res2.Graph.Nodes {
		if string(nr.SourceID) == rootID {
			newGammaRootPath = nr.Path
		}
		if string(nr.SourceID) == child1ID {
			newGammaChild1ID = string(nr.TargetID)
		}
	}
	if newGammaChild1ID == "" || newGammaChild1ID == oldGammaChild1ID {
		t.Fatalf("expected new rolled-over target id != %q, got %q", oldGammaChild1ID, newGammaChild1ID)
	}

	tm, err := lineage.ReadTree(osfs, newGammaRootPath)
	if err != nil || tm == nil {
		t.Fatalf("ReadTree(%q) = (%+v, %v)", newGammaRootPath, tm, err)
	}
	c1Lin, _ := lineage.Read(osfs, child1Path)
	c1Node, ok := tm.FindNodeByFamily(c1Lin.Family)
	if !ok {
		t.Fatal("missing child1 in TreeManifest")
	}
	replaced := false
	for _, r := range c1Node.Replicas {
		if string(r.Key.Session) == oldGammaChild1ID && r.ReplacedBy != nil && string(r.ReplacedBy.Session) == newGammaChild1ID {
			replaced = true
		}
	}
	if !replaced {
		t.Fatalf("expected old rollover replica %s ReplacedBy %s in %+v", oldGammaChild1ID, newGammaChild1ID, c1Node.Replicas)
	}
}
