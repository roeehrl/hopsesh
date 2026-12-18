package gui

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/roeehrl/hopsesh/agents/claude"
	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/testkit"
)

func TestGUISessionTreeScanPlanApplyAndUnblock(t *testing.T) {
	h := t.TempDir()
	testkit.Setenv(t, testkit.Env(h))
	if err := testkit.DemoHome(h); err != nil {
		t.Fatal(err)
	}
	a := NewApp(all.Registry(), WithoutSessionWatching())
	t.Cleanup(a.Shutdown)

	scan, err := a.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	byTitle := map[string]EntryDTO{}
	for _, g := range scan.Groups {
		for _, e := range g.Entries {
			byTitle[e.Title] = e
		}
	}
	for _, title := range []string{"Find the codeword", "What is the codeword in notes.txt?", "subagent", "Speed up the search index"} {
		e, ok := byTitle[title]
		if !ok {
			t.Fatalf("missing demo entry %q", title)
		}
		if e.Subagents != 1 {
			t.Fatalf("entry %q Subagents = %d, want 1", title, e.Subagents)
		}
	}

	agyEntry := byTitle["Speed up the search index"]
	tree, err := a.SessionTree(agyEntry.Machine, agyEntry.Key, true)
	if err != nil {
		t.Fatalf("SessionTree: %v", err)
	}
	if len(tree.Nodes) != 2 || tree.Nodes[1].Edge != "subagent" || tree.Nodes[1].Depth != 1 {
		t.Fatalf("unexpected SessionTree: %+v", tree)
	}

	// Default plan includes sub-sessions; WithChildren=false transfers root only.
	planWith, err := a.Plan(agyEntry.Machine, agyEntry.Key, "codex", OptsDTO{Notify: true})
	if err != nil {
		t.Fatalf("Plan with children: %v", err)
	}
	if planWith.Graph == nil || len(planWith.Graph.Nodes) != 2 {
		t.Fatalf("expected 2-node PlanDTO.Graph, got %+v", planWith.Graph)
	}
	fVal := false
	planRootOnly, err := a.Plan(agyEntry.Machine, agyEntry.Key, "codex", OptsDTO{WithChildren: &fVal})
	if err != nil {
		t.Fatalf("Plan root-only: %v", err)
	}
	if planRootOnly.Graph != nil {
		t.Fatalf("expected nil PlanDTO.Graph for root-only plan, got %+v", planRootOnly.Graph)
	}

	// Re-plan with children, Apply, inspect DoneDTO.Graph, test ReleaseTree / RestoreTreeBlock, and Undo.
	if _, err := a.Plan(agyEntry.Machine, agyEntry.Key, "codex", OptsDTO{Notify: true}); err != nil {
		t.Fatalf("re-plan: %v", err)
	}
	done, err := a.Apply()
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if done.Graph == nil || len(done.Graph.Nodes) != 2 {
		t.Fatalf("expected 2-node DoneDTO.Graph, got %+v", done.Graph)
	}

	released, err := a.ReleaseTree(agyEntry.Machine, agyEntry.Key)
	if err != nil {
		t.Fatalf("ReleaseTree: %v", err)
	}
	if released < 1 {
		t.Fatalf("expected ReleaseTree to release >= 1 key, got %d", released)
	}
	restored, err := a.RestoreTreeBlock(agyEntry.Machine, agyEntry.Key)
	if err != nil {
		t.Fatalf("RestoreTreeBlock: %v", err)
	}
	if restored < 1 {
		t.Fatalf("expected RestoreTreeBlock to restore >= 1 key, got %d", restored)
	}

	if err := a.Undo(done.Journal, false); err != nil {
		t.Fatalf("Undo: %v", err)
	}
}

func TestGUIStoreTargetsCLIAppMoveAndTreeLinks(t *testing.T) {
	h := t.TempDir()
	testkit.Setenv(t, testkit.Env(h))
	if err := testkit.DemoHome(h); err != nil {
		t.Fatal(err)
	}
	a := NewApp(all.Registry(), WithoutSessionWatching())
	t.Cleanup(a.Shutdown)

	scan, err := a.Scan()
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	var agyEntry EntryDTO
	found := false
	for _, g := range scan.Groups {
		for _, e := range g.Entries {
			if e.Title == "Speed up the search index" && e.Agent == "antigravity" {
				agyEntry = e
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	if !found {
		t.Fatalf("agy entry not found in scan")
	}
	if agyEntry.Store != "antigravity-cli" || agyEntry.StoreLabel != "agy CLI" || len(agyEntry.Stores) < 2 || agyEntry.TreeID == "" {
		t.Fatalf("unexpected agyEntry store/tree fields: store=%q label=%q stores=%+v treeId=%q", agyEntry.Store, agyEntry.StoreLabel, agyEntry.Stores, agyEntry.TreeID)
	}

	targets, err := a.MoveTargets(agyEntry.Machine, agyEntry.Key)
	if err != nil {
		t.Fatalf("MoveTargets: %v", err)
	}
	seenStores := map[string]bool{}
	for _, tgt := range targets {
		if tgt.Store != "" {
			seenStores[tgt.Store] = true
		}
	}
	if !seenStores["antigravity-cli"] || !seenStores["antigravity"] {
		t.Fatalf("MoveTargets missing antigravity stores: %+v", targets)
	}

	tree, err := a.SessionTree(agyEntry.Machine, agyEntry.Key, true)
	if err != nil {
		t.Fatalf("SessionTree: %v", err)
	}
	if len(tree.Nodes) != 2 {
		t.Fatalf("expected 2 nodes in initial SessionTree, got %+v", tree.Nodes)
	}
	for _, n := range tree.Nodes {
		if n.Key == "" || n.ID == "" {
			t.Fatalf("TreeNodeDTO missing Key or ID: %+v", n)
		}
	}

	plan, err := a.Plan(agyEntry.Machine, agyEntry.Key, "antigravity", OptsDTO{
		TargetStore: "antigravity",
		Fork:        true,
		WithForks:   true,
		Notify:      true,
	})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	if plan.SourceStore != "antigravity-cli" || plan.SourceStoreLabel != "agy CLI" {
		t.Fatalf("unexpected plan source store: %q (%q)", plan.SourceStore, plan.SourceStoreLabel)
	}
	if plan.TargetStore != "antigravity" || plan.TargetStoreLabel != "Antigravity app" {
		t.Fatalf("unexpected plan target store: %q (%q)", plan.TargetStore, plan.TargetStoreLabel)
	}
	if len(plan.TargetStores) < 2 {
		t.Fatalf("expected >= 2 TargetStores on PlanDTO, got %+v", plan.TargetStores)
	}
	if plan.CanLaunch {
		t.Fatalf("expected PlanDTO.CanLaunch=false for desktop app store")
	}

	done, err := a.Apply()
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if done.Command != "" {
		t.Fatalf("expected empty DoneDTO.Command for desktop app store, got %q", done.Command)
	}
	if done.TargetStore != "antigravity" || done.TargetStoreLabel != "Antigravity app" {
		t.Fatalf("unexpected done target store: %q (%q)", done.TargetStore, done.TargetStoreLabel)
	}

	after, err := a.Scan()
	if err != nil {
		t.Fatalf("Scan after apply: %v", err)
	}
	var cliAfter, appAfter EntryDTO
	var haveCLI, haveApp bool
	for _, g := range after.Groups {
		for _, e := range g.Entries {
			if e.Agent != "antigravity" {
				continue
			}
			if e.Key == agyEntry.Key {
				cliAfter, haveCLI = e, true
			} else if e.Store == "antigravity" && e.StoreLabel == "Antigravity app" {
				appAfter, haveApp = e, true
			}
		}
	}
	if !haveCLI || !haveApp {
		t.Fatalf("missing CLI (%v) or desktop app (%v) antigravity entry after fork apply", haveCLI, haveApp)
	}
	if cliAfter.Forks < 1 || len(cliAfter.ForkDestinations) < 1 {
		t.Fatalf("expected ForkDestinations on parent entry, got forks=%d dests=%+v", cliAfter.Forks, cliAfter.ForkDestinations)
	}
	foundDest := false
	for _, fd := range cliAfter.ForkDestinations {
		if fd.Key == appAfter.Key && fd.Store == "antigravity" && fd.StoreLabel == "Antigravity app" {
			foundDest = true
			break
		}
	}
	if !foundDest {
		t.Fatalf("desktop app fork %q not found in ForkDestinations %+v", appAfter.Key, cliAfter.ForkDestinations)
	}
	if appAfter.TreeID == "" || appAfter.TreeID != cliAfter.TreeID {
		t.Fatalf("expected shared TreeID between CLI (%q) and app (%q)", cliAfter.TreeID, appAfter.TreeID)
	}
	if appAfter.ParentKey != cliAfter.Key || appAfter.ParentTitle != cliAfter.Title {
		t.Fatalf("expected app ParentKey=%q ParentTitle=%q, got %q / %q", cliAfter.Key, cliAfter.Title, appAfter.ParentKey, appAfter.ParentTitle)
	}

	if err := a.Undo(done.Journal, false); err != nil {
		t.Fatalf("Undo: %v", err)
	}
}

func TestGUITreeForkParentResolvesToActiveTargetAgentParent(t *testing.T) {
	h := t.TempDir()
	testkit.Setenv(t, testkit.Env(h))
	if err := testkit.DemoHome(h); err != nil {
		t.Fatal(err)
	}

	demoDir := filepath.Join(h, "git", "demo")
	forkID := "11111111-1111-4111-8111-111111111111"
	parentID := "0b6c6a8e-1d2f-4c3b-9a7e-5f4d3c2b1a01"
	projDir := filepath.Join(h, ".claude", "projects", claude.Slug(demoDir))
	forkJSONL := "" +
		`{"type":"derived-from","v":1,"sessionId":"` + forkID + `","sessions":[{"type":"claude_code_session","id":"` + parentID + `","via":"fork"}]}` + "\n" +
		`{"parentUuid":null,"isSidechain":false,"userType":"external","cwd":` + strconv.Quote(demoDir) + `,"sessionId":"` + forkID + `","version":"2.1.284","gitBranch":"main","type":"user","message":{"role":"user","content":"Branch question"},"uuid":"fu1","timestamp":"2026-10-01T10:05:00.000Z","entrypoint":"cli"}` + "\n" +
		`{"parentUuid":"fu1","isSidechain":false,"userType":"external","cwd":` + strconv.Quote(demoDir) + `,"sessionId":"` + forkID + `","version":"2.1.284","gitBranch":"main","type":"assistant","message":{"id":"fmsg_1","type":"message","role":"assistant","content":[{"type":"text","text":"Branch answer."}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":5,"output_tokens":5}},"uuid":"fa1","timestamp":"2026-10-01T10:05:02.000Z","entrypoint":"cli"}` + "\n" +
		`{"type":"custom-title","customTitle":"Find the codeword (fork)","sessionId":"` + forkID + `"}` + "\n"
	if err := os.WriteFile(filepath.Join(projDir, forkID+".jsonl"), []byte(forkJSONL), 0o600); err != nil {
		t.Fatal(err)
	}

	a := NewApp(all.Registry(), WithoutSessionWatching())
	t.Cleanup(a.Shutdown)

	// 1. Copy the Claude parent + native fork tree into agy CLI with Fork=true (cross-agent).
	initial, err := a.Scan()
	if err != nil {
		t.Fatalf("initial Scan: %v", err)
	}
	var claudeRoot EntryDTO
	found := false
	for _, g := range initial.Groups {
		for _, e := range g.Entries {
			if e.Agent == "claude" && e.Session == parentID {
				claudeRoot = e
				found = true
				break
			}
		}
		if found {
			break
		}
	}
	if !found || claudeRoot.Forks < 1 {
		t.Fatalf("expected Claude root with >= 1 fork, found=%v forks=%d", found, claudeRoot.Forks)
	}

	if _, err := a.Plan(claudeRoot.Machine, claudeRoot.Key, "antigravity", OptsDTO{
		TargetStore: "antigravity-cli",
		Fork:        true,
		WithForks:   true,
		Notify:      true,
	}); err != nil {
		t.Fatalf("Plan Claude->agyCLI: %v", err)
	}
	if _, err := a.Apply(); err != nil {
		t.Fatalf("Apply Claude->agyCLI: %v", err)
	}

	// 2. Real-move the agy CLI tree + fork to Antigravity app.
	mid, err := a.Scan()
	if err != nil {
		t.Fatalf("mid Scan: %v", err)
	}
	var cliRoot EntryDTO
	haveCLIRoot := false
	for _, g := range mid.Groups {
		for _, e := range g.Entries {
			if e.Agent == "antigravity" && e.Store == "antigravity-cli" && e.Title == "Find the codeword" {
				cliRoot = e
				haveCLIRoot = true
				break
			}
		}
		if haveCLIRoot {
			break
		}
	}
	if !haveCLIRoot {
		t.Fatalf("expected agy CLI root after Claude->agyCLI copy")
	}

	if _, err := a.Plan(cliRoot.Machine, cliRoot.Key, "antigravity", OptsDTO{
		TargetStore: "antigravity",
		Fork:        false,
		WithForks:   true,
		Notify:      true,
	}); err != nil {
		t.Fatalf("Plan agyCLI->app: %v", err)
	}
	if _, err := a.Apply(); err != nil {
		t.Fatalf("Apply agyCLI->app: %v", err)
	}

	// 3. Re-scan and confirm the active Antigravity app fork points to the active
	// Antigravity app root, NOT to Claude's fork or the moved-out agy CLI copy.
	after, err := a.Scan()
	if err != nil {
		t.Fatalf("after Scan: %v", err)
	}
	var appRoot, appFork EntryDTO
	var haveAppRoot, haveAppFork bool
	for _, g := range after.Groups {
		for _, e := range g.Entries {
			if e.Agent != "antigravity" || e.Store != "antigravity" {
				continue
			}
			switch e.Title {
			case "Find the codeword":
				appRoot, haveAppRoot = e, true
			case "Find the codeword (fork)":
				appFork, haveAppFork = e, true
			}
		}
	}
	if !haveAppRoot || !haveAppFork {
		t.Fatalf("missing Antigravity app entries: root=%v fork=%v", haveAppRoot, haveAppFork)
	}
	if appRoot.ParentKey != "" {
		t.Fatalf("active Antigravity app root unexpectedly has ParentKey=%q (title=%q)", appRoot.ParentKey, appRoot.ParentTitle)
	}
	if appFork.ParentKey != appRoot.Key || appFork.ParentMachine != appRoot.Machine || appFork.ParentTitle != appRoot.Title || appFork.ParentEdge != "fork" {
		t.Fatalf("Antigravity app fork Parent=(machine=%q key=%q title=%q edge=%q), want (%q %q %q %q)",
			appFork.ParentMachine, appFork.ParentKey, appFork.ParentTitle, appFork.ParentEdge,
			appRoot.Machine, appRoot.Key, appRoot.Title, "fork")
	}
	if appRoot.Forks != 1 || len(appRoot.ForkDestinations) != 1 || appRoot.ForkDestinations[0].Key != appFork.Key {
		t.Fatalf("expected active Antigravity app root to have 1 active ForkDestination (%q), got forks=%d dests=%+v", appFork.Key, appRoot.Forks, appRoot.ForkDestinations)
	}
}
