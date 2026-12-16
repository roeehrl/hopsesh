package codex

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestCodexGraphConformance(t *testing.T) {
	agenttest.RunGraph(t, New(), newHost, t1)
}

func TestCodexDiscoverAndReadGraphMultiDepthAndForks(t *testing.T) {
	ctx := context.Background()
	fh := newHost(t)
	m := New()
	in, err := m.Detect(ctx, fh)
	if err != nil {
		t.Fatal(err)
	}
	h := agent.Confine(fh, m.Spec(), in)

	if !agent.Has(m, agent.CapGraph) {
		t.Fatal("expected Codex module to expose CapGraph")
	}

	rootID := "01a0fe1c-0000-7000-8000-100000000001"
	child1ID := "01a0fe1c-0000-7000-8000-100000000002"
	grandID := "01a0fe1c-0000-7000-8000-100000000003"
	forkID := "01a0fe1c-0000-7000-8000-100000000004"

	repoDir := "/home/u/git/demo"
	wtDir := "/home/u/git/demo/.worktrees/c1"
	fh.Put(wtDir+"/.keep", []byte(""), time.Now())

	ts := time.Date(2026, 10, 2, 12, 0, 0, 0, time.UTC)
	if _, err := m.Write(ctx, h, in, ir.WriteRequest{
		OperationID: "cx-graph-1",
		Mode:        ir.WriteNew,
		SessionID:   rootID,
		Header:      ir.Header{CWD: repoDir, Title: "Codex Coordinator", GitBranch: "main", Created: ts},
		Items: []ir.Item{
			{Node: "r1", Role: ir.RoleUser, Text: "Coordinate release checks", Time: ts},
			{Node: "r2", Role: ir.RoleAgent, Text: "Spawning worker", Time: ts.Add(time.Second)},
		},
	}); err != nil {
		t.Fatalf("Write root: %v", err)
	}

	wChild1, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "cx-graph-1:child1",
		Mode:        ir.WriteNew,
		SessionID:   child1ID,
		ParentID:    rootID,
		Depth:       1,
		Edge:        ir.EdgeSubagent,
		Name:        "sdk-worker",
		Role:        "worker",
		Header:      ir.Header{CWD: wtDir, Title: "Child Worker", GitBranch: "feat/sdk", Created: ts.Add(2 * time.Second)},
		Items: []ir.Item{
			{Node: "c1", Role: ir.RoleUser, Text: "Check SDK build", Time: ts.Add(2 * time.Second)},
			{Node: "c2", Role: ir.RoleAgent, Text: "SDK build CX-CHILD-101", Time: ts.Add(3 * time.Second)},
		},
	})
	if err != nil {
		t.Fatalf("WriteChild child1: %v", err)
	}

	if _, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "cx-graph-1:grand",
		Mode:        ir.WriteNew,
		SessionID:   grandID,
		ParentID:    child1ID,
		Depth:       2,
		Edge:        ir.EdgeSubagent,
		Name:        "leaf-auditor",
		Role:        "auditor",
		Header:      ir.Header{CWD: wtDir, Title: "Grandchild Auditor", Created: ts.Add(4 * time.Second)},
		Items: []ir.Item{
			{Node: "g1", Role: ir.RoleUser, Text: "Inspect API", Time: ts.Add(4 * time.Second)},
			{Node: "g2", Role: ir.RoleAgent, Text: "Leaf CX-GRAND-202", Time: ts.Add(5 * time.Second)},
		},
	}); err != nil {
		t.Fatalf("WriteChild grand: %v", err)
	}

	if _, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "cx-graph-1:fork",
		Mode:        ir.WriteNew,
		SessionID:   forkID,
		ParentID:    rootID,
		ForkFromID:  rootID,
		Edge:        ir.EdgeFork,
		Header:      ir.Header{CWD: repoDir, Title: "Alt Fork", Created: ts.Add(6 * time.Second)},
		Items: []ir.Item{
			{Node: "f1", Role: ir.RoleUser, Text: "Explore fork path", Time: ts.Add(6 * time.Second)},
			{Node: "f2", Role: ir.RoleAgent, Text: "Fork CX-FORK-303", Time: ts.Add(7 * time.Second)},
		},
	}); err != nil {
		t.Fatalf("WriteChild fork: %v", err)
	}

	if err := m.FinalizeGraph(ctx, h, in, agent.SessionKey{Agent: id, Session: agent.SessionID(rootID)}, nil, []ir.SharedArtifact{
		{RelPath: "notes/handover.md", Name: "handover.md", Content: []byte("CX-SHARED-NOTE\n")},
	}); err != nil {
		t.Fatalf("FinalizeGraph: %v", err)
	}

	// List must still exclude thread_spawn subagent threads while listing root and fork.
	listing, err := m.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	listedIDs := map[string]bool{}
	var rootSum agent.Summary
	for _, s := range listing.Sessions {
		listedIDs[string(s.Key.Session)] = true
		if string(s.Key.Session) == rootID {
			rootSum = s
		}
	}
	if rootSum.Key.Session == "" {
		t.Fatal("root thread missing from List")
	}
	if listedIDs[child1ID] || listedIDs[grandID] {
		t.Fatalf("List must exclude thread_spawn subagents, got %v", listedIDs)
	}
	if !listedIDs[forkID] {
		t.Fatal("native fork should still be listed")
	}

	// Default GraphOptions discovers root + child1 + grand (excludes fork).
	gsDefault, err := m.DiscoverGraph(ctx, h, in, rootSum, agent.DefaultGraphOptions())
	if err != nil {
		t.Fatalf("DiscoverGraph default: %v", err)
	}
	if len(gsDefault.Nodes) != 3 {
		t.Fatalf("expected 3 nodes (root+child+grand), got %d: %+v", len(gsDefault.Nodes), gsDefault.Nodes)
	}
	if len(gsDefault.NotePaths) != 1 || !strings.HasSuffix(gsDefault.NotePaths[0], "/handover.md") {
		t.Fatalf("unexpected note paths: %v", gsDefault.NotePaths)
	}
	if gsDefault.Nodes[2].Depth != 2 || string(gsDefault.Nodes[2].ParentID) != child1ID {
		t.Fatalf("unexpected grandchild summary: %+v", gsDefault.Nodes[2])
	}

	// MaxDepth 1 excludes grandchild.
	gsDepth1, err := m.DiscoverGraph(ctx, h, in, rootSum, agent.GraphOptions{IncludeChildren: true, MaxDepth: 1})
	if err != nil {
		t.Fatalf("DiscoverGraph maxDepth=1: %v", err)
	}
	if len(gsDepth1.Nodes) != 2 {
		t.Fatalf("expected 2 nodes at depth 1, got %d", len(gsDepth1.Nodes))
	}

	// OnlyChildren selects grandchild + its ancestor chain (root + child1 + grand).
	gsOnlyGrand, err := m.DiscoverGraph(ctx, h, in, rootSum, agent.GraphOptions{
		IncludeChildren: true,
		IncludeForks:    true,
		OnlyChildren:    []string{grandID},
	})
	if err != nil {
		t.Fatalf("DiscoverGraph OnlyChildren: %v", err)
	}
	if len(gsOnlyGrand.Nodes) != 3 {
		t.Fatalf("expected root+child1+grand for OnlyChildren=[grandID], got %d", len(gsOnlyGrand.Nodes))
	}

	// IncludeForks + ReadGraph loads all 4 nodes and shared notes cleanly.
	gFull, err := m.ReadGraph(ctx, h, in, rootSum, nil, agent.GraphOptions{IncludeChildren: true, IncludeForks: true})
	if err != nil {
		t.Fatalf("ReadGraph full: %v", err)
	}
	if err := gFull.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if len(gFull.Nodes) != 4 || len(gFull.Notes) != 1 || string(gFull.Notes[0].Content) != "CX-SHARED-NOTE\n" {
		t.Fatalf("unexpected ReadGraph output: nodes=%d notes=%+v", len(gFull.Nodes), gFull.Notes)
	}
	for _, n := range gFull.Nodes {
		if n.ID == child1ID {
			if n.Workspace.CWD != wtDir || n.Workspace.GitBranch != "feat/sdk" || n.Name != "sdk-worker" || n.Role != "worker" {
				t.Fatalf("unexpected child1 metadata: %+v", n)
			}
		}
	}

	// Incremental cursors return 0 new nodes when unchanged.
	cursors := map[agent.SessionID]ir.Cursor{}
	for _, n := range gFull.Nodes {
		cursors[agent.SessionID(n.ID)] = n.Segment.Cursor
	}
	gInc0, err := m.ReadGraph(ctx, h, in, rootSum, cursors, agent.GraphOptions{IncludeChildren: true, IncludeForks: true})
	if err != nil {
		t.Fatalf("ReadGraph incremental unchanged: %v", err)
	}
	for _, n := range gInc0.Nodes {
		if len(n.Segment.Nodes) != 0 {
			t.Fatalf("expected 0 delta nodes on %s, got %d", n.ID, len(n.Segment.Nodes))
		}
	}

	// WriteAppend onto subagent child1 (hidden from List), first with stale Expect -> ErrDiverged, then valid Expect.
	if _, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "cx-graph-1:append-stale",
		Mode:        ir.WriteAppend,
		SessionID:   child1ID,
		TargetPath:  wChild1.Path,
		Expect:      ir.Cursor{Offset: wChild1.Cursor.Offset - 1, Head: wChild1.Cursor.Head},
		Header:      ir.Header{CWD: wtDir},
		Items:       []ir.Item{{Node: "bad", Role: ir.RoleUser, Text: "stale"}},
	}); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("expected ErrDiverged on stale subagent append, got %v", err)
	}

	if _, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "cx-graph-1:append-ok",
		Mode:        ir.WriteAppend,
		SessionID:   child1ID,
		TargetPath:  wChild1.Path,
		Expect:      wChild1.Cursor,
		Header:      ir.Header{CWD: wtDir},
		Items: []ir.Item{
			{Node: "c3", Role: ir.RoleUser, Text: "Continue SDK task", Time: ts.Add(10 * time.Second)},
			{Node: "c4", Role: ir.RoleAgent, Text: "CX-CHILD-APPENDED", Time: ts.Add(11 * time.Second)},
		},
	}); err != nil {
		t.Fatalf("WriteChild append on subagent: %v", err)
	}

	gInc1, err := m.ReadGraph(ctx, h, in, rootSum, cursors, agent.GraphOptions{IncludeChildren: true, IncludeForks: true})
	if err != nil {
		t.Fatalf("ReadGraph after append: %v", err)
	}
	var gotAppend bool
	for _, n := range gInc1.Nodes {
		if n.ID == child1ID {
			if len(n.Segment.Nodes) != 2 {
				t.Fatalf("expected 2 appended nodes on child1, got %d", len(n.Segment.Nodes))
			}
			gotAppend = strings.Contains(n.Segment.Nodes[1].Text, "CX-CHILD-APPENDED")
		} else if len(n.Segment.Nodes) != 0 {
			t.Fatalf("expected 0 new nodes on untouched %s, got %d", n.ID, len(n.Segment.Nodes))
		}
	}
	if !gotAppend {
		t.Fatal("did not read back appended subagent turn")
	}

	// Bundle + PlanMove include descendant rollouts and shared notes.
	bundle, err := m.Bundle(ctx, h, in, rootSum)
	if err != nil {
		t.Fatalf("Bundle: %v", err)
	}
	var foundChild1, foundGrand, foundNote bool
	for _, bf := range bundle.Files {
		if strings.HasSuffix(bf.Rel, "-"+child1ID+".jsonl") && bf.Role == agent.RoleSide {
			foundChild1 = true
		}
		if strings.HasSuffix(bf.Rel, "-"+grandID+".jsonl") && bf.Role == agent.RoleSide {
			foundGrand = true
		}
		if bf.Rel == "hopsesh/codex/trees/"+rootID+"/notes/notes/handover.md" && bf.Role == agent.RoleSide {
			foundNote = true
		}
	}
	if !foundChild1 || !foundGrand || !foundNote {
		t.Fatalf("missing files in Bundle (child1=%v grand=%v note=%v): %+v", foundChild1, foundGrand, foundNote, bundle.Files)
	}
	newRootID := "01a0fe1c-0000-7000-8000-999999999999"
	mp, err := m.PlanMove(in, in, rootSum, bundle, agent.Placement{Key: agent.SessionKey{Agent: id, Session: agent.SessionID(newRootID)}, SourceID: agent.SessionID(rootID), CWD: repoDir})
	if err != nil {
		t.Fatalf("PlanMove: %v", err)
	}
	var movedNote bool
	for _, pf := range mp.Files {
		if pf.ToRel == "hopsesh/codex/trees/"+newRootID+"/notes/notes/handover.md" {
			movedNote = true
		}
	}
	if !movedNote {
		t.Fatalf("expected note path rewritten for rename in PlanMove: %+v", mp.Files)
	}
}

func TestCodexLiveProbeIncludesSubagents(t *testing.T) {
	ctx := context.Background()
	fh := newHost(t)
	m := New()
	in, err := m.Detect(ctx, fh)
	if err != nil {
		t.Fatal(err)
	}
	h := agent.Confine(fh, m.Spec(), in)

	childID := "01a0fe1c-0000-7000-8000-000000000002"
	fh.LocksHeld[path.Join(in.Root(home), "thread-writer-locks", childID+".lock")] = true

	var rootSum agent.Summary
	l, err := m.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range l.Sessions {
		if string(s.Key.Session) == t1 {
			rootSum = s
		}
	}
	if rootSum.Subagents != 1 {
		t.Fatalf("expected fixture root t1 to count 1 subagent in List(), got %d", rootSum.Subagents)
	}
	gs, err := m.DiscoverGraph(ctx, h, in, rootSum, agent.DefaultGraphOptions())
	if err != nil {
		t.Fatal(err)
	}
	if len(gs.Nodes) != 2 {
		t.Fatalf("expected fixture root t1 + subagent t2, got %d nodes", len(gs.Nodes))
	}
	if gs.Nodes[0].Live.State != agent.Live || gs.Nodes[1].Live.State != agent.Live {
		t.Fatalf("expected both root and subagent live, got %+v and %+v", gs.Nodes[0].Live, gs.Nodes[1].Live)
	}

	// Sanity check session_meta JSON structure emitted for child.
	raw, err := fh.FS().ReadFile(gs.Nodes[1].Summary.Path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var rec line
	_ = json.Unmarshal([]byte(strings.Split(string(raw), "\n")[0]), &rec)
	var mt meta
	_ = json.Unmarshal(rec.Payload, &mt)
	if parent, _, _, _, ok := parseSubagentSource(mt.Source); !ok || parent != t1 {
		t.Fatalf("unexpected fixture subagent source: %s", mt.Source)
	}
}
