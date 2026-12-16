package claude

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestClaudeGraphWriterSubagentWorktreeForkAppendAndNotes(t *testing.T) {
	ctx := context.Background()
	fh := agenttest.NewFakeHost(home)
	m := New()
	if !agent.Has(m, agent.CapGraph) {
		t.Fatal("expected CapGraph on Claude module")
	}

	in := agent.DefaultInstall(m.Spec(), fh)
	in.Version = "2.1.345"
	in.Present = true

	rootRepo := "/work/app"
	worktreeRepo := "/work/app/.claude/worktrees/wt-1"
	fh.Put(rootRepo+"/.keep", []byte(""), time.Now())
	fh.Put(worktreeRepo+"/.keep", []byte(""), time.Now())
	h := agent.Confine(fh, m.Spec(), in)

	rootID := "10000000-0000-4000-8000-000000000001"
	subID := "sub-worker-1"
	wtID := "20000000-0000-4000-8000-000000000002"
	forkID := "30000000-0000-4000-8000-000000000003"
	ts := time.Date(2026, 10, 1, 10, 0, 0, 0, time.UTC)

	if _, err := m.Write(ctx, h, in, ir.WriteRequest{
		OperationID: "op-w-1",
		Mode:        ir.WriteNew,
		SessionID:   rootID,
		Header:      ir.Header{CWD: rootRepo, Title: "Main Root", GitBranch: "main", Created: ts},
		Items: []ir.Item{
			{Node: "r1", Role: ir.RoleUser, Text: "Build graph writer", Time: ts},
			{Node: "r2", Role: ir.RoleAgent, Text: "Working on it", Time: ts.Add(time.Second)},
		},
	}); err != nil {
		t.Fatalf("Write root: %v", err)
	}

	// 1. Same-CWD subagent lands under <proj>/<rootID>/subagents/agent-*.jsonl + .meta.json.
	wSub, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "op-w-1:sub",
		Mode:        ir.WriteNew,
		SessionID:   subID,
		ParentID:    rootID,
		RootID:      rootID,
		RootCWD:     rootRepo,
		Depth:       1,
		Edge:        ir.EdgeSubagent,
		Role:        "Schema Verifier",
		TypeName:    "research",
		Header:      ir.Header{CWD: rootRepo, Title: "Verify schema", Created: ts},
		Items: []ir.Item{
			{Node: "s1", Role: ir.RoleUser, Text: "Check proto", Time: ts},
			{Node: "s2", Role: ir.RoleAgent, Text: "Proto OK", Time: ts.Add(time.Second)},
		},
	})
	if err != nil {
		t.Fatalf("WriteChild subagent: %v", err)
	}
	if !strings.Contains(wSub.Path, "/subagents/agent-"+subID+".jsonl") || wSub.SessionID != "agent-"+subID {
		t.Fatalf("unexpected subagent path/id: %+v", wSub)
	}
	metaBytes, ok := fh.Get(strings.TrimSuffix(wSub.Path, ".jsonl") + ".meta.json")
	if !ok {
		t.Fatal("missing subagent .meta.json")
	}
	var meta subagentMetaJSON
	if err := json.Unmarshal(metaBytes, &meta); err != nil || meta.AgentType != "research" || meta.Description != "Schema Verifier" || meta.SpawnDepth != 1 {
		t.Fatalf("unexpected subagent meta: %+v (%v)", meta, err)
	}

	// 2. Worktree child with distinct CWD lands as a standalone session in its own project slug.
	wWT, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "op-w-1:wt",
		Mode:        ir.WriteNew,
		SessionID:   wtID,
		ParentID:    rootID,
		RootID:      rootID,
		RootCWD:     rootRepo,
		Depth:       1,
		Edge:        ir.EdgeSpawned,
		Header:      ir.Header{CWD: worktreeRepo, Title: "Worktree Child", GitBranch: "wt-1", Created: ts},
		Items: []ir.Item{
			{Node: "w1", Role: ir.RoleUser, Text: "Edit in wt", Time: ts},
			{Node: "w2", Role: ir.RoleAgent, Text: "Edited wt", Time: ts.Add(time.Second)},
		},
	})
	if err != nil {
		t.Fatalf("WriteChild worktree: %v", err)
	}
	if strings.Contains(wWT.Path, "/subagents/") || !strings.Contains(wWT.Path, "/"+wtID+".jsonl") {
		t.Fatalf("expected standalone worktree JSONL, got %s", wWT.Path)
	}

	// 3. Native fork lands with derived-from record pointing to ForkFromID.
	wFork, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "op-w-1:fork",
		Mode:        ir.WriteNew,
		SessionID:   forkID,
		ParentID:    rootID,
		RootID:      rootID,
		RootCWD:     rootRepo,
		Depth:       1,
		Edge:        ir.EdgeFork,
		ForkFromID:  rootID,
		Header:      ir.Header{CWD: rootRepo, Title: "Alt Fork", Created: ts},
		Items: []ir.Item{
			{Node: "f1", Role: ir.RoleUser, Text: "Alternate", Time: ts},
		},
	})
	if err != nil {
		t.Fatalf("WriteChild fork: %v", err)
	}
	forkRaw, _ := fh.Get(wFork.Path)
	if !strings.Contains(string(forkRaw), `"derived-from"`) || !strings.Contains(string(forkRaw), rootID) {
		t.Fatalf("fork JSONL missing derived-from record: %s", forkRaw)
	}

	// 4. WriteAppend to subagent preserves isSidechain & agentId and updates cursor.
	wSubApp, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "op-w-2:sub",
		Mode:        ir.WriteAppend,
		SessionID:   wSub.SessionID,
		RootID:      rootID,
		TargetPath:  wSub.Path,
		Expect:      wSub.Cursor,
		Header:      ir.Header{CWD: rootRepo},
		Items: []ir.Item{
			{Node: "s3", Role: ir.RoleUser, Text: "Follow up check", Time: ts.Add(2 * time.Second)},
		},
	})
	if err != nil {
		t.Fatalf("WriteChild append subagent: %v", err)
	}
	if wSubApp.From != wSub.To || wSubApp.To <= wSub.To {
		t.Fatalf("unexpected append byte range: prevTo=%d new=%+v", wSub.To, wSubApp)
	}
	subRaw, _ := fh.Get(wSub.Path)
	if !strings.Contains(string(subRaw), `"isSidechain":true`) || !strings.Contains(string(subRaw), `"agentId":"`+subID+`"`) {
		t.Fatalf("appended subagent missing isSidechain/agentId: %s", subRaw)
	}

	// Stale Expect cursor must be rejected as ErrDiverged.
	if _, err := m.WriteChild(ctx, h, in, ir.WriteRequest{
		OperationID: "op-w-3:sub",
		Mode:        ir.WriteAppend,
		SessionID:   wSub.SessionID,
		TargetPath:  wSub.Path,
		Expect:      wSub.Cursor,
		Header:      ir.Header{CWD: rootRepo},
		Items:       []ir.Item{{Node: "s4", Role: ir.RoleUser, Text: "stale"}},
	}); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("expected ErrDiverged on stale append, got %v", err)
	}

	// 5. FinalizeGraph writes shared notes cleanly under hopsesh/trees/<rootID>/notes/ without
	// touching Claude Desktop metadata folders.
	if err := m.FinalizeGraph(ctx, h, in, agent.SessionKey{Agent: id, Session: agent.SessionID(rootID)}, nil, []ir.SharedArtifact{
		{Name: "notes.md", RelPath: "sub/notes.md", Content: []byte("CLAUDE-NOTE\n")},
	}); err != nil {
		t.Fatalf("FinalizeGraph: %v", err)
	}

	// 6. DiscoverGraph & ReadGraph pick up subagent, fork (with IncludeForks), and nested note.
	listing, err := m.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	var rootSum agent.Summary
	for _, s := range listing.Sessions {
		if string(s.Key.Session) == rootID {
			rootSum = s
		}
	}
	gs, err := m.DiscoverGraph(ctx, h, in, rootSum, agent.GraphOptions{IncludeChildren: true, IncludeForks: true})
	if err != nil {
		t.Fatalf("DiscoverGraph: %v", err)
	}
	if len(gs.Nodes) != 3 || len(gs.NotePaths) != 1 {
		t.Fatalf("expected root + subagent + fork + 1 note, got %d nodes, %d notes: %+v", len(gs.Nodes), len(gs.NotePaths), gs)
	}
	graph, err := m.ReadGraph(ctx, h, in, rootSum, nil, agent.GraphOptions{IncludeChildren: true})
	if err != nil {
		t.Fatalf("ReadGraph: %v", err)
	}
	if len(graph.Nodes) != 2 || len(graph.Nodes[1].Segment.Nodes) != 3 {
		t.Fatalf("expected 3 nodes inside appended subagent segment, got %+v", graph.Nodes)
	}
}
