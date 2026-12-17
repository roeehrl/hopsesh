package claude

import (
	"context"
	"encoding/json"
	"path"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestClaudeDiscoverAndReadFullGraph(t *testing.T) {
	homeDir := "/t/" + t.Name()
	cfg := path.Join(homeDir, ".claude")
	desk := path.Join(homeDir, "Library", "Application Support", "Claude")
	acctDir := path.Join(desk, "claude-code-sessions", "acct-1", "org-1")

	h := agenttest.NewFakeHost(homeDir)
	in := agent.Install{Agent: id, Roots: map[string]string{home: cfg}}

	rootCLI := "4a6e8af1-0000-4000-8000-000000000001"
	side1CLI := "side1cli-0000-4000-8000-000000000002"
	fork1CLI := "fork1cli-0000-4000-8000-000000000003"
	rootDesk := "local_root_001"
	side1Desk := "local_side_002"
	fork1Desk := "local_fork_003"

	rootRepo := path.Join(homeDir, "git", "course-dash")
	addedRepo := path.Join(homeDir, "git", "InAction")
	sideWT := path.Join(addedRepo, ".claude", "worktrees", "challenges-sdk")

	putJSON := func(p string, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		h.Put(p, b, time.Now())
	}

	// Desktop JSON files (read-only index).
	putJSON(path.Join(acctDir, rootDesk+".json"), map[string]any{
		"sessionId":      rootDesk,
		"cliSessionId":   rootCLI,
		"title":          "InAction Coordinator",
		"cwd":            rootRepo,
		"workedBranches": []string{"main"},
		"sessionPermissionUpdates": []map[string]any{{
			"type":        "addDirectories",
			"directories": []string{addedRepo},
		}},
	})
	putJSON(path.Join(acctDir, side1Desk+".json"), map[string]any{
		"sessionId":      side1Desk,
		"cliSessionId":   side1CLI,
		"title":          "SDK Worktree Side Session",
		"cwd":            sideWT,
		"originCwd":      addedRepo,
		"workedBranches": []string{"feat/sdk"},
		"spawnedFrom": map[string]any{
			"sessionId":   rootDesk,
			"sideSession": true,
			"name":        "sdk-worker",
		},
		"postTurnSummary": map[string]any{
			"status_category": "completed",
			"status_detail":   "Designed v2 contract",
		},
	})
	putJSON(path.Join(acctDir, fork1Desk+".json"), map[string]any{
		"sessionId":    fork1Desk,
		"cliSessionId": fork1CLI,
		"title":        "Alternative Fork",
		"cwd":          rootRepo,
		"spawnedFrom": map[string]any{
			"sessionId": rootDesk,
			"userFork":  true,
		},
	})

	// Shared desktop side-session-notes.
	h.Put(path.Join(desk, "side-session-notes", rootDesk, "01-handover.md"), []byte("# Shared notes\nTOKEN-991\n"), time.Now())

	writeLines := func(dir, name string, lines []line) string {
		var out []byte
		for _, l := range lines {
			b, _ := json.Marshal(l)
			out = append(out, b...)
			out = append(out, '\n')
		}
		p := path.Join(dir, name)
		h.Put(p, out, time.Now())
		return p
	}

	rootProj := path.Join(cfg, "projects", Slug(rootRepo))
	rootPath := writeLines(rootProj, rootCLI+".jsonl", []line{
		msg("user", "u1", "", "2026-10-01T10:00:00Z", "Coordinate InAction release", line{"cwd": rootRepo, "sessionId": rootCLI}),
		msg("assistant", "a1", "u1", "2026-10-01T10:00:01Z", text("Spawned sdk-worker."), line{"cwd": rootRepo, "sessionId": rootCLI}),
		msg("user", "n1", "a1", "2026-10-01T10:00:02Z", "SDK done", line{
			"cwd":       rootRepo,
			"sessionId": rootCLI,
			"origin":    line{"kind": "peer", "from": side1Desk, "name": "sdk-worker"},
		}),
	})

	// Side-session stored in addedRepoSlug or sideWT slug.
	writeLines(path.Join(cfg, "projects", Slug(sideWT)), side1CLI+".jsonl", []line{
		msg("user", "su1", "", "2026-10-01T10:00:05Z", "Design challenges SDK", line{"cwd": sideWT, "gitBranch": "feat/sdk", "sessionId": side1CLI}),
		msg("assistant", "sa1", "su1", "2026-10-01T10:00:06Z", text("Drafted SDK interfaces."), line{"cwd": sideWT, "gitBranch": "feat/sdk", "sessionId": side1CLI}),
	})

	// Fork JSONL.
	writeLines(rootProj, fork1CLI+".jsonl", []line{
		msg("user", "fu1", "", "2026-10-01T10:01:00Z", "Explore alt design", line{"cwd": rootRepo, "sessionId": fork1CLI}),
		msg("assistant", "fa1", "fu1", "2026-10-01T10:01:01Z", text("Alt draft ready."), line{"cwd": rootRepo, "sessionId": fork1CLI}),
	})

	// In-session subagent JSONL with isSidechain: true + meta.json!
	subDir := path.Join(rootProj, rootCLI, "subagents")
	putJSON(path.Join(subDir, "agent-sub1.meta.json"), map[string]any{
		"agentType":   "Explore",
		"description": "Audit repo status",
		"toolUseId":   "toolu_01",
		"spawnDepth":  1,
	})
	writeLines(subDir, "agent-sub1.jsonl", []line{
		msg("user", "gu1", "", "2026-10-01T10:00:10Z", "Inspect git status", line{"cwd": rootRepo, "isSidechain": true, "sessionId": rootCLI}),
		msg("assistant", "ga1", "gu1", "2026-10-01T10:00:11Z", text("Clean working tree."), line{"cwd": rootRepo, "isSidechain": true, "sessionId": rootCLI}),
	})

	// Live registry marks root and side1 active, or test discovery + ReadGraph.
	rootInfo, err := summarize(h.FS(), agent.PosixPath{}, rootPath, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	rootSum := rootInfo.summary()

	m := New()
	ctx := context.Background()

	// Default GraphOptions excludes user forks.
	gsDefault, err := m.DiscoverGraph(ctx, h, in, rootSum, agent.DefaultGraphOptions())
	if err != nil {
		t.Fatalf("DiscoverGraph default: %v", err)
	}
	if len(gsDefault.Nodes) != 3 { // root + side1 + agent-sub1
		t.Fatalf("expected 3 nodes with default options (root+side+subagent), got %d: %+v", len(gsDefault.Nodes), gsDefault.Nodes)
	}
	if len(gsDefault.NotePaths) != 1 {
		t.Fatalf("expected 1 shared note path, got %v", gsDefault.NotePaths)
	}
	if len(gsDefault.Nodes[0].Workspace.AddedDirs) != 1 || gsDefault.Nodes[0].Workspace.AddedDirs[0] != addedRepo {
		t.Fatalf("expected addedDirs %q on root, got %+v", addedRepo, gsDefault.Nodes[0].Workspace.AddedDirs)
	}

	// IncludeForks brings in userFork too.
	gFull, err := m.ReadGraph(ctx, h, in, rootSum, nil, agent.GraphOptions{IncludeChildren: true, IncludeForks: true})
	if err != nil {
		t.Fatalf("ReadGraph full: %v", err)
	}
	if len(gFull.Nodes) != 4 {
		t.Fatalf("expected 4 nodes with forks, got %d", len(gFull.Nodes))
	}
	if len(gFull.Notes) != 1 || gFull.Notes[0].Name != "01-handover.md" {
		t.Fatalf("expected shared note loaded, got %+v", gFull.Notes)
	}
	var subFound, sideFound, forkFound bool
	for _, n := range gFull.Nodes {
		switch n.Edge {
		case ir.EdgeSubagent:
			subFound = true
			if len(n.Segment.Nodes) != 2 {
				t.Fatalf("subagent isSidechain records must be read! got %d nodes: %+v", len(n.Segment.Nodes), n.Segment.Nodes)
			}
		case ir.EdgeSpawned:
			sideFound = true
			if n.Workspace.WorktreeRoot != addedRepo || n.Workspace.CWD != sideWT {
				t.Fatalf("unexpected side-session workspace: %+v", n.Workspace)
			}
			if n.Status != "completed" {
				t.Fatalf("unexpected status: %q", n.Status)
			}
		case ir.EdgeFork:
			forkFound = true
		}
	}
	if !subFound || !sideFound || !forkFound {
		t.Fatalf("missing edge types: sub=%v side=%v fork=%v", subFound, sideFound, forkFound)
	}
}

func TestClaudeGraphConformance(t *testing.T) {
	const (
		homeDir  = "/home/u"
		rootRepo = "/home/u/git/demo"
		rootCLI  = "4a6e8af1-0000-4000-8000-000000000001"
	)
	agenttest.RunGraph(t, New(), func(t *testing.T) *agenttest.FakeHost {
		fh := agenttest.NewFakeHost(homeDir)
		fh.AddBinary("claude", "2.1.284 (Claude Code)")
		fh.Put(rootRepo+"/.keep", []byte(""), time.Now())
		cfg := path.Join(homeDir, ".claude")
		proj := path.Join(cfg, "projects", Slug(rootRepo))
		encode := func(lines []line) []byte {
			var out []byte
			for _, l := range lines {
				b, _ := json.Marshal(l)
				out = append(out, b...)
				out = append(out, '\n')
			}
			return out
		}
		fh.Put(path.Join(proj, rootCLI+".jsonl"), encode([]line{
			msg("user", "u1", "", "2026-10-01T10:00:00Z", "Coordinate task", line{"cwd": rootRepo, "sessionId": rootCLI}),
			msg("assistant", "a1", "u1", "2026-10-01T10:00:01Z", text("Started subagent."), line{"cwd": rootRepo, "sessionId": rootCLI}),
		}), time.Now())
		subMeta, _ := json.Marshal(map[string]any{"agentType": "Explore", "description": "Explore files"})
		fh.Put(path.Join(proj, rootCLI, "subagents", "agent-sub1.meta.json"), subMeta, time.Now())
		fh.Put(path.Join(proj, rootCLI, "subagents", "agent-sub1.jsonl"), encode([]line{
			msg("user", "su1", "", "2026-10-01T10:00:02Z", "Check repo", line{"cwd": rootRepo, "isSidechain": true, "sessionId": rootCLI}),
			msg("assistant", "sa1", "su1", "2026-10-01T10:00:03Z", text("Repo checked."), line{"cwd": rootRepo, "isSidechain": true, "sessionId": rootCLI}),
		}), time.Now())
		return fh
	}, rootCLI)
}
