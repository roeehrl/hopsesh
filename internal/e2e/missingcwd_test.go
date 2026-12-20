package e2e

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/agents/claude"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/testkit/fakeagy"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

const (
	gcRoot  = "c0c0c0c0-0000-4000-8000-000000000001"
	gcKept  = "c0c0c0c0-0000-4000-8000-000000000002" // a subagent that ran in the repository
	gcGone  = "c0c0c0c0-0000-4000-8000-000000000003" // a subagent whose worktree was removed
	gcGone2 = "c0c0c0c0-0000-4000-8000-000000000004" // the removed one's own subagent
)

// missingCWDWorld is one machine with an Antigravity conversation whose finished subagent
// ran in a worktree that was removed afterwards, as in a real tree of 139 subagents where
// 32 pointed at deleted worktrees and the transfer into Claude Code stopped halfway.
func missingCWDWorld(t *testing.T) (location, string, move.Input) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the paths here are POSIX")
	}
	here := newLocation(t, "here", t.TempDir())
	gone := filepath.Join(here.repo, ".claude", "worktrees", "agent-ab62f52dfc77aa680")
	if err := os.MkdirAll(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fakeagy.Write(agyInstall(here).Root("gemini"),
		fakeagy.Conversation{ID: gcRoot, Dir: here.repo, Branch: "main", Annotation: "InAction", Turns: []fakeagy.Turn{
			{Prompt: "Coordinate the work", Reply: "Delegating."},
		}},
		fakeagy.Conversation{ID: gcKept, Dir: here.repo, Parent: gcRoot, Nesting: 1, Turns: []fakeagy.Turn{{Prompt: "Run the tests", Reply: "All pass."}}},
		fakeagy.Conversation{ID: gcGone, Dir: gone, Parent: gcRoot, Nesting: 1, Turns: []fakeagy.Turn{{Prompt: "Refactor in a worktree", Reply: "Done in GONE-WT."}}},
		fakeagy.Conversation{ID: gcGone2, Dir: gone, Parent: gcGone, Nesting: 2, Turns: []fakeagy.Turn{{Prompt: "Check the refactor", Reply: "Looks right."}}},
	); err != nil {
		t.Fatal(err)
	}
	// The worktree goes away after its subagent finished.
	if err := os.RemoveAll(filepath.Join(here.repo, ".claude")); err != nil {
		t.Fatal(err)
	}
	ag := antigravity.New()
	src, ok := agySessions(t, here, ag)[gcRoot]
	if !ok {
		t.Fatal("the root conversation is not listed")
	}
	in := move.Input{Source: move.Side{Machine: here.m, Module: ag, Install: agyInstall(here)}, Session: src,
		Target: move.Side{Machine: here.m, Module: claude.New(), Install: here.in}}
	return here, gone, in
}

// claudeSubagents are the subagent transcripts Claude Code has under a root session.
func claudeSubagents(t *testing.T, l location, root agent.SessionID) []string {
	t.Helper()
	got, _ := filepath.Glob(filepath.Join(l.in.Root("home"), "projects", "*", string(root), "subagents", "agent-*.jsonl"))
	var out []string
	for _, f := range got {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, string(b))
	}
	return out
}

func graphNode(p *move.Plan, sid string) *move.GraphNodePlan {
	for i := range p.Graph.Nodes {
		if string(p.Graph.Nodes[i].SourceID) == sid {
			return &p.Graph.Nodes[i]
		}
	}
	return nil
}

// The plan finds the finished subagent whose working directory is gone and leaves it out
// (and its own subagent with it), naming it and the folder, so the transfer never meets
// it while writing.
func TestPullSkipsFinishedSubagentWithMissingCWD(t *testing.T) {
	here, gone, in := missingCWDWorld(t)
	ctx := context.Background()
	p, err := move.Build(ctx, in, move.Options{WithForks: true, Conflict: move.ConflictKeepBoth})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Blockers) > 0 {
		t.Fatalf("blockers: %v", p.Blockers)
	}
	if p.Graph == nil {
		t.Fatal("no session tree in the plan")
	}
	warned := false
	for _, w := range p.Warnings {
		if strings.Contains(w, gcGone) && strings.Contains(w, gone) && strings.Contains(w, "--include-missing-cwd") {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("no warning names %s and %s: %v", gcGone, gone, p.Warnings)
	}
	if n := graphNode(p, gcGone); n == nil || !n.Skipped || !strings.Contains(n.SkipReason, gone) {
		t.Fatalf("the subagent in the removed worktree is not skipped: %+v", n)
	}
	if n := graphNode(p, gcGone2); n == nil || !n.Skipped {
		t.Fatalf("the removed subagent's own subagent is not skipped: %+v", n)
	}
	if n := graphNode(p, gcKept); n == nil || n.Skipped {
		t.Fatalf("the subagent in the repository is skipped: %+v", n)
	}

	res, err := move.Apply(ctx, p, in, move.Env{StateDir: t.TempDir()})
	if err != nil {
		t.Fatalf("the pull failed: %v", err)
	}
	left := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "left out 1 finished subagent") {
			left = true
		}
	}
	if !left {
		t.Errorf("the pull does not say what it left out: %v", res.Warnings)
	}
	subs := claudeSubagents(t, here, p.Placement.Key.Session)
	if len(subs) != 1 || !strings.Contains(subs[0], "All pass.") {
		t.Fatalf("subagents written: %d %v", len(subs), subs)
	}
}

// --include-missing-cwd brings it anyway, working in the root session's folder.
func TestPullIncludesMissingCWDOnRequest(t *testing.T) {
	here, gone, in := missingCWDWorld(t)
	ctx := context.Background()
	p, err := move.Build(ctx, in, move.Options{WithForks: true, Conflict: move.ConflictKeepBoth, IncludeMissingCWD: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Blockers) > 0 {
		t.Fatalf("blockers: %v", p.Blockers)
	}
	for _, sid := range []string{gcGone, gcGone2} {
		n := graphNode(p, sid)
		if n == nil || n.Skipped || n.TargetCWD != p.Target.CWD {
			t.Fatalf("%s is not brought into %s: %+v", sid, p.Target.CWD, n)
		}
	}
	if !strings.Contains(strings.Join(p.Warnings, "\n"), gone+", which no longer exists; mapped onto "+p.Target.CWD) {
		t.Errorf("no warning says where it goes: %v", p.Warnings)
	}
	if _, err := move.Apply(ctx, p, in, move.Env{StateDir: t.TempDir()}); err != nil {
		t.Fatalf("the pull failed: %v", err)
	}
	subs := claudeSubagents(t, here, p.Placement.Key.Session)
	all := strings.Join(subs, "\n")
	if len(subs) != 3 || !strings.Contains(all, "GONE-WT") || !strings.Contains(all, "Looks right.") {
		t.Fatalf("subagents written: %d", len(subs))
	}
	if strings.Contains(all, jsonText(gone)) {
		t.Errorf("a subagent still names the removed worktree as its folder")
	}
}

// A root session whose own folder is gone is a blocker in the plan, not an error while
// writing; --to chooses another folder.
func TestPlanBlocksRootWithMissingCWD(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the paths here are POSIX")
	}
	here := newLocation(t, "here", t.TempDir())
	gone := filepath.Join(here.repo, ".claude", "worktrees", "agent-root")
	if err := os.MkdirAll(gone, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := fakeagy.Write(agyInstall(here).Root("gemini"),
		fakeagy.Conversation{ID: gcRoot, Dir: gone, Branch: "main", Annotation: "Gone", Turns: []fakeagy.Turn{{Prompt: "Hi", Reply: "Hello."}}},
	); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(gone); err != nil {
		t.Fatal(err)
	}
	ag := antigravity.New()
	src := agySessions(t, here, ag)[gcRoot]
	in := move.Input{Source: move.Side{Machine: here.m, Module: ag, Install: agyInstall(here)}, Session: src,
		Target: move.Side{Machine: here.m, Module: claude.New(), Install: here.in}}
	ctx := context.Background()
	p, err := move.Build(ctx, in, move.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(p.Blockers, "\n"), gone+" no longer exists") {
		t.Fatalf("no blocker for the missing folder: %v", p.Blockers)
	}
	p, err = move.Build(ctx, in, move.Options{TargetDir: here.repo})
	if err != nil || len(p.Blockers) > 0 {
		t.Fatalf("--to does not clear it: %v %v", err, p.Blockers)
	}
}
