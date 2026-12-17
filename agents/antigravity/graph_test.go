package antigravity

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestAntigravityDiscoverAndReadGraphMultiDepthAndCursors(t *testing.T) {
	ctx := context.Background()
	fh := agenttest.NewFakeHost(home)
	fh.AddBinary(binName, "1.5.31")
	m := New()
	in := agent.DefaultInstall(m.Spec(), fh)
	in.Version = "1.5.31"
	in.Present = true

	rootRepo := "/work/main-app"
	addedRepo := "/work/shared-lib"
	childWT := "/work/main-app/.worktrees/c1"
	fh.Put(rootRepo+"/.keep", []byte(""), time.Now())
	fh.Put(addedRepo+"/.keep", []byte(""), time.Now())
	fh.Put(childWT+"/.keep", []byte(""), time.Now())

	h := agent.Confine(fh, m.Spec(), in)

	rootID := "10000000-0000-4000-8000-000000000001"
	child1ID := "20000000-0000-4000-8000-000000000002"
	grandID := "30000000-0000-4000-8000-000000000003"
	forkID := "40000000-0000-4000-8000-000000000004"

	ts := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	wRoot, err := m.Write(ctx, h, in, ir.WriteRequest{
		OperationID: "op-graph-1",
		Mode:        ir.WriteNew,
		SessionID:   rootID,
		AddedDirs:   []string{addedRepo},
		Header:      ir.Header{CWD: rootRepo, Title: "Coordinator", GitBranch: "main", Created: ts},
		Items: []ir.Item{
			{Node: "r1", Role: ir.RoleUser, Text: "Coordinate session", Time: ts},
			{Node: "r2", Role: ir.RoleAgent, Text: "Spawning worker", Time: ts.Add(time.Second)},
		},
	})
	if err != nil {
		t.Fatalf("Write root: %v", err)
	}

	wChild1, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "op-graph-1:child1",
		Mode:        ir.WriteNew,
		SessionID:   child1ID,
		ParentID:    rootID,
		RootID:      rootID,
		Depth:       1,
		Edge:        ir.EdgeSubagent,
		Role:        "Worker One",
		TypeName:    "research",
		Header:      ir.Header{CWD: childWT, Title: "Child Worktree", GitBranch: "feat-x", Created: ts},
		Items: []ir.Item{
			{Node: "c1", Role: ir.RoleUser, Text: "Investigate module A", Time: ts},
			{Node: "c2", Role: ir.RoleAgent, Text: "Module A uses TOKEN-1111", Time: ts.Add(time.Second)},
		},
	})
	if err != nil {
		t.Fatalf("WriteChild child1: %v", err)
	}

	wGrand, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "op-graph-1:grand",
		Mode:        ir.WriteNew,
		SessionID:   grandID,
		ParentID:    child1ID,
		RootID:      rootID,
		Depth:       2,
		Edge:        ir.EdgeSubagent,
		Role:        "Deep Tracer",
		TypeName:    "research",
		Header:      ir.Header{CWD: childWT, Title: "Depth 2 Subagent", Created: ts},
		Items: []ir.Item{
			{Node: "g1", Role: ir.RoleUser, Text: "Trace leaf call", Time: ts},
			{Node: "g2", Role: ir.RoleAgent, Text: "Leaf TOKEN-2222", Time: ts.Add(time.Second)},
		},
	})
	if err != nil {
		t.Fatalf("WriteChild grand: %v", err)
	}

	wFork, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "op-graph-1:fork",
		Mode:        ir.WriteNew,
		SessionID:   forkID,
		Edge:        ir.EdgeFork,
		ForkFromID:  rootID,
		Header:      ir.Header{CWD: rootRepo, Title: "Alt Approach Fork", Created: ts},
		Items: []ir.Item{
			{Node: "f1", Role: ir.RoleUser, Text: "Try alternate fix", Time: ts},
			{Node: "f2", Role: ir.RoleAgent, Text: "Alt fix tested", Time: ts.Add(time.Second)},
		},
	})
	if err != nil {
		t.Fatalf("WriteChild fork: %v", err)
	}

	children := []agent.WrittenChild{
		{SourceID: "s-c1", TargetID: agent.SessionID(child1ID), ParentID: agent.SessionID(rootID), Edge: ir.EdgeSubagent, Role: "Worker One", TypeName: "research", Title: "Child Worktree", CWD: childWT, Path: wChild1.Path, Result: wChild1},
		{SourceID: "s-g1", TargetID: agent.SessionID(grandID), ParentID: agent.SessionID(child1ID), Edge: ir.EdgeSubagent, Role: "Deep Tracer", TypeName: "research", Title: "Depth 2 Subagent", CWD: childWT, Path: wGrand.Path, Result: wGrand},
		{SourceID: "s-f1", TargetID: agent.SessionID(forkID), ParentID: agent.SessionID(rootID), Edge: ir.EdgeFork, Title: "Alt Approach Fork", CWD: rootRepo, Path: wFork.Path, Result: wFork},
	}
	notes := []ir.SharedArtifact{{Name: "plan.md", RelPath: "plan.md", Content: []byte("SHARED-PLAN-BODY\n")}}
	if err := m.FinalizeGraph(ctx, h, in, agent.SessionKey{Agent: id, Session: agent.SessionID(rootID)}, children, notes); err != nil {
		t.Fatalf("FinalizeGraph: %v", err)
	}

	// Write a minimal .hopsesh-tree.json beside root anchor recording the fork link, just as move does.
	fh.Put(anchorOf(h, in, agent.SessionID(rootID))+".hopsesh-tree.json", []byte(`{"hopseshTree":"tree/1","treeId":"t1","rootFamily":"f-root","nodes":[{"nodeFamily":"f-fork","parentFamily":"f-root","edge":"fork","replicas":[{"endpoint":"ep","key":{"agent":"antigravity","session":"`+forkID+`"}}]}]}`), ts)

	listing, err := m.List(ctx, h, in)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	var rootSum agent.Summary
	for _, s := range listing.Sessions {
		if string(s.Key.Session) == rootID {
			rootSum = s
		}
	}
	if rootSum.Key.Session == "" || rootSum.Subagents != 2 {
		t.Fatalf("expected root in List with 2 subagent descendants, got %+v", rootSum)
	}

	// 1. DiscoverGraph default (children, no forks).
	gs, err := m.DiscoverGraph(ctx, h, in, rootSum, agent.GraphOptions{IncludeChildren: true})
	if err != nil {
		t.Fatalf("DiscoverGraph: %v", err)
	}
	if len(gs.Nodes) != 3 || len(gs.NotePaths) != 1 {
		t.Fatalf("DiscoverGraph nodes=%d notes=%d, want 3 nodes and 1 note: %+v", len(gs.Nodes), len(gs.NotePaths), gs)
	}
	if !strings.Contains(strings.Join(gs.Nodes[0].Workspace.AddedDirs, ","), addedRepo) {
		t.Fatalf("root AddedDirs = %v, want %s", gs.Nodes[0].Workspace.AddedDirs, addedRepo)
	}
	if gs.Nodes[1].Role != "Worker One" || gs.Nodes[1].TypeName != "research" || gs.Nodes[1].Workspace.CWD != childWT {
		t.Fatalf("unexpected child1 summary: %+v", gs.Nodes[1])
	}
	if gs.Nodes[2].ParentID != agent.SessionID(child1ID) || gs.Nodes[2].Depth != 2 || gs.Nodes[2].Role != "Deep Tracer" {
		t.Fatalf("unexpected grand summary: %+v", gs.Nodes[2])
	}

	// 2. DiscoverGraph with forks & OnlyChildren filtering (preserving ancestor chain to depth-2 child).
	gsOnly, err := m.DiscoverGraph(ctx, h, in, rootSum, agent.GraphOptions{
		IncludeChildren: true,
		IncludeForks:    true,
		OnlyChildren:    []string{"Deep Tracer"},
	})
	if err != nil {
		t.Fatalf("DiscoverGraph OnlyChildren: %v", err)
	}
	if len(gsOnly.Nodes) != 3 || string(gsOnly.Nodes[2].Key.Session) != grandID {
		t.Fatalf("expected root -> child1 -> grand ancestor chain, got %+v", gsOnly.Nodes)
	}

	// 3. MaxDepth = 1 excludes depth-2 grandchild.
	gsDepth1, err := m.DiscoverGraph(ctx, h, in, rootSum, agent.GraphOptions{IncludeChildren: true, MaxDepth: 1})
	if err != nil {
		t.Fatalf("DiscoverGraph MaxDepth=1: %v", err)
	}
	if len(gsDepth1.Nodes) != 2 {
		t.Fatalf("expected 2 nodes at MaxDepth=1, got %+v", gsDepth1.Nodes)
	}

	// 4. ReadGraph full & with incremental cursors.
	full, err := m.ReadGraph(ctx, h, in, rootSum, nil, agent.GraphOptions{IncludeChildren: true, IncludeForks: true})
	if err != nil {
		t.Fatalf("ReadGraph: %v", err)
	}
	if len(full.Nodes) != 4 || len(full.Notes) != 1 || string(full.Notes[0].Content) != "SHARED-PLAN-BODY\n" {
		t.Fatalf("unexpected ReadGraph output: nodes=%d notes=%+v", len(full.Nodes), full.Notes)
	}

	cursors := map[agent.SessionID]ir.Cursor{
		agent.SessionID(rootID):   wRoot.Cursor,
		agent.SessionID(child1ID): wChild1.Cursor,
		agent.SessionID(grandID):  wGrand.Cursor,
		agent.SessionID(forkID):   wFork.Cursor,
	}
	delta, err := m.ReadGraph(ctx, h, in, rootSum, cursors, agent.GraphOptions{IncludeChildren: true, IncludeForks: true})
	if err != nil {
		t.Fatalf("ReadGraph with cursors: %v", err)
	}
	for _, n := range delta.Nodes {
		if len(n.Segment.Nodes) != 0 {
			t.Fatalf("expected 0 new nodes after exact cursor on %s, got %d", n.ID, len(n.Segment.Nodes))
		}
	}
}

func TestAntigravityGraphConformance(t *testing.T) {
	rootID := "10000000-0000-4000-8000-000000000001"
	child1ID := "20000000-0000-4000-8000-000000000002"
	rootRepo := "/work/main-app"
	m := New()

	agenttest.RunGraph(t, m, func(t *testing.T) *agenttest.FakeHost {
		ctx := context.Background()
		fh := agenttest.NewFakeHost(home)
		fh.AddBinary(binName, "1.5.31")
		fh.Put(rootRepo+"/.keep", []byte(""), time.Now())
		fh.Put(home+"/.gemini/antigravity-cli/conversations/.keep", []byte(""), time.Now())
		in, err := m.Detect(ctx, fh)
		if err != nil {
			t.Fatal(err)
		}
		h := agent.Confine(fh, m.Spec(), in)
		ts := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
		if _, err := m.Write(ctx, h, in, ir.WriteRequest{
			OperationID: "conf-root",
			Mode:        ir.WriteNew,
			SessionID:   rootID,
			Header:      ir.Header{CWD: rootRepo, Title: "Root", Created: ts},
			Items: []ir.Item{
				{Node: "r1", Role: ir.RoleUser, Text: "Root prompt", Time: ts},
				{Node: "r2", Role: ir.RoleAgent, Text: "Root reply", Time: ts.Add(time.Second)},
			},
		}); err != nil {
			t.Fatalf("Write root: %v", err)
		}
		wChild, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
			OperationID: "conf-child",
			Mode:        ir.WriteNew,
			SessionID:   child1ID,
			ParentID:    rootID,
			RootID:      rootID,
			Depth:       1,
			Edge:        ir.EdgeSubagent,
			Role:        "Worker",
			TypeName:    "research",
			Header:      ir.Header{CWD: rootRepo, Title: "Child", Created: ts},
			Items: []ir.Item{
				{Node: "c1", Role: ir.RoleUser, Text: "Child task", Time: ts},
				{Node: "c2", Role: ir.RoleAgent, Text: "Child result", Time: ts.Add(time.Second)},
			},
		})
		if err != nil {
			t.Fatalf("WriteChild: %v", err)
		}
		if err := m.FinalizeGraph(ctx, h, in, agent.SessionKey{Agent: id, Session: agent.SessionID(rootID)}, []agent.WrittenChild{{
			SourceID: agent.SessionID(child1ID), TargetID: agent.SessionID(child1ID), ParentID: agent.SessionID(rootID),
			Edge: ir.EdgeSubagent, Role: "Worker", TypeName: "research", CWD: rootRepo, Path: wChild.Path, Result: wChild,
		}}, nil); err != nil {
			t.Fatalf("FinalizeGraph: %v", err)
		}
		return fh
	}, agent.SessionID(rootID))
}

func TestDiscoverGraphIncludesLineageForks(t *testing.T) {
	ctx := context.Background()
	fh := agenttest.NewFakeHost(home)
	fh.AddBinary(binName, "1.5.31")
	rootRepo := "/work/fork-test"
	fh.Put(rootRepo+"/.keep", []byte(""), time.Now())
	m := New()
	in := agent.DefaultInstall(m.Spec(), fh)
	in.Version = "1.5.31"
	in.Present = true
	h := agent.Confine(fh, m.Spec(), in)

	rootID := "11111111-0000-4000-8000-000000000001"
	forkID := "22222222-0000-4000-8000-000000000002"
	ts := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)
	for _, cid := range []string{rootID, forkID} {
		if _, err := m.Write(ctx, h, in, ir.WriteRequest{
			OperationID: "lin-" + cid,
			Mode:        ir.WriteNew,
			SessionID:   cid,
			Header:      ir.Header{CWD: rootRepo, Title: "Sess " + cid[:4], Created: ts},
			Items:       []ir.Item{{Node: "u1", Role: ir.RoleUser, Text: "Hello", Time: ts}},
		}); err != nil {
			t.Fatalf("Write %s: %v", cid, err)
		}
	}
	fh.Put(anchorOf(h, in, agent.SessionID(rootID))+".hopsesh.json", []byte(`{"family":"fam-1","branch":"b-root","branches":[{"id":"b-root"}]}`), ts)
	fh.Put(anchorOf(h, in, agent.SessionID(forkID))+".hopsesh.json", []byte(`{"family":"fam-1","branch":"b-fork","branches":[{"id":"b-root"},{"id":"b-fork","parent":"b-root"}]}`), ts)

	rootSum := agent.Summary{Key: agent.SessionKey{Agent: id, Session: agent.SessionID(rootID)}, Path: anchorOf(h, in, agent.SessionID(rootID)), CWD: rootRepo}
	gs, err := m.DiscoverGraph(ctx, h, in, rootSum, agent.GraphOptions{IncludeChildren: true, IncludeForks: true})
	if err != nil {
		t.Fatalf("DiscoverGraph: %v", err)
	}
	if len(gs.Nodes) != 2 || string(gs.Nodes[1].Key.Session) != forkID || gs.Nodes[1].Edge != ir.EdgeFork {
		t.Fatalf("expected lineage fork %s with EdgeFork, got %+v", forkID, gs.Nodes)
	}
}

func TestDiscoverGraphDiscoversSubagentsWhenSummaryCacheOmitsParent(t *testing.T) {
	ctx := context.Background()
	fh := agenttest.NewFakeHost(home)
	fh.AddBinary(binName, "1.5.31")
	m := New()
	in := agent.DefaultInstall(m.Spec(), fh)
	in.Version = "1.5.31"
	in.Present = true
	h := agent.Confine(fh, m.Spec(), in)

	fh.Put(demoDir+"/.keep", []byte(""), time.Now())
	rootID := "10000000-0000-4000-8000-000000000011"
	sideChildID := "20000000-0000-4000-8000-000000000022"
	blobChildID := "30000000-0000-4000-8000-000000000033"
	ts := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)

	if _, err := m.Write(ctx, h, in, ir.WriteRequest{
		OperationID: "cache-gap-root",
		Mode:        ir.WriteNew,
		SessionID:   rootID,
		Header:      ir.Header{CWD: demoDir, Title: "Main", Created: ts},
		Items:       []ir.Item{{Node: "r1", Role: ir.RoleUser, Text: "Hello", Time: ts}},
	}); err != nil {
		t.Fatalf("Write root: %v", err)
	}
	wSide, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "cache-gap-side",
		Mode:        ir.WriteNew,
		SessionID:   sideChildID,
		ParentID:    rootID,
		RootID:      rootID,
		Depth:       1,
		Edge:        ir.EdgeSubagent,
		Role:        "Sidecar Worker",
		TypeName:    "worker",
		Header:      ir.Header{CWD: demoDir, Title: "Sidecar Child", Created: ts},
		Items:       []ir.Item{{Node: "s1", Role: ir.RoleUser, Text: "Side task", Time: ts}},
	})
	if err != nil {
		t.Fatalf("WriteChild side: %v", err)
	}
	if err := m.FinalizeGraph(ctx, h, in, agent.SessionKey{Agent: id, Session: agent.SessionID(rootID)}, []agent.WrittenChild{{
		SourceID: agent.SessionID(sideChildID), TargetID: agent.SessionID(sideChildID), ParentID: agent.SessionID(rootID),
		Edge: ir.EdgeSubagent, Role: "Sidecar Worker", TypeName: "worker", CWD: demoDir, Path: wSide.Path, Result: wSide,
	}}, nil); err != nil {
		t.Fatalf("FinalizeGraph: %v", err)
	}
	if _, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "cache-gap-blob",
		Mode:        ir.WriteNew,
		SessionID:   blobChildID,
		ParentID:    rootID,
		RootID:      rootID,
		Depth:       1,
		Edge:        ir.EdgeSubagent,
		Role:        "Blob Worker",
		TypeName:    "worker",
		Header:      ir.Header{CWD: demoDir, Title: "Blob Child", Created: ts},
		Items:       []ir.Item{{Node: "b1", Role: ir.RoleUser, Text: "Blob task", Time: ts}},
	}); err != nil {
		t.Fatalf("WriteChild blob: %v", err)
	}

	// Simulate summaries cache populated without parent_conversation_id or nesting_depth.
	addSummary(t, fh, cliDir, rootID, "Main", "Hello", "", 0, "CASCADE_RUN_STATUS_IDLE")
	addSummary(t, fh, cliDir, sideChildID, "Sidecar Child", "Side task", "", 0, "CASCADE_RUN_STATUS_IDLE")
	addSummary(t, fh, cliDir, blobChildID, "Blob Child", "Blob task", "", 0, "CASCADE_RUN_STATUS_IDLE")

	rootSum := agent.Summary{Key: agent.SessionKey{Agent: id, Session: agent.SessionID(rootID)}, Path: anchorOf(h, in, agent.SessionID(rootID)), CWD: demoDir, Subagents: 2}
	gs, err := m.DiscoverGraph(ctx, h, in, rootSum, agent.DefaultGraphOptions())
	if err != nil {
		t.Fatalf("DiscoverGraph: %v", err)
	}
	if len(gs.Nodes) != 3 {
		t.Fatalf("expected 3 nodes (root + sidecar + blob child), got %d: %+v", len(gs.Nodes), gs.Nodes)
	}
}
