package e2e

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/agents/grok"
	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/testkit/fakegrok"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

const (
	grokMainID  = "g0g0g0g0-0000-4000-8000-000000000001"
	grokChildID = "g0g0g0g0-0000-4000-8000-000000000002"
)

func grokInstall(l location) agent.Install {
	return agent.Install{
		Agent:    "grok",
		Version:  fakegrok.Version,
		MainRoot: "grok",
		Present:  true,
		Roots: map[string]string{
			"grok":   filepath.Join(l.m.Facts.Home, ".grok"),
			"cursor": filepath.Join(l.m.Facts.Home, ".cursor"),
		},
	}
}

func grokSessionDir(l location, sid string) string {
	return filepath.Join(grokInstall(l).Root("grok"), "agent-host-daemon", "sessions", sid)
}

func grokWorld(t *testing.T) (location, location, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Grok Build hooks and lsof live checks in this test are POSIX")
	}
	root := t.TempDir()
	box, here := newLocation(t, "box", root), newLocation(t, "here", root)
	grokDir := grokInstall(box).Root("grok")
	secret := "sk-ant-" + strings.Repeat("z", 30)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	if err := fakegrok.Seed(grokDir, grokMainID, fakegrok.SeedOptions{
		Title:     "Cache refactor",
		CWD:       box.repo,
		CreatedAt: now,
		UpdatedAt: now.Add(time.Minute),
		Account:   "demo-user@example.com",
	}, fakegrok.Turn{
		User:      "Refactor " + box.repo + "/cache.go using " + secret,
		Assistant: "Updated " + box.repo + "/cache.go with TTL expiry.",
		Thinking:  "Checking cache keys in " + box.repo,
		Time:      now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := fakegrok.Seed(grokDir, grokChildID, fakegrok.SeedOptions{
		Title:          "Audit TTL",
		CWD:            box.repo,
		ParentID:       grokMainID,
		RootID:         grokMainID,
		ParentToolCall: "call-audit",
		CreatedAt:      now.Add(20 * time.Second),
		UpdatedAt:      now.Add(40 * time.Second),
	}, fakegrok.Turn{
		User:      "Check negative TTL in " + box.repo,
		Assistant: "Handled safely.",
		Time:      now.Add(20 * time.Second),
	}); err != nil {
		t.Fatal(err)
	}
	return box, here, secret
}

func grokSessions(t *testing.T, l location, m *grok.Module) map[agent.SessionID]agent.Summary {
	t.Helper()
	out := map[agent.SessionID]agent.Summary{}
	for _, s := range listAgent(t, l, m, grokInstall(l)) {
		out[s.Key.Session] = s
	}
	return out
}

func grokReach(m *grok.Module, ls ...location) journal.Reach {
	var sides move.SideSessions
	for _, l := range ls {
		sides = append(sides, move.Side{Machine: l.m, Module: m, Install: grokInstall(l)})
	}
	return journal.Reach{FS: func(string) (host.FS, error) { return host.LocalFS(), nil }, Sessions: sides}
}

func TestGrokBuildMoveRedactAndUndo(t *testing.T) {
	box, here, secret := grokWorld(t)
	m := grok.New()
	ctx := context.Background()
	state := t.TempDir()

	src := grokSessions(t, box, m)[grokMainID]
	in := move.Input{
		Source:  move.Side{Machine: box.m, Module: m, Install: grokInstall(box)},
		Session: src,
		Target:  move.Side{Machine: here.m, Module: m, Install: grokInstall(here)},
	}
	p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo, Redact: true, Notify: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Blockers) > 0 {
		t.Fatalf("unexpected blockers: %v", p.Blockers)
	}
	res, err := move.Apply(ctx, p, in, move.Env{StateDir: state})
	if err != nil {
		t.Fatal(err)
	}

	moved := grokSessions(t, here, m)[grokMainID]
	if moved.CWD != here.repo || moved.Title != "Cache refactor" || moved.Subagents != 1 {
		t.Fatalf("unexpected moved summary: %+v", moved)
	}
	for _, sid := range []string{grokMainID, grokChildID} {
		dir := grokSessionDir(here, sid)
		if err := fakegrok.ValidateSession(dir); err != nil {
			t.Fatalf("moved session %s failed ValidateSession: %v", sid, err)
		}
		b, err := os.ReadFile(filepath.Join(dir, "session.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(box.repo)) {
			t.Errorf("moved session %s still contains source repo %s", sid, box.repo)
		}
		if bytes.Contains(b, []byte(secret)) {
			t.Errorf("moved session %s still contains unredacted secret", sid)
		}
	}

	// Departure recorded on source lineage.
	lin, err := lineage.Read(host.LocalFS(), src.Path)
	if err != nil || lin == nil || len(lin.ActiveHops()) != 1 {
		t.Fatalf("expected departure on source lineage: %v %+v", err, lin)
	}

	// Undo removes the moved copy cleanly while unused.
	j, err := journal.Load(state, res.Journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Undo(ctx, grokReach(m, box, here), false); err != nil {
		t.Fatalf("Undo: %v", err)
	}
	if len(grokSessions(t, here, m)) != 0 {
		t.Fatalf("expected 0 Grok Build sessions on target after Undo, got %+v", grokSessions(t, here, m))
	}
	for _, name := range []string{"session.sqlite", "meta.json"} {
		if _, err := os.Stat(filepath.Join(grokSessionDir(here, grokMainID), name)); !os.IsNotExist(err) {
			t.Fatalf("expected destination %s removed after Undo, got %v", name, err)
		}
	}
}

func TestGrokBuildDeleteOldCopyAndMoveBack(t *testing.T) {
	box, here, _ := grokWorld(t)
	m := grok.New()
	ctx := context.Background()
	state := t.TempDir()

	src := grokSessions(t, box, m)[grokMainID]
	in := move.Input{
		Source:  move.Side{Machine: box.m, Module: m, Install: grokInstall(box)},
		Session: src,
		Target:  move.Side{Machine: here.m, Module: m, Install: grokInstall(here)},
	}
	p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo})
	if err != nil || len(p.Blockers) > 0 {
		t.Fatalf("Build: %v %v", err, p.Blockers)
	}
	if _, err := move.Apply(ctx, p, in, move.Env{StateDir: state}); err != nil {
		t.Fatal(err)
	}

	// Delete old copy on box using app.DeleteOldCopy.
	t.Setenv("HOME", box.m.Facts.Home)
	t.Setenv("HOPSESH_GROK_HOME", grokInstall(box).Root("grok"))
	t.Setenv("HOPSESH_GROK_CONFIG_DIR", grokInstall(box).Root("cursor"))
	cfg := config.Defaults()
	a := app.New(cfg, all.Registry(), state, nil)
	defer a.Catalog.Close()
	inv := a.Scan(ctx, app.ScanOptions{NoCache: true, SkipGit: true, Hosts: []string{app.LocalName()}})
	defer inv.Close()
	// Verify box's copy is still present before calling DeleteOldCopy.
	if _, err := os.Stat(grokSessionDir(box, grokMainID)); err != nil {
		t.Fatalf("expected source dir present before DeleteOldCopy: %v", err)
	}
	if _, err := a.DeleteOldCopy(ctx, inv, app.LocalName(), src.Key.String(), app.DeleteOldCopyOptions{}); err == nil || !strings.Contains(err.Error(), "unverified-active-copy") {
		t.Fatalf("expected unverified-active-copy refusal without Force, got %v", err)
	}
	delRes, err := a.DeleteOldCopy(ctx, inv, app.LocalName(), src.Key.String(), app.DeleteOldCopyOptions{Force: true})
	if err != nil {
		t.Fatalf("DeleteOldCopy: %v", err)
	}
	if delRes.DeletedFiles == 0 {
		t.Fatalf("expected DeletedFiles > 0, got %+v", delRes)
	}
	if _, err := os.Stat(grokSessionDir(box, grokMainID)); !os.IsNotExist(err) {
		t.Fatalf("expected source dir deleted, got %v", err)
	}

	// Move back from here to box after old copy cleanup succeeds cleanly.
	moved := grokSessions(t, here, m)[grokMainID]
	movedLin, _ := lineage.Read(host.LocalFS(), moved.Path)
	backIn := move.Input{
		Source:  move.Side{Machine: here.m, Module: m, Install: grokInstall(here)},
		Session: moved,
		Lineage: movedLin,
		Target:  move.Side{Machine: box.m, Module: m, Install: grokInstall(box)},
	}
	bp, err := move.Build(ctx, backIn, move.Options{TargetDir: box.repo})
	if err != nil || len(bp.Blockers) > 0 {
		t.Fatalf("move-back Build: %v %v", err, bp.Blockers)
	}
	if _, err := move.Apply(ctx, bp, backIn, move.Env{StateDir: state}); err != nil {
		t.Fatalf("move-back Apply: %v", err)
	}
	if err := fakegrok.ValidateSession(grokSessionDir(box, grokMainID)); err != nil {
		t.Fatalf("moved-back session failed ValidateSession: %v", err)
	}
}
