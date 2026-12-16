package tui

import (
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/exp/teatest/v2"
)

func TestBrowseTreeViewAndPlanToggles(t *testing.T) {
	tm := teatest.NewTestModel(t, newModel(t), teatest.WithInitialTermSize(140, 45))
	scr := watch(t, tm, 140, 45)
	scr.waitFor(t, "Find the codeword")

	// Filter to the Codex demo session with a subagent thread, inspect its tree (t), then plan -> Claude Code.
	tm.Type("/")
	tm.Type("What is the codeword")
	tm.Send(tea.KeyPressMsg{Code: tea.KeyEnter})
	scr.waitFor(t, "sub-sessions: 1")

	tm.Type("t")
	scr.waitFor(t, "[subagent]")
	tm.Send(tea.KeyPressMsg{Code: tea.KeyEsc})
	scr.waitFor(t, "sub-sessions: 1")

	// Continue in another agent (Claude Code) and verify 2-node tree + C/F/L toggles.
	tm.Type("i")
	scr.waitFor(t, "Continue in Claude Code")
	scr.waitFor(t, "tree  2 node(s)")
	scr.waitFor(t, "[C] include sub-sessions")

	// Toggle C off (root-only), then back on, then toggle F and L cleanly.
	tm.Type("C")
	scr.waitFor(t, "root only (sub-sessions excluded)")
	tm.Type("C")
	scr.waitFor(t, "tree  2 node(s)")
	tm.Type("F")
	scr.waitFor(t, "[F] user forks on")
	tm.Type("L")
	scr.waitFor(t, "[L] skip live on")

	tm.Type("y")
	scr.waitFor(t, "is prepared for Claude Code")
	scr.waitFor(t, "tree: 2 node(s) written")

	tm.Type("q")
	fm := tm.FinalModel(t, teatest.WithFinalTimeout(10*time.Second)).(*model)
	if fm.result == nil || fm.result.Graph == nil || len(fm.result.Graph.Nodes) != 2 {
		t.Fatalf("expected 2-node GraphResult, got result=%+v err=%v", fm.result, fm.err)
	}
	if fm.inv != nil {
		fm.inv.Close()
	}
}
