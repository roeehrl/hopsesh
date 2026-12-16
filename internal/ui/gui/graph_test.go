package gui

import (
	"testing"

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
