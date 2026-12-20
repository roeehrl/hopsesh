package move

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/agents/claude"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func testClaudeDesktopDir(t *testing.T, homeDir string) (deskDir, appData string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		appData = filepath.Join(homeDir, "AppData", "Roaming")
		t.Setenv("APPDATA", appData)
		return filepath.Join(appData, "Claude"), appData
	}
	return filepath.Join(homeDir, "Library", "Application Support", "Claude"), ""
}

func TestGraphContinueClaudeDesktopToAntigravityAndUndo(t *testing.T) {
	homeDir := t.TempDir()
	claudeDir := filepath.Join(homeDir, ".claude")
	deskDir, appData := testClaudeDesktopDir(t, homeDir)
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
	if appData != "" {
		facts.Env["APPDATA"] = appData
	}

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

	assertGraphReportsOnce(t, p)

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
	deskDir, appData := testClaudeDesktopDir(t, homeDir)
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
	if appData != "" {
		if facts.Env == nil {
			facts.Env = map[string]string{}
		}
		facts.Env["APPDATA"] = appData
	}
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

	// Only loaded, idle, in the desktop app: it moves as it is now, with a warning.
	writeJSON(filepath.Join(claudeDir, "sessions", "live-side.json"), map[string]any{"pid": os.Getpid(), "sessionId": sideID, "status": "idle", "entrypoint": "claude-desktop"})
	pIdle, err := Build(ctx, in, Options{TargetDir: repoDir, Worktree: WorktreeMain})
	if err != nil {
		t.Fatal(err)
	}
	if len(pIdle.Blockers) > 0 {
		t.Fatalf("an idle child loaded in the app should not block, got %v", pIdle.Blockers)
	}
	if !strings.Contains(strings.Join(pIdle.Warnings, "\n"), "loaded in the desktop app on mac but idle") {
		t.Fatalf("expected the idle-in-app warning, got %v", pIdle.Warnings)
	}
	if pIdle.Graph == nil || len(pIdle.Graph.Nodes) != 2 || pIdle.Graph.Nodes[1].Skipped {
		t.Fatalf("expected the idle child to move, got %+v", pIdle.Graph)
	}

	// Working in the app: still blocked.
	writeJSON(filepath.Join(claudeDir, "sessions", "live-side.json"), map[string]any{"pid": os.Getpid(), "sessionId": sideID, "status": "busy", "entrypoint": "claude-desktop"})
	pBusy, err := Build(ctx, in, Options{TargetDir: repoDir, Worktree: WorktreeMain})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(pBusy.Blockers, "\n"), "Live Child") {
		t.Fatalf("expected a blocker for a child working in the app, got %v", pBusy.Blockers)
	}
}

func TestClaudeAntigravityRoundTripGraph(t *testing.T) {
	homeDir := t.TempDir()
	claudeDir := filepath.Join(homeDir, ".claude")
	deskDir, appData := testClaudeDesktopDir(t, homeDir)
	acctDir := filepath.Join(deskDir, "claude-code-sessions", "acct-1", "org-1")
	geminiDir := filepath.Join(homeDir, ".gemini")
	stateDir := filepath.Join(t.TempDir(), "state")

	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	t.Setenv("HOPSESH_ANTIGRAVITY_GEMINI_DIR", geminiDir)

	rootRepo := filepath.Join(homeDir, "git", "main-repo")
	side1WT := filepath.Join(rootRepo, ".claude", "worktrees", "feat-1")
	side2WT := filepath.Join(rootRepo, ".claude", "worktrees", "feat-2")
	for _, d := range []string{rootRepo, side1WT, side2WT, filepath.Join(geminiDir, "antigravity-cli", "conversations")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeJSON := func(p string, v any) {
		b, _ := json.Marshal(v)
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeJSONL := func(p string, recs []map[string]any) {
		var b []byte
		for _, r := range recs {
			lb, _ := json.Marshal(r)
			b = append(b, lb...)
			b = append(b, '\n')
		}
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	rootID := "7a6e8af1-0000-4000-8000-000000000001"
	child1ID := "7a6e8af1-0000-4000-8000-000000000002"
	child2ID := "7a6e8af1-0000-4000-8000-000000000003"
	rootDesk := "local_rt_root"
	child1Desk := "local_rt_child1"
	child2Desk := "local_rt_child2"

	rootDeskPath := filepath.Join(acctDir, rootDesk+".json")
	writeJSON(rootDeskPath, map[string]any{"sessionId": rootDesk, "cliSessionId": rootID, "title": "Coordinator", "cwd": rootRepo})
	writeJSON(filepath.Join(acctDir, child1Desk+".json"), map[string]any{"sessionId": child1Desk, "cliSessionId": child1ID, "title": "Editable Child", "cwd": side1WT, "spawnedFrom": map[string]any{"sessionId": rootDesk, "sideSession": true, "name": "worker-1"}})
	writeJSON(filepath.Join(acctDir, child2Desk+".json"), map[string]any{"sessionId": child2Desk, "cliSessionId": child2ID, "title": "Untouched Child", "cwd": side2WT, "spawnedFrom": map[string]any{"sessionId": rootDesk, "sideSession": true, "name": "worker-2"}})
	_ = os.MkdirAll(filepath.Join(deskDir, "side-session-notes", rootDesk), 0o755)
	_ = os.WriteFile(filepath.Join(deskDir, "side-session-notes", rootDesk, "spec.md"), []byte("ROUNDTRIP-SPEC\n"), 0o600)

	rootPath := filepath.Join(claudeDir, "projects", claude.Slug(rootRepo), rootID+".jsonl")
	child1Path := filepath.Join(claudeDir, "projects", claude.Slug(side1WT), child1ID+".jsonl")
	child2Path := filepath.Join(claudeDir, "projects", claude.Slug(side2WT), child2ID+".jsonl")
	writeJSONL(rootPath, []map[string]any{
		{"type": "user", "uuid": "ru1", "parentUuid": nil, "sessionId": rootID, "cwd": rootRepo, "timestamp": "2026-10-01T10:00:00Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Start coordinator"}},
		{"type": "assistant", "uuid": "ra1", "parentUuid": "ru1", "sessionId": rootID, "cwd": rootRepo, "timestamp": "2026-10-01T10:00:01Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Coordinating."}}}},
	})
	writeJSONL(child1Path, []map[string]any{
		{"type": "user", "uuid": "c1u1", "parentUuid": nil, "sessionId": child1ID, "cwd": side1WT, "timestamp": "2026-10-01T10:00:02Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Initial child1 work"}},
		{"type": "assistant", "uuid": "c1a1", "parentUuid": "c1u1", "sessionId": child1ID, "cwd": side1WT, "timestamp": "2026-10-01T10:00:03Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Child1 initial done."}}}},
	})
	writeJSONL(child2Path, []map[string]any{
		{"type": "user", "uuid": "c2u1", "parentUuid": nil, "sessionId": child2ID, "cwd": side2WT, "timestamp": "2026-10-01T10:00:04Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Untouched task"}},
		{"type": "assistant", "uuid": "c2a1", "parentUuid": "c2u1", "sessionId": child2ID, "cwd": side2WT, "timestamp": "2026-10-01T10:00:05Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Untouched reply."}}}},
	})

	ctx := context.Background()
	cm, am := claude.New(), antigravity.New()
	facts := host.ProbeLocalFast(ctx, []agent.Spec{cm.Spec(), am.Spec()})
	facts.Home = homeDir
	if facts.Env == nil {
		facts.Env = map[string]string{}
	}
	facts.Env["CLAUDE_CONFIG_DIR"] = claudeDir
	facts.Env["HOPSESH_ANTIGRAVITY_GEMINI_DIR"] = geminiDir
	if appData != "" {
		facts.Env["APPDATA"] = appData
	}

	m := &host.Machine{Name: "mac", Local: true, Facts: facts}
	cin := agent.Install{Agent: "claude", Present: true, Version: "2.1.345", Roots: map[string]string{"home": claudeDir}}
	ain := agent.Install{Agent: "antigravity", Present: true, Version: "1.5.31", Roots: map[string]string{"gemini": geminiDir}}

	ch, _ := m.For(ctx, cm.Spec(), cin, nil)
	clist, _ := cm.List(ctx, ch, cin)
	var rootClaudeSum agent.Summary
	for _, s := range clist.Sessions {
		if string(s.Key.Session) == rootID {
			rootClaudeSum = s
		}
	}

	// 1. Forward transfer: Claude Desktop tree -> Antigravity.
	fwdIn := Input{Source: Side{Machine: m, Module: cm, Install: cin}, Session: rootClaudeSum, Target: Side{Machine: m, Module: am, Install: ain}}
	pFwd, err := Build(ctx, fwdIn, Options{ReposDir: filepath.Join(homeDir, "git"), TargetDir: rootRepo, Worktree: WorktreeMain, Notify: true})
	if err != nil || len(pFwd.Blockers) > 0 {
		t.Fatalf("forward Build: err=%v blockers=%v", err, pFwd.Blockers)
	}
	resFwd, err := Apply(ctx, pFwd, fwdIn, Env{StateDir: stateDir})
	if err != nil {
		t.Fatalf("forward Apply: %v", err)
	}
	var agyChild1ID string
	for _, nr := range resFwd.Graph.Nodes {
		if string(nr.SourceID) == child1ID {
			agyChild1ID = string(nr.TargetID)
		}
	}

	// Snapshot Claude Desktop metadata & untouched root/child2 native transcripts before return.
	deskBefore, _ := os.ReadFile(rootDeskPath)
	claudeRootBefore, _ := os.ReadFile(rootPath)
	claudeChild2Before, _ := os.ReadFile(child2Path)

	// 2. Simulate work in Antigravity: spawn a brand new child3 under agy root.
	tj, err := journal.New(stateDir, "test", "spawn")
	if err != nil {
		t.Fatal(err)
	}
	ahw, err := m.For(ctx, am.Spec(), ain, tj)
	if err != nil {
		t.Fatal(err)
	}
	ah, _ := m.For(ctx, am.Spec(), ain, nil)
	newAgySubID := "9a6e8af1-0000-4000-8000-000000000099"
	agyRootID := string(pFwd.Placement.Key.Session)
	if wNew, err := am.WriteChild(ctx, ahw, ain, ir.WriteRequest{
		OperationID: "agy-spawn-sub3",
		Mode:        ir.WriteNew,
		SessionID:   newAgySubID,
		ParentID:    agyRootID,
		RootID:      agyRootID,
		Depth:       1,
		Edge:        ir.EdgeSubagent,
		Role:        "New Agy Tracer",
		TypeName:    "research",
		Header:      ir.Header{CWD: rootRepo, Title: "Spawned In Agy", Created: time.Now().UTC()},
		Items: []ir.Item{
			{Node: "n1", Role: ir.RoleUser, Text: "Trace edge case"},
			{Node: "n2", Role: ir.RoleAgent, Text: "EDGE-TOKEN-4455"},
		},
	}); err != nil {
		t.Fatalf("WriteChild new agy child3: %v", err)
	} else {
		_ = am.FinalizeGraph(ctx, ahw, ain, pFwd.Placement.Key, []agent.WrittenChild{{
			SourceID: agent.SessionID(newAgySubID), TargetID: agent.SessionID(newAgySubID), ParentID: agent.SessionID(agyRootID),
			Edge: ir.EdgeSubagent, Role: "New Agy Tracer", TypeName: "research", Title: "Spawned In Agy", CWD: rootRepo, Path: wNew.Path, Result: wNew,
		}}, nil)
	}

	// 3. Return transfer: Antigravity -> Claude.
	alist, err := am.List(ctx, ah, ain)
	if err != nil {
		t.Fatal(err)
	}
	var agyRootSum agent.Summary
	for _, s := range alist.Sessions {
		if s.Key.Session == pFwd.Placement.Key.Session {
			agyRootSum = s
		}
	}
	osfs := host.LocalFS()
	agyRootAnchor := filepath.Join(geminiDir, "hopsesh", "antigravity", "sessions", agyRootID+".jsonl")
	agyRootLin, _ := lineage.Read(osfs, agyRootAnchor)
	claudeRootLin, _ := lineage.Read(osfs, rootPath)

	retIn := Input{
		Source:  Side{Machine: m, Module: am, Install: ain},
		Session: agyRootSum,
		Lineage: agyRootLin,
		Target:  Side{Machine: m, Module: cm, Install: cin},
		Copies:  []Copy{{Summary: rootClaudeSum, Lineage: claudeRootLin}},
	}
	pRet, err := Build(ctx, retIn, Options{ReposDir: filepath.Join(homeDir, "git"), TargetDir: rootRepo, Worktree: WorktreeMain, Notify: true})
	if err != nil || len(pRet.Blockers) > 0 {
		t.Fatalf("return Build: err=%v blockers=%v", err, pRet.Blockers)
	}
	actions := map[string]string{}
	for _, np := range pRet.Graph.Nodes {
		actions[string(np.SourceID)] = np.Action
	}
	if actions[agyRootID] != "same" || actions[agyChild1ID] != "same" || actions[newAgySubID] != "new" {
		t.Fatalf("unexpected return actions: %+v", actions)
	}

	resRet, err := Apply(ctx, pRet, retIn, Env{StateDir: stateDir})
	if err != nil {
		t.Fatalf("return Apply: %v", err)
	}

	// Desktop metadata and untouched transcripts must never change.
	deskAfter, _ := os.ReadFile(rootDeskPath)
	if !bytes.Equal(deskBefore, deskAfter) {
		t.Fatal("Claude Desktop private session file was mutated")
	}
	claudeRootAfter, _ := os.ReadFile(rootPath)
	claudeChild2After, _ := os.ReadFile(child2Path)
	if !bytes.Equal(claudeRootBefore, claudeRootAfter) || !bytes.Equal(claudeChild2Before, claudeChild2After) {
		t.Fatal("untouched root or child2 Claude JSONL was modified")
	}

	// Verify brand-new child3 landed under <root>/subagents/agent-*.jsonl + .meta.json and shared notes landed in Claude!
	var sub3Path string
	for _, nr := range resRet.Graph.Nodes {
		if string(nr.SourceID) == newAgySubID {
			sub3Path = nr.Path
		}
	}
	if !strings.Contains(filepath.ToSlash(sub3Path), "/"+rootID+"/subagents/agent-") {
		t.Fatalf("expected new child3 under subagents/, got %q", sub3Path)
	}
	if b, err := os.ReadFile(sub3Path); err != nil || !strings.Contains(string(b), "EDGE-TOKEN-4455") {
		t.Fatalf("sub3 JSONL missing content (%v): %s", err, b)
	}
	if _, err := os.Stat(strings.TrimSuffix(sub3Path, ".jsonl") + ".meta.json"); err != nil {
		t.Fatalf("missing sub3 .meta.json: %v", err)
	}

	// Verify child2 departure was cleared (auto-unblocked) on return.
	c2Lin, _ := lineage.Read(osfs, child2Path)
	_, c2Rep, _ := c2Lin.Find(agent.SessionKey{Agent: "claude", Session: agent.SessionID(child2ID)}, m.Name)
	if _, dep := c2Lin.Departed(c2Rep); dep {
		t.Fatal("expected untouched child2 departure cleared on return")
	}
}

// assertGraphReportsOnce checks that a tree plan's JSON carries each converted node's report
// once, on its node, and not again in the graph totals (a 142-node plan printed both).
func assertGraphReportsOnce(t *testing.T, p *Plan) {
	t.Helper()
	b, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Graph struct {
			Nodes []struct {
				Report *json.RawMessage `json:"report"`
			} `json:"nodes"`
			Report map[string]json.RawMessage `json:"report"`
		} `json:"graph"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if _, dup := out.Graph.Report["perNode"]; dup {
		t.Errorf("graph.report repeats every node's report in perNode")
	}
	for _, k := range []string{"nodesTotal", "nodesConverted", "totalUsedTokens", "totalMessages"} {
		if _, ok := out.Graph.Report[k]; !ok {
			t.Errorf("graph.report lost %s", k)
		}
	}
	with := 0
	for _, n := range out.Graph.Nodes {
		if n.Report != nil {
			with++
		}
	}
	if with == 0 {
		t.Errorf("no graph node carries its conversion report")
	}
	if n := p.Graph.Report.NodesConverted; with != n {
		t.Errorf("%d node reports for %d converted nodes", with, n)
	}
}
