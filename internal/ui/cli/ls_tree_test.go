package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/agents/claude"
	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func TestLSTreeIncludesChildrenAddedDirRepoAndForks(t *testing.T) {
	homeDir := t.TempDir()
	claudeDir := filepath.Join(homeDir, ".claude")
	deskDir := filepath.Join(homeDir, "Library", "Application Support", "Claude")
	if runtime.GOOS == "windows" {
		appData := filepath.Join(homeDir, "AppData", "Roaming")
		t.Setenv("APPDATA", appData)
		deskDir = filepath.Join(appData, "Claude")
	}
	acctDir := filepath.Join(deskDir, "claude-code-sessions", "acct-1", "org-1")
	t.Setenv("HOME", homeDir)
	t.Setenv("USERPROFILE", homeDir)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(homeDir, ".config"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(homeDir, ".local", "share"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(homeDir, ".local", "state"))

	rootRepo := filepath.Join(homeDir, "git", "course-dash")
	addedRepo := filepath.Join(homeDir, "git", "InAction")
	sideWT := filepath.Join(addedRepo, ".claude", "worktrees", "sdk-v2")

	rootID := "4a6e8af1-0000-4000-8000-000000000001"
	sideID := "5a6e8af1-0000-4000-8000-000000000002"
	forkID := "6a6e8af1-0000-4000-8000-000000000003"
	rootDesk := "local_root_inaction"
	sideDesk := "local_side_sdk"
	forkDesk := "local_fork_alt"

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

	writeJSON(filepath.Join(acctDir, rootDesk+".json"), map[string]any{
		"sessionId":                rootDesk,
		"cliSessionId":             rootID,
		"title":                    "Coordinator",
		"cwd":                      rootRepo,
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
		"title":        "Forked Option",
		"cwd":          rootRepo,
		"spawnedFrom":  map[string]any{"sessionId": rootDesk, "userFork": true},
	})
	mustWrite(filepath.Join(deskDir, "side-session-notes", rootDesk, "plan.md"), []byte("shared note\n"))

	rootProj := filepath.Join(claudeDir, "projects", claude.Slug(rootRepo))
	writeJSONL(filepath.Join(rootProj, rootID+".jsonl"), []map[string]any{
		{"type": "user", "uuid": "u1", "parentUuid": nil, "sessionId": rootID, "cwd": rootRepo, "timestamp": "2026-10-01T10:00:00Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Coordinate"}},
		{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "sessionId": rootID, "cwd": rootRepo, "timestamp": "2026-10-01T10:00:01Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Ok"}}}},
	})
	writeJSONL(filepath.Join(claudeDir, "projects", claude.Slug(sideWT), sideID+".jsonl"), []map[string]any{
		{"type": "user", "uuid": "su1", "parentUuid": nil, "sessionId": sideID, "cwd": sideWT, "timestamp": "2026-10-01T10:00:02Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Work in worktree"}},
	})
	writeJSONL(filepath.Join(rootProj, forkID+".jsonl"), []map[string]any{
		{"type": "user", "uuid": "fu1", "parentUuid": nil, "sessionId": forkID, "cwd": rootRepo, "timestamp": "2026-10-01T10:00:03Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Explore alt"}},
	})

	var textBuf bytes.Buffer
	cmd := NewRoot(&textBuf, all.Registry())
	cmd.SetArgs([]string{"ls", "--tree", "--repo", "InAction", "--no-git"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("ls --tree text failed: %v", err)
	}
	gotText := textBuf.String()
	if !strings.Contains(gotText, "[side-session]") || !strings.Contains(gotText, "SDK Worktree") || !strings.Contains(gotText, "1 shared note(s)") {
		t.Fatalf("unexpected tree text output:\n%s", gotText)
	}
	if strings.Contains(gotText, "[fork]") {
		t.Fatalf("forks must be excluded unless --with-forks:\n%s", gotText)
	}

	var jsonBuf bytes.Buffer
	jcmd := NewRoot(&jsonBuf, all.Registry())
	jcmd.SetArgs([]string{"ls", "--tree", "--with-forks", "--repo", "InAction", "--no-git", "--json"})
	if err := jcmd.Execute(); err != nil {
		t.Fatalf("ls --tree --with-forks --json failed: %v", err)
	}
	var payload struct {
		Trees map[string]agent.GraphSummary `json:"trees"`
	}
	if err := json.Unmarshal(jsonBuf.Bytes(), &payload); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, jsonBuf.String())
	}
	if len(payload.Trees) != 1 {
		t.Fatalf("expected 1 tree in json, got %+v", payload.Trees)
	}
	for _, tr := range payload.Trees {
		if len(tr.Nodes) != 3 { // root + side-session + fork (plus no subagents)
			t.Fatalf("expected 3 nodes with --with-forks, got %d: %+v", len(tr.Nodes), tr.Nodes)
		}
		if len(tr.NotePaths) != 1 {
			t.Fatalf("expected 1 notePath, got %+v", tr.NotePaths)
		}
	}
}
