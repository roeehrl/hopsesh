package agenttest

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// RunGraph checks a module's CapGraph implementation (GraphDiscoverer, GraphReader, and
// GraphWriter). newHost must return a FakeHost seeded with rootID having at least one
// discovered child under DefaultGraphOptions.
func RunGraph(t *testing.T, m agent.Module, newHost func(t *testing.T) *FakeHost, rootID agent.SessionID) {
	t.Helper()
	ctx := context.Background()
	spec := m.Spec()

	if !agent.Has(m, agent.CapGraph) {
		t.Fatalf("module %s does not expose CapGraph", spec.ID)
	}
	gd, ok := m.(agent.GraphDiscoverer)
	if !ok {
		t.Fatalf("module %s does not implement GraphDiscoverer", spec.ID)
	}
	gr, ok := m.(agent.GraphReader)
	if !ok {
		t.Fatalf("module %s does not implement GraphReader", spec.ID)
	}
	gw, ok := m.(agent.GraphWriter)
	if !ok {
		t.Fatalf("module %s does not implement GraphWriter", spec.ID)
	}

	setup := func(t *testing.T) (*FakeHost, agent.Host, agent.Install, agent.Summary) {
		t.Helper()
		fh := newHost(t)
		in, err := m.Detect(ctx, fh)
		if err != nil {
			t.Fatalf("Detect: %v", err)
		}
		if !in.Present {
			t.Fatalf("Detect found no %s install: %+v", spec.ID, in)
		}
		h := agent.Confine(fh, spec, in)
		l, err := m.List(ctx, h, in)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		for _, s := range l.Sessions {
			if s.Key.Session == rootID {
				return fh, h, in, s
			}
		}
		t.Fatalf("root session %s not found in List (%d sessions)", rootID, len(l.Sessions))
		return nil, nil, agent.Install{}, agent.Summary{}
	}

	t.Run("discover-default-and-filters", func(t *testing.T) {
		_, h, in, root := setup(t)
		gs, err := gd.DiscoverGraph(ctx, h, in, root, agent.DefaultGraphOptions())
		if err != nil {
			t.Fatalf("DiscoverGraph default: %v", err)
		}
		if len(gs.Nodes) < 2 {
			t.Fatalf("DiscoverGraph expected root + >=1 child, got %d nodes", len(gs.Nodes))
		}
		if gs.Nodes[0].Key.Session != rootID || gs.Nodes[0].Depth != 0 {
			t.Fatalf("first discovered node must be root %s at depth 0, got %+v", rootID, gs.Nodes[0])
		}
		seen := map[agent.SessionID]bool{rootID: true}
		for _, n := range gs.Nodes[1:] {
			if n.Depth < 1 || !seen[n.ParentID] {
				t.Fatalf("invalid child ordering/depth on %s (parent=%s depth=%d)", n.Key.Session, n.ParentID, n.Depth)
			}
			seen[n.Key.Session] = true
		}

		// Root-only filter must return only the root.
		gsRoot, err := gd.DiscoverGraph(ctx, h, in, root, agent.GraphOptions{IncludeChildren: false, IncludeForks: false})
		if err != nil {
			t.Fatalf("DiscoverGraph root-only: %v", err)
		}
		if len(gsRoot.Nodes) != 1 || gsRoot.Nodes[0].Key.Session != rootID {
			t.Fatalf("expected only root with IncludeChildren=false, got %d nodes", len(gsRoot.Nodes))
		}

		// OnlyChildren filter retains root + selected child and its ancestors.
		firstChild := gs.Nodes[1].Key.Session
		gsSel, err := gd.DiscoverGraph(ctx, h, in, root, agent.GraphOptions{
			IncludeChildren: true,
			OnlyChildren:    []string{string(firstChild)},
		})
		if err != nil {
			t.Fatalf("DiscoverGraph OnlyChildren: %v", err)
		}
		var hasRoot, hasSel bool
		for _, n := range gsSel.Nodes {
			if n.Key.Session == rootID {
				hasRoot = true
			}
			if n.Key.Session == firstChild {
				hasSel = true
			}
		}
		if !hasRoot || !hasSel {
			t.Fatalf("OnlyChildren=%q did not retain root & child: %+v", firstChild, gsSel.Nodes)
		}
	})

	t.Run("read-and-cursors", func(t *testing.T) {
		_, h, in, root := setup(t)
		g, err := gr.ReadGraph(ctx, h, in, root, nil, agent.DefaultGraphOptions())
		if err != nil {
			t.Fatalf("ReadGraph: %v", err)
		}
		if err := g.Validate(); err != nil {
			t.Fatalf("ReadGraph produced invalid SessionGraph: %v", err)
		}
		if len(g.Nodes) < 2 {
			t.Fatalf("ReadGraph expected >=2 nodes, got %d", len(g.Nodes))
		}
		cursors := make(map[agent.SessionID]ir.Cursor, len(g.Nodes))
		for _, n := range g.Nodes {
			if len(n.Segment.Nodes) == 0 {
				t.Fatalf("node %s returned 0 IR nodes", n.ID)
			}
			cursors[agent.SessionID(n.ID)] = n.Segment.Cursor
		}
		inc, err := gr.ReadGraph(ctx, h, in, root, cursors, agent.DefaultGraphOptions())
		if err != nil {
			t.Fatalf("incremental ReadGraph: %v", err)
		}
		for _, n := range inc.Nodes {
			if len(n.Segment.Nodes) != 0 {
				t.Fatalf("expected 0 new nodes after exact cursor on %s, got %d", n.ID, len(n.Segment.Nodes))
			}
		}
	})

	t.Run("write-child-and-finalize", func(t *testing.T) {
		_, h, in, root := setup(t)
		ts := time.Now().UTC()
		cid := agent.NewSessionID(m, in, ts.Add(time.Second), fallbackGraphUUID)
		if spec.ID == "claude" && !strings.HasPrefix(string(cid), "agent-") {
			cid = agent.SessionID("agent-" + string(cid))
		}
		w, err := gw.WriteChild(ctx, h, in, ir.WriteRequest{
			OperationID: "conformance-child-1",
			Mode:        ir.WriteNew,
			SessionID:   string(cid),
			ParentID:    string(rootID),
			RootID:      string(rootID),
			RootCWD:     root.CWD,
			Depth:       1,
			Edge:        ir.EdgeSubagent,
			Name:        "conformance-worker",
			Role:        "worker",
			TypeName:    "general",
			Header: ir.Header{
				CWD:     root.CWD,
				Title:   "Conformance Child",
				Created: ts,
			},
			Items: []ir.Item{
				{Node: "c1", Role: ir.RoleUser, Text: "Run conformance check", Time: ts},
				{Node: "c2", Role: ir.RoleAgent, Text: "CONFORMANCE-CHILD-9911", Time: ts.Add(time.Second)},
			},
		})
		if err != nil {
			t.Fatalf("WriteChild WriteNew: %v", err)
		}
		writtenID := agent.SessionID(w.SessionID)
		if writtenID == "" {
			writtenID = cid
		}

		wc := agent.WrittenChild{
			SourceID: writtenID,
			TargetID: writtenID,
			ParentID: rootID,
			Edge:     ir.EdgeSubagent,
			Name:     "conformance-worker",
			Title:    "Conformance Child",
			Role:     "worker",
			TypeName: "general",
			CWD:      root.CWD,
			Path:     w.Path,
			Result:   w,
		}
		notes := []ir.SharedArtifact{{
			RelPath: "conformance/note.md",
			Name:    "note.md",
			Content: []byte("CONFORMANCE-NOTE-8822\n"),
		}}
		if err := gw.FinalizeGraph(ctx, h, in, root.Key, []agent.WrittenChild{wc}, notes); err != nil {
			t.Fatalf("FinalizeGraph: %v", err)
		}

		gs, err := gd.DiscoverGraph(ctx, h, in, root, agent.DefaultGraphOptions())
		if err != nil {
			t.Fatalf("DiscoverGraph after WriteChild: %v", err)
		}
		var foundChild bool
		for _, n := range gs.Nodes {
			if n.Key.Session == writtenID {
				foundChild = true
			}
		}
		if !foundChild {
			t.Fatalf("newly written child %s not discovered in %+v", writtenID, gs.Nodes)
		}
		var foundNotePath bool
		for _, np := range gs.NotePaths {
			if strings.HasSuffix(np, "/conformance/note.md") {
				foundNotePath = true
			}
		}
		if !foundNotePath {
			t.Fatalf("shared note path not discovered: %v", gs.NotePaths)
		}

		g, err := gr.ReadGraph(ctx, h, in, root, nil, agent.DefaultGraphOptions())
		if err != nil {
			t.Fatalf("ReadGraph after WriteChild: %v", err)
		}
		var foundChildTok, foundNoteTok bool
		for _, n := range g.Nodes {
			if n.ID == string(writtenID) {
				for _, item := range n.Segment.Nodes {
					if strings.Contains(item.Text, "CONFORMANCE-CHILD-9911") {
						foundChildTok = true
					}
				}
			}
		}
		for _, note := range g.Notes {
			if strings.Contains(string(note.Content), "CONFORMANCE-NOTE-8822") {
				foundNoteTok = true
			}
		}
		if !foundChildTok || !foundNoteTok {
			t.Fatalf("missing readback token (child=%v note=%v)", foundChildTok, foundNoteTok)
		}

		if gw.GraphProfile(in).PerChildAppend {
			// Stale cursor must fail with ErrDiverged.
			_, staleErr := gw.WriteChild(ctx, h, in, ir.WriteRequest{
				OperationID: "conformance-child-stale",
				Mode:        ir.WriteAppend,
				SessionID:   string(writtenID),
				RootID:      string(rootID),
				RootCWD:     root.CWD,
				TargetPath:  w.Path,
				Expect:      ir.Cursor{Offset: max(w.Cursor.Offset-1, 0), Head: "wrong-head"},
				Header:      ir.Header{CWD: root.CWD},
				Items:       []ir.Item{{Node: "c3", Role: ir.RoleUser, Text: "stale"}},
			})
			if !errors.Is(staleErr, agent.ErrDiverged) {
				t.Fatalf("expected ErrDiverged on stale child append, got %v", staleErr)
			}

			if _, err := gw.WriteChild(ctx, h, in, ir.WriteRequest{
				OperationID: "conformance-child-append",
				Mode:        ir.WriteAppend,
				SessionID:   string(writtenID),
				RootID:      string(rootID),
				RootCWD:     root.CWD,
				TargetPath:  w.Path,
				Expect:      w.Cursor,
				Header:      ir.Header{CWD: root.CWD},
				Items: []ir.Item{
					{Node: "c4", Role: ir.RoleUser, Text: "Follow up", Time: ts.Add(2 * time.Second)},
					{Node: "c5", Role: ir.RoleAgent, Text: "CONFORMANCE-APPEND-7733", Time: ts.Add(3 * time.Second)},
				},
			}); err != nil {
				t.Fatalf("WriteChild WriteAppend: %v", err)
			}

			gApp, err := gr.ReadGraph(ctx, h, in, root, nil, agent.DefaultGraphOptions())
			if err != nil {
				t.Fatalf("ReadGraph after append: %v", err)
			}
			var foundApp bool
			for _, n := range gApp.Nodes {
				if n.ID == string(writtenID) {
					for _, item := range n.Segment.Nodes {
						if strings.Contains(item.Text, "CONFORMANCE-APPEND-7733") {
							foundApp = true
						}
					}
				}
			}
			if !foundApp {
				t.Fatal("appended child text not found in ReadGraph")
			}
		}
	})
}

func fallbackGraphUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
