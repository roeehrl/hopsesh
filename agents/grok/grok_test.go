package grok

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/testkit/fakegrok"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func testHost(t *testing.T, home string) agent.Host {
	t.Helper()
	return testHostOS(t, home, runtime.GOOS)
}

func testHostOS(t *testing.T, home, goos string) agent.Host {
	t.Helper()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("GROK_HOME", "")
	t.Setenv("HOPSESH_GROK_HOME", "")
	t.Setenv("HOPSESH_GROK_CONFIG_DIR", "")
	m := &host.Machine{
		Name:  "local",
		Local: true,
		Facts: host.Facts{
			OS:   goos,
			Home: home,
			Env:  map[string]string{"HOME": home, "USERPROFILE": home},
		},
	}
	mod := New()
	in := agent.Install{
		Agent: id,
		Roots: map[string]string{
			rootGrok:   filepath.Join(home, ".grok"),
			rootCursor: filepath.Join(home, ".cursor"),
		},
		MainRoot: rootGrok,
		Present:  true,
		Version:  fakegrok.Version,
	}
	j, err := journal.New(t.TempDir(), "test", "grok")
	if err != nil {
		t.Fatal(err)
	}
	h, err := m.For(context.Background(), mod.Spec(), in, j)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func TestDetectDistinguishesGrokBuildFromCursor(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("macOS .app bundle test uses POSIX paths")
	}
	home := t.TempDir()
	// Plain Cursor bundle (same CFBundleIdentifier, different displayBrand).
	cursorApp := filepath.Join(home, "Applications", "Grok Build.app")
	if err := os.MkdirAll(filepath.Join(cursorApp, "Contents", "Resources", "app"), 0o700); err != nil {
		t.Fatal(err)
	}
	plist := `<plist><dict><key>CFBundleIdentifier</key><string>com.todesktop.230313mzl4w4u92</string><key>CFBundleShortVersionString</key><string>3.35.11</string></dict></plist>`
	if err := os.WriteFile(filepath.Join(cursorApp, "Contents", "Info.plist"), []byte(plist), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cursorApp, "Contents", "Resources", "app", "product.json"), []byte(`{"displayBrand":"cursor","nameDisplay":"Cursor"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	h := testHostOS(t, home, "darwin")
	mod := New()
	in, err := mod.Detect(context.Background(), h)
	if err != nil {
		t.Fatal(err)
	}
	if in.Desktop != "" {
		t.Fatalf("vanilla Cursor was misdetected as Grok Build: %+v", in)
	}

	// Real Grok Build product.json.
	if err := fakegrok.WriteMockBundle(cursorApp, "3.35.11"); err != nil {
		t.Fatal(err)
	}
	in, err = mod.Detect(context.Background(), h)
	if err != nil {
		t.Fatal(err)
	}
	if in.Desktop != cursorApp || in.DesktopVersion != "3.35.11" || !in.Present {
		t.Fatalf("expected Grok Build detected, got %+v", in)
	}
	cmd := mod.Resume(in, agent.SessionKey{Agent: id, Session: fakegrok.DemoMain}, agent.Placement{}, agent.ResumeOptions{App: true})
	wantURL := "cursor://anysphere.cursor-deeplink/agent?id=" + fakegrok.DemoMain
	if !slices.Equal(cmd.Argv, []string{"/usr/bin/open", "-a", cursorApp, wantURL}) {
		t.Fatalf("unexpected desktop Resume argv: %v", cmd.Argv)
	}
	if cmd := mod.Resume(in, agent.SessionKey{Agent: id, Session: fakegrok.DemoMain}, agent.Placement{}, agent.ResumeOptions{App: false}); len(cmd.Argv) != 0 {
		t.Fatalf("expected empty CLI resume command, got %v", cmd.Argv)
	}
}

func TestListPreviewRenameLiveAndStamp(t *testing.T) {
	home := t.TempDir()
	grokDir := filepath.Join(home, ".grok")
	repo := filepath.Join(home, "git", "demo")
	if err := fakegrok.Demo(grokDir, repo); err != nil {
		t.Fatal(err)
	}
	archivedID := "11111111-2222-4333-8444-555555555599"
	if err := fakegrok.Seed(grokDir, archivedID, fakegrok.SeedOptions{
		Title:    "Old archived task",
		CWD:      repo,
		Archived: true,
	}, fakegrok.Turn{User: "Archive me", Assistant: "Done."}); err != nil {
		t.Fatal(err)
	}
	forkID := fakegrok.DemoFork
	if err := fakegrok.Seed(grokDir, forkID, fakegrok.SeedOptions{
		Title:         "Forked cache branch",
		CWD:           repo,
		ForkParentID:  fakegrok.DemoMain,
		SeedTurnCount: 1,
	}, fakegrok.Turn{User: "Try alternative TTL", Assistant: "Trying sliding TTL."}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	h := testHost(t, home)
	mod := New()
	in := agent.Install{
		Agent: id, Version: fakegrok.Version, Present: true, MainRoot: rootGrok,
		Roots: map[string]string{rootGrok: grokDir, rootCursor: filepath.Join(home, ".cursor")},
	}
	listing, err := mod.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	byID := map[agent.SessionID]agent.Summary{}
	for _, s := range listing.Sessions {
		byID[s.Key.Session] = s
	}
	if _, subListed := byID[fakegrok.DemoChild]; subListed {
		t.Fatalf("subagent child should not be listed top-level")
	}
	mainSum, ok := byID[fakegrok.DemoMain]
	if !ok {
		t.Fatalf("missing DemoMain in listing: %v", listing.Sessions)
	}
	if mainSum.Title != "Refactor cache layer" || mainSum.CWD != repo || mainSum.Subagents != 1 {
		t.Fatalf("unexpected main summary: %+v", mainSum)
	}
	if mainSum.Account != "demo-user@example.com" {
		t.Fatalf("unexpected account: %q", mainSum.Account)
	}
	if archSum := byID[agent.SessionID(archivedID)]; !slices.Contains(archSum.Kinds, kindArchived) {
		t.Fatalf("expected archived kind on %s, got %+v", archivedID, archSum.Kinds)
	}
	if forkSum := byID[fakegrok.DemoFork]; forkSum.NativeParent != fakegrok.DemoMain {
		t.Fatalf("expected fork NativeParent=%s, got %+v", fakegrok.DemoMain, forkSum.NativeParent)
	}

	// Preview.
	prev, err := mod.Preview(ctx, h, in, mainSum, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(prev.Items) < 2 || !strings.Contains(prev.Items[0].Text, "Refactor the cache layer") {
		t.Fatalf("unexpected preview: %+v", prev.Items)
	}
	if strings.Contains(prev.Items[0].Text, "<user_query>") {
		t.Fatalf("preview leaked <user_query> wrapper: %q", prev.Items[0].Text)
	}

	// Stamp & Rename (when closed).
	stamp1, err := mod.SessionStamp(ctx, h, in, fakegrok.DemoMain)
	if err != nil || !strings.HasPrefix(string(stamp1), "v1:") {
		t.Fatalf("bad stamp: %q %v", stamp1, err)
	}
	if err := mod.Rename(ctx, h, in, mainSum, "Renamed cache session"); err != nil {
		t.Fatal(err)
	}
	stamp2, err := mod.SessionStamp(ctx, h, in, fakegrok.DemoMain)
	if err != nil || stamp2 == stamp1 {
		t.Fatalf("stamp did not change after rename: %q vs %q (%v)", stamp1, stamp2, err)
	}
	if err := fakegrok.ValidateSession(filepath.Join(grokDir, "agent-host-daemon", "sessions", fakegrok.DemoMain)); err != nil {
		t.Fatalf("renamed session failed validation: %v", err)
	}

	// Live detection refuses Rename while held open.
	dbPath := filepath.Join(grokDir, "agent-host-daemon", "sessions", fakegrok.DemoMain, "session.sqlite")
	release, err := fakegrok.Hold(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	live, err := mod.Live(ctx, h, in, []agent.SessionID{fakegrok.DemoMain})
	if err != nil {
		t.Fatal(err)
	}
	if live[fakegrok.DemoMain].State != agent.Live && live[fakegrok.DemoMain].State != agent.Unknown {
		t.Fatalf("expected live or unknown while held, got %+v", live[fakegrok.DemoMain])
	}
	_ = time.Second
}
