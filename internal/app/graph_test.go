package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/roeehrl/hopsesh/agents/claude"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/registry"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func TestAppDiscoverTree(t *testing.T) {
	homeDir := t.TempDir()
	claudeDir := filepath.Join(homeDir, ".claude")
	t.Setenv("HOME", homeDir)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)

	repoDir := filepath.Join(homeDir, "git", "main-repo")
	projDir := filepath.Join(claudeDir, "projects", claude.Slug(repoDir))
	mustMkdir := func(p string) {
		t.Helper()
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustMkdir(projDir)

	writeJSONL := func(p string, recs []map[string]any) {
		t.Helper()
		var b []byte
		for _, r := range recs {
			lb, _ := json.Marshal(r)
			b = append(b, lb...)
			b = append(b, '\n')
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	rootID := "11111111-1111-4111-8111-111111111111"
	writeJSONL(filepath.Join(projDir, rootID+".jsonl"), []map[string]any{
		{"type": "user", "uuid": "u1", "parentUuid": nil, "sessionId": rootID, "cwd": repoDir, "timestamp": "2026-10-01T10:00:00Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Hello tree"}},
		{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "sessionId": rootID, "cwd": repoDir, "timestamp": "2026-10-01T10:00:01Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Hi"}}}},
	})
	subDir := filepath.Join(projDir, rootID, "subagents")
	mustMkdir(subDir)
	if err := os.WriteFile(filepath.Join(subDir, "agent-a1.meta.json"), []byte(`{"agentType":"Explore","description":"Check docs","spawnDepth":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	writeJSONL(filepath.Join(subDir, "agent-a1.jsonl"), []map[string]any{
		{"type": "user", "uuid": "su1", "parentUuid": nil, "sessionId": rootID, "cwd": repoDir, "timestamp": "2026-10-01T10:00:02Z", "isSidechain": true, "message": map[string]any{"role": "user", "content": "Check"}},
	})

	reg, err := registry.New(claude.New())
	if err != nil {
		t.Fatal(err)
	}
	a := New(config.Config{}, reg, t.TempDir(), nil)
	t.Cleanup(func() { _ = a.Catalog.Close() })
	ctx := context.Background()
	inv := a.Scan(ctx, ScanOptions{Hosts: []string{LocalName()}, NoCache: true, SkipGit: true})
	defer inv.Close()

	if len(inv.Entries) != 1 {
		t.Fatalf("expected 1 root entry in Scan, got %d", len(inv.Entries))
	}
	trees := a.DiscoverTrees(ctx, inv, inv.Entries, agent.DefaultGraphOptions())
	k := EntryIdentity(inv.Entries[0].Machine, inv.Entries[0].Session.Key.String())
	tr, ok := trees[k]
	if !ok {
		t.Fatalf("missing tree for %q", k)
	}
	if len(tr.Nodes) != 2 {
		t.Fatalf("expected 2 tree nodes (root + subagent), got %d: %+v", len(tr.Nodes), tr.Nodes)
	}
}

func TestDiscoverTreeSelectedNilAndDetachedInventory(t *testing.T) {
	homeDir := t.TempDir()
	claudeDir := filepath.Join(homeDir, ".claude")
	t.Setenv("HOME", homeDir)
	t.Setenv("CLAUDE_CONFIG_DIR", claudeDir)

	repoDir := filepath.Join(homeDir, "git", "main-repo")
	projDir := filepath.Join(claudeDir, "projects", claude.Slug(repoDir))
	mustMkdir := func(p string) {
		t.Helper()
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mustMkdir(projDir)

	writeJSONL := func(p string, recs []map[string]any) {
		t.Helper()
		var b []byte
		for _, r := range recs {
			lb, _ := json.Marshal(r)
			b = append(b, lb...)
			b = append(b, '\n')
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	rootID := "22222222-2222-4222-8222-222222222222"
	writeJSONL(filepath.Join(projDir, rootID+".jsonl"), []map[string]any{
		{"type": "user", "uuid": "u1", "parentUuid": nil, "sessionId": rootID, "cwd": repoDir, "timestamp": "2026-10-01T10:00:00Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Hello selected tree"}},
		{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "sessionId": rootID, "cwd": repoDir, "timestamp": "2026-10-01T10:00:01Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Hi"}}}},
	})
	subDir := filepath.Join(projDir, rootID, "subagents")
	mustMkdir(subDir)
	if err := os.WriteFile(filepath.Join(subDir, "agent-a1.meta.json"), []byte(`{"agentType":"Explore","description":"Check docs","spawnDepth":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	writeJSONL(filepath.Join(subDir, "agent-a1.jsonl"), []map[string]any{
		{"type": "user", "uuid": "su1", "parentUuid": nil, "sessionId": rootID, "cwd": repoDir, "timestamp": "2026-10-01T10:00:02Z", "isSidechain": true, "message": map[string]any{"role": "user", "content": "Check"}},
	})

	reg, err := registry.New(claude.New())
	if err != nil {
		t.Fatal(err)
	}
	a := New(config.Config{}, reg, t.TempDir(), nil)
	t.Cleanup(func() { _ = a.Catalog.Close() })
	ctx := context.Background()
	inv := a.Scan(ctx, ScanOptions{Hosts: []string{LocalName()}, NoCache: true, SkipGit: true})
	defer inv.Close()
	if len(inv.Entries) != 1 {
		t.Fatalf("expected 1 root entry, got %d", len(inv.Entries))
	}
	e := inv.Entries[0]

	for _, tc := range []struct {
		name string
		inv  *Inventory
	}{
		{name: "nil inventory", inv: nil},
		{name: "detached inventory", inv: inv.DetachedCopy()},
	} {
		tr, err := a.DiscoverTreeSelected(ctx, tc.inv, e, agent.DefaultGraphOptions())
		if err != nil {
			t.Fatalf("%s: DiscoverTreeSelected: %v", tc.name, err)
		}
		if len(tr.Nodes) != 2 {
			t.Fatalf("%s: expected 2 tree nodes, got %d: %+v", tc.name, len(tr.Nodes), tr.Nodes)
		}
	}
}
