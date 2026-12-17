package opencode

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/testkit/fakeopencode"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestOpenCodeGraphConformance(t *testing.T) {
	agenttest.RunGraph(t, New(), func(t *testing.T) *agenttest.FakeHost {
		fh, _ := newMachine(t, setup{})
		return fh
	}, sesSubagent)
}

func TestOpenCodeDiscoverReadWriteAndBundleGraph(t *testing.T) {
	fh, _ := newMachine(t, setup{})
	m, h, in := open(t, fh)

	if !agent.Has(m, agent.CapGraph) {
		t.Fatal("expected OpenCode module to expose CapGraph")
	}

	l := listing(t, m, h, in)
	rootSub := l[sesSubagent]
	rootFiles := l[sesFiles]

	// 1. Subagent discovery on sesSubagent -> sesChild.
	gs, err := m.DiscoverGraph(ctx, h, in, rootSub, agent.DefaultGraphOptions())
	if err != nil {
		t.Fatalf("DiscoverGraph sesSubagent: %v", err)
	}
	if len(gs.Nodes) != 2 || gs.Nodes[1].Key.Session != sesChild || gs.Nodes[1].Edge != ir.EdgeSubagent {
		t.Fatalf("unexpected subagent graph: %+v", gs.Nodes)
	}

	// 2. Native fork discovery on sesFiles (sesForkAll, sesForkPre).
	gsNoForks, err := m.DiscoverGraph(ctx, h, in, rootFiles, agent.GraphOptions{IncludeChildren: true, IncludeForks: false})
	if err != nil {
		t.Fatal(err)
	}
	if len(gsNoForks.Nodes) != 1 {
		t.Fatalf("expected 1 node on sesFiles without IncludeForks, got %d", len(gsNoForks.Nodes))
	}
	gsWithForks, err := m.DiscoverGraph(ctx, h, in, rootFiles, agent.GraphOptions{IncludeChildren: true, IncludeForks: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(gsWithForks.Nodes) != 3 {
		t.Fatalf("expected 3 nodes (root + 2 forks) on sesFiles with IncludeForks, got %d: %+v", len(gsWithForks.Nodes), gsWithForks.Nodes)
	}
	for _, n := range gsWithForks.Nodes[1:] {
		if n.Edge != ir.EdgeFork || n.ParentID != sesFiles {
			t.Fatalf("expected EdgeFork parented to sesFiles, got %+v", n)
		}
	}

	// 3. API fallback discovery (unreadable SQL -> apiSessions) discovers sesSubagent -> sesChild.
	apiHost := agent.Confine(placedSQL{fh}, m.Spec(), in)
	gsAPI, err := m.DiscoverGraph(ctx, apiHost, in, rootSub, agent.DefaultGraphOptions())
	if err != nil {
		t.Fatalf("DiscoverGraph API fallback: %v", err)
	}
	if len(gsAPI.Nodes) != 2 || gsAPI.Nodes[1].Key.Session != sesChild {
		t.Fatalf("API fallback missed child: %+v", gsAPI.Nodes)
	}

	// 4. WriteChild for EdgeSubagent (imports with parentID) & EdgeFork (top-level), plus FinalizeGraph notes.
	ts := time.Now().UTC()
	childNewID := m.NewSessionID(in, ts)
	wChild, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "oc-graph-child-1",
		Mode:        ir.WriteNew,
		SessionID:   string(childNewID),
		ParentID:    sesSubagent,
		RootID:      sesSubagent,
		Depth:       1,
		Edge:        ir.EdgeSubagent,
		Header:      ir.Header{CWD: home + "/git/demo", Title: "OC Child", Created: ts},
		Items: []ir.Item{
			{Node: "n1", Role: ir.RoleUser, Text: "Do child task", Time: ts},
			{Node: "n2", Role: ir.RoleAgent, Text: "OC-CHILD-3344", Time: ts.Add(time.Second)},
		},
	})
	if err != nil {
		t.Fatalf("WriteChild EdgeSubagent: %v", err)
	}
	anchorBytes, err := h.FS().ReadFile(wChild.Path, 1<<20)
	if err != nil {
		t.Fatalf("reading written child anchor: %v", err)
	}
	placed, err := parsePlaced(wChild.Path, anchorBytes)
	if err != nil {
		t.Fatalf("parsePlaced on child anchor: %v", err)
	}
	transferBytes, err := placed.transfer()
	if err != nil {
		t.Fatalf("transfer on child anchor: %v", err)
	}
	if dropped, err := fakeopencode.CheckTransfer(transferBytes); err != nil || len(dropped) > 0 {
		t.Fatalf("CheckTransfer on child anchor: err=%v dropped=%v", err, dropped)
	}

	// WriteAppend is unsupported by OpenCode.
	if _, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		Mode:      ir.WriteAppend,
		SessionID: string(childNewID),
		Header:    ir.Header{CWD: home + "/git/demo"},
		Items:     []ir.Item{{Node: "x", Role: ir.RoleUser, Text: "append"}},
	}); !errors.Is(err, agent.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported for WriteAppend, got %v", err)
	}

	forkNewID := m.NewSessionID(in, ts.Add(time.Millisecond))
	if _, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "oc-graph-fork-1",
		Mode:        ir.WriteNew,
		SessionID:   string(forkNewID),
		ParentID:    sesSubagent,
		RootID:      sesSubagent,
		Edge:        ir.EdgeFork,
		ForkFromID:  sesSubagent,
		Header:      ir.Header{CWD: home + "/git/demo", Title: "OC Fork", Created: ts},
		Items: []ir.Item{
			{Node: "f1", Role: ir.RoleUser, Text: "Try fork", Time: ts},
			{Node: "f2", Role: ir.RoleAgent, Text: "OC-FORK-5566", Time: ts.Add(time.Second)},
		},
	}); err != nil {
		t.Fatalf("WriteChild EdgeFork: %v", err)
	}

	if err := m.FinalizeGraph(ctx, h, in, rootSub.Key, nil, []ir.SharedArtifact{
		{RelPath: "plan/spec.md", Name: "spec.md", Content: []byte("OC-SHARED-NOTE-7788\n")},
	}); err != nil {
		t.Fatalf("FinalizeGraph: %v", err)
	}

	// Re-discover and read back graph with new child + shared note (fork remains separate unless tree-manifested).
	gAfter, err := m.ReadGraph(ctx, h, in, rootSub, nil, agent.DefaultGraphOptions())
	if err != nil {
		t.Fatalf("ReadGraph after WriteChild: %v", err)
	}
	if len(gAfter.Nodes) != 3 || len(gAfter.Notes) != 1 || string(gAfter.Notes[0].Content) != "OC-SHARED-NOTE-7788\n" {
		t.Fatalf("unexpected ReadGraph after WriteChild: nodes=%d notes=%+v", len(gAfter.Nodes), gAfter.Notes)
	}
	var foundWrittenChild bool
	for _, n := range gAfter.Nodes {
		if n.ID == string(childNewID) {
			foundWrittenChild = true
		}
	}
	if !foundWrittenChild {
		t.Fatalf("child %s with parentID was not rediscovered via SQL", childNewID)
	}

	// 5. Bundle + PlanMove + Verify handle shared notes alongside child sessions.
	bundle, err := m.Bundle(ctx, h, in, rootSub)
	if err != nil {
		t.Fatalf("Bundle: %v", err)
	}
	var hasNoteInBundle bool
	for _, f := range bundle.Files {
		if f.Rel == "hopsesh/opencode/trees/"+sesSubagent+"/notes/plan/spec.md" && !f.Virtual && f.Role == agent.RoleSide {
			hasNoteInBundle = true
		}
	}
	if !hasNoteInBundle {
		t.Fatalf("Bundle missing shared note file: %+v", bundle.Files)
	}

	newID := m.NewSessionID(in, ts.Add(2*time.Millisecond))
	mp, err := m.PlanMove(in, in, rootSub, bundle, agent.Placement{Key: agent.SessionKey{Agent: id, Session: newID}, SourceID: sesSubagent, CWD: home + "/git/demo"})
	if err != nil {
		t.Fatalf("PlanMove: %v", err)
	}
	staged := map[string]string{}
	for _, pf := range mp.Files {
		var data []byte
		if pf.From.Virtual {
			data, err = m.Materialize(ctx, h, in, rootSub, pf.From)
			if err != nil {
				t.Fatal(err)
			}
			data = []byte(strings.ReplaceAll(string(data), sesSubagent, string(newID)))
		} else {
			data = []byte("OC-SHARED-NOTE-7788\n")
		}
		p := "/tmp/staged/" + pf.ToRel
		fh.Put(p, data, timeZero)
		staged[agent.StagedKey(pf)] = p
	}
	if err := m.Verify(ctx, h, mp, staged, agent.Placement{Key: agent.SessionKey{Agent: id, Session: newID}, SourceID: sesSubagent, CWD: home + "/git/demo"}); err != nil {
		t.Fatalf("Verify with shared note: %v", err)
	}
}

func TestOpenCodePlacedSnapshotGraphDiscoveryAndRead(t *testing.T) {
	fh, _ := newMachine(t, setup{})
	m, h, in := open(t, fh)
	l := listing(t, m, h, in)

	place := func(s agent.Summary) {
		b, err := m.Bundle(ctx, h, in, s)
		if err != nil {
			t.Fatalf("Bundle %s: %v", s.Key.Session, err)
		}
		for _, f := range b.Files {
			data, err := m.Materialize(ctx, h, in, s, f)
			if err != nil {
				t.Fatalf("Materialize %s: %v", f.Rel, err)
			}
			fh.Put(dataDir+"/"+f.Rel, data, time.Now())
		}
	}

	rootSub := l[sesSubagent]
	rootFiles := l[sesFiles]
	place(rootSub)
	place(rootFiles)

	ph := agent.Confine(placed{fh}, m.Spec(), in)

	gsSingle, err := m.DiscoverGraph(ctx, ph, in, rootFiles, agent.DefaultGraphOptions())
	if err != nil {
		t.Fatalf("DiscoverGraph placed single session: %v", err)
	}
	if len(gsSingle.Nodes) != 1 || gsSingle.Nodes[0].Key.Session != sesFiles {
		t.Fatalf("unexpected single placed graph: %+v", gsSingle.Nodes)
	}
	gSingle, err := m.ReadGraph(ctx, ph, in, rootFiles, nil, agent.DefaultGraphOptions())
	if err != nil || len(gSingle.Nodes) != 1 || len(gSingle.Nodes[0].Segment.Nodes) == 0 {
		t.Fatalf("ReadGraph placed single session: err=%v graph=%+v", err, gSingle)
	}

	gsTree, err := m.DiscoverGraph(ctx, ph, in, rootSub, agent.DefaultGraphOptions())
	if err != nil {
		t.Fatalf("DiscoverGraph placed tree: %v", err)
	}
	if len(gsTree.Nodes) != 2 || gsTree.Nodes[1].Key.Session != sesChild || gsTree.Nodes[1].Edge != ir.EdgeSubagent {
		t.Fatalf("unexpected placed tree nodes: %+v", gsTree.Nodes)
	}
	gTree, err := m.ReadGraph(ctx, ph, in, rootSub, nil, agent.DefaultGraphOptions())
	if err != nil || len(gTree.Nodes) != 2 || len(gTree.Nodes[1].Segment.Nodes) == 0 {
		t.Fatalf("ReadGraph placed tree: err=%v graph=%+v", err, gTree)
	}
}

var _ context.Context = ctx
