package grok

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/testkit/fakegrok"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestGraphWriteDiscoverReadRoundTrip(t *testing.T) {
	home := t.TempDir()
	grokDir := filepath.Join(home, ".grok")
	repo := filepath.Join(home, "git", "demo")
	ctx := context.Background()
	h := testHost(t, home)
	mod := New()
	in := agent.Install{
		Agent: id, Version: fakegrok.Version, Present: true, MainRoot: rootGrok,
		Roots: map[string]string{rootGrok: grokDir, rootCursor: filepath.Join(home, ".cursor")},
	}
	now := time.Date(2026, 12, 19, 11, 0, 0, 0, time.UTC)

	rootRes, err := mod.Write(ctx, h, in, ir.WriteRequest{
		Mode:   ir.WriteNew,
		Header: ir.Header{CWD: repo, Title: "Main tree", Created: now},
		Items:  []ir.Item{{Role: ir.RoleUser, Text: "Start main"}, {Role: ir.RoleAgent, Text: "Running subagent"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	childRes, err := mod.WriteChild(ctx, h, in, ir.WriteRequest{
		Mode:     ir.WriteNew,
		ParentID: rootRes.SessionID,
		RootID:   rootRes.SessionID,
		Edge:     ir.EdgeSubagent,
		Header:   ir.Header{CWD: repo, Title: "Child task", Created: now.Add(time.Second)},
		Items:    []ir.Item{{Role: ir.RoleUser, Text: "Run checks"}, {Role: ir.RoleAgent, Text: "Checks passed"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	forkRes, err := mod.WriteChild(ctx, h, in, ir.WriteRequest{
		Mode:       ir.WriteNew,
		ParentID:   rootRes.SessionID,
		ForkFromID: rootRes.SessionID,
		Edge:       ir.EdgeFork,
		Header:     ir.Header{CWD: repo, Title: "Fork branch", Created: now.Add(2 * time.Second)},
		Items:      []ir.Item{{Role: ir.RoleUser, Text: "Start main"}, {Role: ir.RoleAgent, Text: "Running subagent"}, {Role: ir.RoleUser, Text: "Explore fork"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mod.FinalizeGraph(ctx, h, in, agent.SessionKey{Agent: id, Session: agent.SessionID(rootRes.SessionID)}, nil, []ir.SharedArtifact{
		{Name: "notes.md", RelPath: "notes.md", Content: []byte("shared finding")},
	}); err != nil {
		t.Fatal(err)
	}

	rootSum := agent.Summary{Key: agent.SessionKey{Agent: id, Session: agent.SessionID(rootRes.SessionID)}, Title: "Main tree", CWD: repo}
	gs, err := mod.DiscoverGraph(ctx, h, in, rootSum, agent.GraphOptions{IncludeChildren: true, IncludeForks: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(gs.Nodes) != 2 || len(gs.NotePaths) != 1 {
		t.Fatalf("expected 1 child + 1 fork + 1 note, got nodes=%d notes=%d", len(gs.Nodes), len(gs.NotePaths))
	}

	// Ensure List hides child subagent and exposes fork NativeParent.
	listing, err := mod.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	foundChild, foundFork := false, false
	for _, s := range listing.Sessions {
		if string(s.Key.Session) == childRes.SessionID {
			foundChild = true
		}
		if string(s.Key.Session) == forkRes.SessionID {
			foundFork = true
			if s.NativeParent != agent.SessionID(rootRes.SessionID) {
				t.Fatalf("fork NativeParent = %q, want %q", s.NativeParent, rootRes.SessionID)
			}
		}
	}
	if foundChild {
		t.Fatalf("child subagent written by WriteChild leaked into top-level List")
	}
	if !foundFork {
		t.Fatalf("fork written by WriteChild missing from List")
	}

	// ReadGraph preserves shared notes!
	g, err := mod.ReadGraph(ctx, h, in, rootSum, nil, agent.GraphOptions{IncludeChildren: true, IncludeForks: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Nodes) != 3 || len(g.Notes) != 1 || string(g.Notes[0].Content) != "shared finding" {
		t.Fatalf("unexpected ReadGraph result: nodes=%d notes=%+v", len(g.Nodes), g.Notes)
	}

	// VerifyNativeFork checks matching prefix.
	forkSum := agent.Summary{Key: agent.SessionKey{Agent: id, Session: agent.SessionID(forkRes.SessionID)}, NativeParent: agent.SessionID(rootRes.SessionID), CWD: repo}
	inh, err := mod.VerifyNativeFork(ctx, h, in, rootSum, forkSum)
	if err != nil || len(inh) != 2 {
		t.Fatalf("VerifyNativeFork = %d items, err=%v", len(inh), err)
	}
}
