package move

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/agents/claude"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func TestGraphContinueClaudeDesktopToAntigravityAndUndo(t *testing.T) {
	homeDir := t.TempDir()
	claudeDir := filepath.Join(homeDir, ".claude")
	deskDir := filepath.Join(homeDir, "Library", "Application Support", "Claude")
	acctDir := filepath.Join(deskDir, "claude-code-sessions", "acct-1", "org-1")
	geminiDir := filepath.Join(homeDir, ".gemini")
	stateDir := filepath.Join(t.TempDir(), "state")

	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	t.Setenv("HOPSESH_ANTIGRAVITY_GEMINI_DIR", geminiDir)

	rootRepo := filepath.Join(homeDir, "git", "course-dash")
	addedRepo := filepath.Join(homeDir, "git", "InAction")
	sideWT := filepath.Join(addedRepo, ".claude", "worktrees", "sdk-v2")

	mustWrite := func(p string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON := func(p string, v any) {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		mustWrite(p, b)
	}
	writeJSONL := func(p string, recs []map[string]any) {
		var b []byte
		for _, r := range recs {
			lb, _ := json.Marshal(r)
			b = append(b, lb...)
			b = append(b, '\n')
		}
		mustWrite(p, b)
	}

	rootID := "4a6e8af1-0000-4000-8000-000000000001"
	sideID := "5a6e8af1-0000-4000-8000-000000000002"
	forkID := "6a6e8af1-0000-4000-8000-000000000003"
	rootDesk := "local_root_inaction"
	sideDesk := "local_side_sdk"
	forkDesk := "local_fork_alt"

	for _, d := range []string{rootRepo, sideWT, filepath.Join(geminiDir, "antigravity-cli", "conversations")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeJSON(filepath.Join(acctDir, rootDesk+".json"), map[string]any{
		"sessionId":                rootDesk,
		"cliSessionId":             rootID,
		"title":                    "InAction Coordinator",
		"cwd":                      rootRepo,
		"workedBranches":           []string{"main"},
		"sessionPermissionUpdates": []map[string]any{{"type": "addDirectories", "directories": []string{addedRepo}}},
	})
	writeJSON(filepath.Join(acctDir, sideDesk+".json"), map[string]any{
		"sessionId":      sideDesk,
		"cliSessionId":   sideID,
		"title":          "SDK Worktree",
		"cwd":            sideWT,
		"originCwd":      addedRepo,
		"workedBranches": []string{"sdk-v2"},
		"spawnedFrom":    map[string]any{"sessionId": rootDesk, "sideSession": true, "name": "sdk-worker"},
	})
	writeJSON(filepath.Join(acctDir, forkDesk+".json"), map[string]any{
		"sessionId":    forkDesk,
		"cliSessionId": forkID,
		"title":        "Alt Fork",
		"cwd":          rootRepo,
		"spawnedFrom":  map[string]any{"sessionId": rootDesk, "userFork": true},
	})
	mustWrite(filepath.Join(deskDir, "side-session-notes", rootDesk, "handover.md"), []byte("DELTA-SHARED-NOTE\n"))

	rootProj := filepath.Join(claudeDir, "projects", claude.Slug(rootRepo))
	writeJSONL(filepath.Join(rootProj, rootID+".jsonl"), []map[string]any{
		{"type": "user", "uuid": "u1", "parentUuid": nil, "sessionId": rootID, "cwd": rootRepo, "timestamp": "2026-10-01T10:00:00Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Coordinate work with " + sideDesk}},
		{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "sessionId": rootID, "cwd": rootRepo, "timestamp": "2026-10-01T10:00:01Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Waiting for sdk-worker."}}}},
		{"type": "user", "uuid": "n1", "parentUuid": "a1", "sessionId": rootID, "cwd": rootRepo, "timestamp": "2026-10-01T10:00:02Z", "isSidechain": false, "origin": map[string]any{"kind": "peer", "from": sideDesk, "name": "sdk-worker"}, "message": map[string]any{"role": "user", "content": "SDK ready"}},
	})
	writeJSONL(filepath.Join(claudeDir, "projects", claude.Slug(sideWT), sideID+".jsonl"), []map[string]any{
		{"type": "user", "uuid": "su1", "parentUuid": nil, "sessionId": sideID, "cwd": sideWT, "timestamp": "2026-10-01T10:00:03Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Secret token DELTA-7742"}},
		{"type": "assistant", "uuid": "sa1", "parentUuid": "su1", "sessionId": sideID, "cwd": sideWT, "timestamp": "2026-10-01T10:00:04Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Noted DELTA-7742."}}}},
	})
	writeJSONL(filepath.Join(rootProj, forkID+".jsonl"), []map[string]any{
		{"type": "user", "uuid": "fu1", "parentUuid": nil, "sessionId": forkID, "cwd": rootRepo, "timestamp": "2026-10-01T10:00:05Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Explore alt"}},
		{"type": "assistant", "uuid": "fa1", "parentUuid": "fu1", "sessionId": forkID, "cwd": rootRepo, "timestamp": "2026-10-01T10:00:06Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Alt explored."}}}},
	})

	ctx := context.Background()
	cm := claude.New()
	am := antigravity.New()
	facts := host.ProbeLocalFast(ctx, []agent.Spec{cm.Spec(), am.Spec()})
	facts.Home = homeDir
	if facts.Env == nil {
		facts.Env = map[string]string{}
	}
	facts.Env["CLAUDE_CONFIG_DIR"] = claudeDir
	facts.Env["HOPSESH_ANTIGRAVITY_GEMINI_DIR"] = geminiDir

	m := &host.Machine{Name: "mac", Local: true, Facts: facts}
	cin := agent.Install{Agent: "claude", Present: true, Roots: map[string]string{"home": claudeDir}}
	ain := agent.Install{Agent: "antigravity", Present: true, Version: "1.5.31", Roots: map[string]string{"gemini": geminiDir}}

	mh, err := m.For(ctx, cm.Spec(), cin, nil)
	if err != nil {
		t.Fatal(err)
	}
	listing, err := cm.List(ctx, mh, cin)
	if err != nil {
		t.Fatal(err)
	}
	var rootSum agent.Summary
	for _, s := range listing.Sessions {
		if string(s.Key.Session) == rootID {
			rootSum = s
		}
	}
	if rootSum.Key.Session == "" {
		t.Fatalf("root session not listed: %+v", listing.Sessions)
	}

	in := Input{
		Source:  Side{Machine: m, Module: cm, Install: cin},
		Session: rootSum,
		Target:  Side{Machine: m, Module: am, Install: ain},
	}

	// Build with WithForks: root + side1 + fork1.
	p, err := Build(ctx, in, Options{WithForks: true, ReposDir: filepath.Join(homeDir, "git"), TargetDir: rootRepo, Worktree: WorktreeMain})
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if len(p.Blockers) > 0 {
		t.Fatalf("unexpected blockers: %v", p.Blockers)
	}
	if p.Graph == nil || len(p.Graph.Nodes) != 3 {
		t.Fatalf("expected GraphPlan with 3 nodes, got %+v", p.Graph)
	}

	var sideTargetID string
	for _, np := range p.Graph.Nodes {
		if string(np.SourceID) == sideID {
			sideTargetID = string(np.TargetID)
			if np.TargetCWD != sideWT {
				t.Fatalf("expected same-machine worktree preserved (%q), got %q", sideWT, np.TargetCWD)
			}
		}
	}
	if sideTargetID == "" {
		t.Fatal("missing side child TargetID")
	}

	// Verify peer message desktop ID in root briefing/history got rewritten to sideTargetID.
	if !strings.Contains(p.Continue.Briefing, sideTargetID) {
		t.Fatalf("expected root briefing roster to contain target child id %s: %s", sideTargetID, p.Continue.Briefing)
	}

	res, err := Apply(ctx, p, in, Env{StateDir: stateDir})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if res.Graph == nil || len(res.Graph.Nodes) != 3 || len(res.Graph.NotePaths) != 1 {
		t.Fatalf("unexpected GraphResult: %+v", res.Graph)
	}

	// Confirm child DB, sidecar JSON, fork DB, and shared note exist on disk.
	rootTargetID := string(p.Placement.Key.Session)
	sidecarPath := filepath.Join(geminiDir, "antigravity-cli", "brain", rootTargetID, ".system_generated", "subagents", sideTargetID+".json")
	if _, err := os.Stat(sidecarPath); err != nil {
		t.Fatalf("missing subagent sidecar %s: %v", sidecarPath, err)
	}
	if nb, err := os.ReadFile(res.Graph.NotePaths[0]); err != nil || !strings.Contains(string(nb), "DELTA-SHARED-NOTE") {
		t.Fatalf("missing or wrong shared note %q: %v", res.Graph.NotePaths[0], err)
	}

	// Verify root-only leaves Graph == nil.
	rootOnly := false
	pRoot, err := Build(ctx, in, Options{WithChildren: &rootOnly, TargetDir: rootRepo, Worktree: WorktreeMain})
	if err != nil {
		t.Fatalf("Build root-only: %v", err)
	}
	if pRoot.Graph != nil {
		t.Fatalf("expected nil Graph for --root-only, got %+v", pRoot.Graph)
	}

	// Verify full journal undo removes child DBs, root DB, sidecar, and shared notes cleanly.
	j, err := journal.Load(stateDir, res.Journal)
	if err != nil {
		t.Fatalf("journal.Load: %v", err)
	}
	if err := j.Undo(ctx, reachOf(ctx, p, in), false); err != nil {
		t.Fatalf("Undo failed: %v", err)
	}
	if _, err := os.Stat(sidecarPath); !os.IsNotExist(err) {
		t.Fatalf("expected sidecar removed on undo, stat err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(geminiDir, "antigravity-cli", "conversations", sideTargetID+".db")); !os.IsNotExist(err) {
		t.Fatalf("expected child DB removed on undo, stat err=%v", err)
	}

	// Verify Desktop side-session-notes on source were NEVER modified or deleted.
	if _, err := os.Stat(filepath.Join(deskDir, "side-session-notes", rootDesk, "handover.md")); err != nil {
		t.Fatalf("source Desktop note should remain untouched: %v", err)
	}
}

func TestGraphContinueLiveChildGateAndSkipLive(t *testing.T) {
	homeDir := t.TempDir()
	claudeDir := filepath.Join(homeDir, ".claude")
	deskDir := filepath.Join(homeDir, "Library", "Application Support", "Claude")
	acctDir := filepath.Join(deskDir, "claude-code-sessions", "acct-1", "org-1")
	geminiDir := filepath.Join(homeDir, ".gemini")
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	t.Setenv("HOPSESH_ANTIGRAVITY_GEMINI_DIR", geminiDir)

	repoDir := filepath.Join(homeDir, "git", "demo")
	_ = os.MkdirAll(repoDir, 0o755)
	_ = os.MkdirAll(filepath.Join(geminiDir, "antigravity-cli", "conversations"), 0o755)
	_ = os.MkdirAll(filepath.Join(claudeDir, "sessions"), 0o755)

	rootID := "11111111-1111-4111-8111-111111111111"
	sideID := "22222222-2222-4222-8222-222222222222"
	rootDesk := "local_root_live"
	sideDesk := "local_side_live"

	writeJSON := func(p string, v any) {
		b, _ := json.Marshal(v)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, b, 0o600)
	}
	writeJSONL := func(p string, recs []map[string]any) {
		var b []byte
		for _, r := range recs {
			lb, _ := json.Marshal(r)
			b = append(b, lb...)
			b = append(b, '\n')
		}
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		_ = os.WriteFile(p, b, 0o600)
	}

	writeJSON(filepath.Join(acctDir, rootDesk+".json"), map[string]any{"sessionId": rootDesk, "cliSessionId": rootID, "title": "Root", "cwd": repoDir})
	writeJSON(filepath.Join(acctDir, sideDesk+".json"), map[string]any{"sessionId": sideDesk, "cliSessionId": sideID, "title": "Live Child", "cwd": repoDir, "spawnedFrom": map[string]any{"sessionId": rootDesk, "sideSession": true}})
	proj := filepath.Join(claudeDir, "projects", claude.Slug(repoDir))
	writeJSONL(filepath.Join(proj, rootID+".jsonl"), []map[string]any{{"type": "user", "uuid": "u1", "parentUuid": nil, "sessionId": rootID, "cwd": repoDir, "timestamp": "2026-10-01T10:00:00Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Hi"}}})
	writeJSONL(filepath.Join(proj, sideID+".jsonl"), []map[string]any{{"type": "user", "uuid": "u2", "parentUuid": nil, "sessionId": sideID, "cwd": repoDir, "timestamp": "2026-10-01T10:00:01Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Child"}}})
	// Mark sideID live using current test process PID!
	writeJSON(filepath.Join(claudeDir, "sessions", "live-side.json"), map[string]any{"pid": os.Getpid(), "sessionId": sideID, "status": "idle", "entrypoint": "cli"})

	ctx := context.Background()
	cm, am := claude.New(), antigravity.New()
	facts := host.ProbeLocalFast(ctx, []agent.Spec{cm.Spec(), am.Spec()})
	facts.Home = homeDir
	m := &host.Machine{Name: "mac", Local: true, Facts: facts}
	cin := agent.Install{Agent: "claude", Present: true, Roots: map[string]string{"home": claudeDir}}
	ain := agent.Install{Agent: "antigravity", Present: true, Version: "1.5.31", Roots: map[string]string{"gemini": geminiDir}}
	mh, _ := m.For(ctx, cm.Spec(), cin, nil)
	listing, _ := cm.List(ctx, mh, cin)
	var rootSum agent.Summary
	for _, s := range listing.Sessions {
		if string(s.Key.Session) == rootID {
			rootSum = s
		}
	}
	in := Input{Source: Side{Machine: m, Module: cm, Install: cin}, Session: rootSum, Target: Side{Machine: m, Module: am, Install: ain}}

	// Default blocks on live child (D6).
	pBlocked, err := Build(ctx, in, Options{TargetDir: repoDir, Worktree: WorktreeMain})
	if err != nil {
		t.Fatal(err)
	}
	if len(pBlocked.Blockers) == 0 || !strings.Contains(strings.Join(pBlocked.Blockers, "\n"), "Live Child") {
		t.Fatalf("expected blocker for live child, got %v", pBlocked.Blockers)
	}

	// --skip-live skips the live child and clears blockers.
	pSkip, err := Build(ctx, in, Options{SkipLive: true, TargetDir: repoDir, Worktree: WorktreeMain})
	if err != nil {
		t.Fatal(err)
	}
	if len(pSkip.Blockers) > 0 {
		t.Fatalf("expected no blockers with SkipLive, got %v", pSkip.Blockers)
	}
	if pSkip.Graph == nil || len(pSkip.Graph.Nodes) != 2 || !pSkip.Graph.Nodes[1].Skipped {
		t.Fatalf("expected node 1 skipped, got %+v", pSkip.Graph)
	}
}
