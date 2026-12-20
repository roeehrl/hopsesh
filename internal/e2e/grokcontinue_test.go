package e2e

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/agents/claude"
	"github.com/roeehrl/hopsesh/agents/codex"
	"github.com/roeehrl/hopsesh/agents/grok"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/testkit/fakeagy"
	"github.com/roeehrl/hopsesh/internal/testkit/fakegrok"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func grokOnly(t *testing.T, l location, m *grok.Module) agent.Summary {
	t.Helper()
	all := grokSessions(t, l, m)
	if len(all) != 1 {
		t.Fatalf("expected 1 Grok Build session at %s, got %+v", l.m.Name, all)
	}
	for _, s := range all {
		return s
	}
	return agent.Summary{}
}

func TestContinueClaudeCodexAntigravityIntoGrokBuildAndBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX path assumptions in this test")
	}
	ctx := context.Background()

	t.Run("claude->grok->claude and undo", func(t *testing.T) {
		root := t.TempDir()
		box, here := newLocation(t, "box", root), newLocation(t, "here", root)
		seed(t, box)
		cl, gk := claude.New(), grok.New()
		state := t.TempDir()
		env := move.Env{StateDir: state}

		src := list(t, box)[sid]
		in := move.Input{
			Source:  move.Side{Machine: box.m, Module: cl, Install: box.in},
			Session: src,
			Target:  move.Side{Machine: here.m, Module: gk, Install: grokInstall(here)},
		}
		p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo})
		if err != nil || len(p.Blockers) > 0 {
			t.Fatalf("Build claude->grok: %v %v", err, p.Blockers)
		}
		if p.Kind != move.KindContinue || p.Continue.Relation != move.RelationNew {
			t.Fatalf("unexpected plan kind/relation: %s / %s", p.Kind, p.Continue.Relation)
		}
		res, err := move.Apply(ctx, p, in, env)
		if err != nil {
			t.Fatalf("Apply claude->grok: %v", err)
		}
		gs := grokOnly(t, here, gk)
		if err := fakegrok.ValidateSession(grokSessionDir(here, string(gs.Key.Session))); err != nil {
			t.Fatalf("written Grok Build session invalid: %v", err)
		}
		h, _ := here.m.For(ctx, gk.Spec(), grokInstall(here), nil)
		prev, err := gk.Preview(ctx, h, grokInstall(here), gs, 10)
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range prev.Items {
			if strings.Contains(it.Text, "<user_query>") {
				t.Fatalf("preview leaked <user_query>: %q", it.Text)
			}
		}
		seg := readAll(t, here, gk, grokInstall(here), gs)
		if !mentions(seg, "PLUM-7") || !mentions(seg, "moved from Claude Code") {
			t.Fatalf("continued Grok Build session missing history or briefing")
		}
		lin, err := lineage.Read(host.LocalFS(), gs.Path)
		if err != nil || lin == nil || len(lin.ActiveHops()) != 1 {
			t.Fatalf("expected lineage hop beside anchor: %v %+v", err, lin)
		}

		// Undo removes the unused Grok Build session.
		j, err := journal.Load(state, res.Journal)
		if err != nil {
			t.Fatal(err)
		}
		if err := j.Undo(ctx, grokReach(gk, here), false); err != nil {
			t.Fatalf("Undo claude->grok: %v", err)
		}
		if len(grokSessions(t, here, gk)) != 0 {
			t.Fatalf("expected 0 Grok Build sessions after Undo")
		}
	})

	t.Run("grok->codex and grok->antigravity", func(t *testing.T) {
		root := t.TempDir()
		box, here := newLocation(t, "box", root), newLocation(t, "here", root)
		now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
		if err := fakegrok.Seed(grokInstall(box).Root("grok"), grokMainID, fakegrok.SeedOptions{
			Title: "Grok out", CWD: box.repo, CreatedAt: now, UpdatedAt: now.Add(time.Minute),
		}, fakegrok.Turn{
			User:      "Check the parser",
			Assistant: "Found GROK-OUT-TOK in parser.go",
			Thinking:  "Inspecting parser tokens",
			Time:      now,
		}); err != nil {
			t.Fatal(err)
		}
		gk, cx, ag := grok.New(), codex.New(), antigravity.New()
		src := grokOnly(t, box, gk)
		state := t.TempDir()

		// Grok -> Codex.
		cxIn := agent.Install{
			Agent: "codex", Version: "0.153.2", MainRoot: "home", Present: true,
			Roots: map[string]string{"home": root + "/here/.codex"},
		}
		_ = os.MkdirAll(cxIn.Root("home")+"/sessions", 0o700)
		inCX := move.Input{
			Source:  move.Side{Machine: box.m, Module: gk, Install: grokInstall(box)},
			Session: src,
			Target:  move.Side{Machine: here.m, Module: cx, Install: cxIn},
		}
		pCX, err := move.Build(ctx, inCX, move.Options{TargetDir: here.repo})
		if err != nil || len(pCX.Blockers) > 0 {
			t.Fatalf("Build grok->codex: %v %v", err, pCX.Blockers)
		}
		if _, err := move.Apply(ctx, pCX, inCX, move.Env{StateDir: state}); err != nil {
			t.Fatalf("Apply grok->codex: %v", err)
		}
		cxList := listAgent(t, here, cx, cxIn)
		if len(cxList) != 1 || !mentions(readAll(t, here, cx, cxIn, cxList[0]), "GROK-OUT-TOK") {
			t.Fatalf("expected GROK-OUT-TOK in Codex target: %+v", cxList)
		}

		// Grok -> Antigravity.
		inAG := move.Input{
			Source:  move.Side{Machine: box.m, Module: gk, Install: grokInstall(box)},
			Session: src,
			Target:  move.Side{Machine: here.m, Module: ag, Install: agyInstall(here)},
		}
		pAG, err := move.Build(ctx, inAG, move.Options{TargetDir: here.repo})
		if err != nil || len(pAG.Blockers) > 0 {
			t.Fatalf("Build grok->antigravity: %v %v", err, pAG.Blockers)
		}
		if _, err := move.Apply(ctx, pAG, inAG, move.Env{StateDir: state}); err != nil {
			t.Fatalf("Apply grok->antigravity: %v", err)
		}
		agSum := agyOnly(t, here, ag)
		if code, out := agyResume(t, here, string(agSum.Key.Session), nil); code != 0 {
			t.Fatalf("agy -r failed: %d %s", code, out)
		}
		if !mentions(readAll(t, here, ag, agyInstall(here), agSum), "GROK-OUT-TOK") {
			t.Fatal("expected GROK-OUT-TOK in Antigravity target")
		}
		_ = fakeagy.Version
	})
}
