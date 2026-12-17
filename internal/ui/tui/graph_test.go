package tui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/exp/teatest/v2"
)

func waitPlanReady(t *testing.T, s *screen, want string) {
	t.Helper()
	var last string
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		s.mu.Lock()
		last = s.em.String()
		s.mu.Unlock()
		if strings.Contains(last, want) && strings.Contains(last, "y/enter: go") && !strings.Contains(last, "updating the plan") {
			return
		}
	}
	t.Fatalf("%q (ready) never appeared; the screen:\n%s", want, last)
}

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
	waitPlanReady(t, scr, "Continue in Claude Code")
	waitPlanReady(t, scr, "tree  2 node(s)")
	waitPlanReady(t, scr, "[C] include sub-sessions")

	// Toggle C off (root-only), then back on, then toggle F and L cleanly.
	tm.Type("C")
	waitPlanReady(t, scr, "root only (sub-sessions excluded)")
	tm.Type("C")
	waitPlanReady(t, scr, "tree  2 node(s)")
	tm.Type("F")
	waitPlanReady(t, scr, "[F] user forks on")
	tm.Type("L")
	waitPlanReady(t, scr, "[L] skip live on")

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
