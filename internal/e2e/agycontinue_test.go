package e2e

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/agents/claude"
	"github.com/roeehrl/hopsesh/agents/codex"
	"github.com/roeehrl/hopsesh/agents/opencode"
	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/testkit/fakeagy"
	"github.com/roeehrl/hopsesh/internal/testkit/fakecloud"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// Sessions continue between Claude Code, Codex or OpenCode and Antigravity: hopsesh
// writes a new conversation in agy's store (decision D4), text only, which the stand-in
// agy 1.5.30 opens; and reads agy's conversations, their tool steps and subagents, for
// the other agents. hopsesh does not add to an Antigravity conversation, so a return to
// one continued there before starts a new conversation.

var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// agyOnly is the one Antigravity conversation at a location.
func agyOnly(t *testing.T, l location, m *antigravity.Module) agent.Summary {
	t.Helper()
	all := agySessions(t, l, m)
	if len(all) != 1 {
		t.Fatalf("Antigravity conversations at %s: %+v", l.m.Name, all)
	}
	for _, s := range all {
		return s
	}
	return agent.Summary{}
}

// agyTurn continues a conversation as a prompt and its reply in agy do: two steps.
func agyTurn(t *testing.T, l location, sid, prompt, reply string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+agyDB(l, sid)+"?_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	now := time.Now()
	ts := new(pb.Builder).Varint(1, uint64(now.Unix()))
	for _, s := range []struct {
		typ  int
		src  uint64
		body *pb.Builder
		f    int
	}{
		{pb.StepUserInput, 4, new(pb.Builder).String(2, prompt).Message(3, new(pb.Builder).String(1, prompt)), 19},
		{pb.StepPlannerResponse, 2, new(pb.Builder).String(1, reply).String(8, reply), 20},
	} {
		m := new(pb.Builder).Message(1, ts).Varint(3, s.src)
		p := new(pb.Builder).Varint(1, uint64(s.typ)).Varint(4, 3).Message(5, m)
		if s.f == 19 {
			p.Message(19, s.body)
		} else {
			p.Message(20, s.body)
		}
		if _, err := db.Exec(`INSERT INTO steps (idx, step_type, status, has_subtrajectory, metadata, step_payload, step_format)
			VALUES ((SELECT coalesce(max(idx), -1) + 1 FROM steps), ?, 3, 0, ?, ?, 0)`, s.typ, m.Encode(), p.Encode()); err != nil {
			t.Fatal(err)
		}
	}
}

// checkSteps checks a written conversation's steps as agy reads them: each decodes by the
// schema, and is a prompt or a reply.
func checkSteps(t *testing.T, l location, sid string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+agyDB(l, sid)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query(`SELECT step_type, step_payload FROM steps ORDER BY idx`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var typ int
		var b []byte
		if err := rows.Scan(&typ, &b); err != nil {
			t.Fatal(err)
		}
		if err := pb.Check(b, pb.StepMessage); err != nil || typ != pb.StepUserInput && typ != pb.StepPlannerResponse {
			t.Errorf("step %d: %v", typ, err)
		}
	}
}

// A Claude Code session continues in Antigravity and comes back: a new conversation in
// agy's store under a UUID hopsesh chose, in this machine's folder with the session's
// title, which the stand-in agy opens; it reads as the conversation (its tool calls as
// text) with hopsesh's briefing and this machine's paths; a secret is redacted when
// asked; agy's new work comes back to the Claude session as an addition.
func TestContinueClaudeInAntigravityAndBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in's presence lock is POSIX")
	}
	root := t.TempDir()
	box, here := newLocation(t, "box", root), newLocation(t, "here", root)
	seed(t, box)
	key := "sk-ant-" + strings.Repeat("y", 30) // a made-up value in a key's format
	src := list(t, box)[sid]
	appendTurn(t, src.Path, "Use the key "+key+" for the API.")
	ag, cl := antigravity.New(), claude.New()
	hereAG := agyInstall(here)
	ctx := context.Background()
	env := move.Env{StateDir: t.TempDir()}

	src = list(t, box)[sid]
	in := move.Input{Source: move.Side{Machine: box.m, Module: cl, Install: box.in}, Session: src,
		Target: move.Side{Machine: here.m, Module: ag, Install: hereAG}}
	p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo, Redact: true})
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != move.KindContinue || p.Continue.Relation != move.RelationNew || len(p.Blockers) > 0 || !uuidRE.MatchString(string(p.Placement.Key.Session)) {
		t.Fatalf("plan: %s %s %v %s", p.Kind, p.Continue.Relation, p.Blockers, p.Placement.Key.Session)
	}
	res, err := move.Apply(ctx, p, in, env)
	if err != nil {
		t.Fatal(err)
	}
	s := agyOnly(t, here, ag)
	if s.Key.Session != p.Placement.Key.Session || s.CWD != here.repo || s.Title != src.Title {
		t.Fatalf("the Antigravity conversation: %+v (title %q)", s, src.Title)
	}
	if !strings.Contains(res.Command, " -r "+string(s.Key.Session)) {
		t.Fatalf("resume: %s", res.Command)
	}
	if code, out := agyResume(t, here, string(s.Key.Session), nil); code != 0 {
		t.Fatalf("agy -r: %d %s", code, out)
	}
	checkSteps(t, here, string(s.Key.Session))
	seg := readAll(t, here, ag, hereAG, s)
	if !mentions(seg, "PLUM-7") || !mentions(seg, "moved from Claude Code") || !mentions(seg, "[prior agent · Claude Code") || mentions(seg, box.repo) {
		t.Fatalf("the conversation lacks the history, its tools as text or the briefing, or names the other machine's folder: %+v", seg.Nodes)
	}
	for _, n := range seg.Nodes {
		if n.Kind != ir.KindMessage {
			t.Errorf("a %s node in a text-only conversation", n.Kind)
		}
	}
	if b, _ := os.ReadFile(agyDB(here, string(s.Key.Session))); strings.Contains(string(b), key) || !strings.Contains(string(b), "[REDACTED:anthropic-api-key]") {
		t.Fatal("the key was not redacted")
	}
	lin, err := lineage.Read(host.LocalFS(), s.Path)
	if err != nil || lin == nil || len(lin.ActiveHops()) != 1 {
		t.Fatalf("lineage beside the anchor: %v %v", lin, err)
	}

	// agy works on; back to Claude Code on box: only the new work is added.
	agyTurn(t, here, string(s.Key.Session), "Now also check the second file.", "The second codeword is FIG-3.")
	s = agyOnly(t, here, ag)
	lin, _ = lineage.Read(host.LocalFS(), s.Path)
	before, _ := os.ReadFile(src.Path)
	backIn := move.Input{Source: move.Side{Machine: here.m, Module: ag, Install: hereAG}, Session: s, Lineage: lin,
		Target: move.Side{Machine: box.m, Module: cl, Install: box.in}, Copies: []move.Copy{{Summary: list(t, box)[sid]}}}
	back, err := move.Build(ctx, backIn, move.Options{TargetDir: box.repo})
	if err != nil {
		t.Fatal(err)
	}
	if back.Continue.Relation != move.RelationAppend || len(back.Blockers) > 0 {
		t.Fatalf("return leg: %s %v %s", back.Continue.Relation, back.Blockers, back.Conflict)
	}
	if _, err := move.Apply(ctx, back, backIn, env); err != nil {
		t.Fatal(err)
	}
	home := list(t, box)[sid]
	now, _ := os.ReadFile(home.Path)
	if !strings.HasPrefix(string(now), string(before)) || len(now) == len(before) {
		t.Fatal("the original Claude transcript must stay byte for byte; only new records are added")
	}
	homeSeg := readAll(t, box, cl, box.in, home)
	if !mentions(homeSeg, "FIG-3") || !mentions(homeSeg, "Now also check the second file.") || mentions(homeSeg, "not by Antigravity") || mentions(homeSeg, "moved from Claude Code") {
		t.Fatal("the Antigravity work must come back, without hopsesh's notices from the first leg")
	}
}

// Undo of a continuation into Antigravity removes the conversation it wrote, while it is
// unused; once agy worked on it, an unforced undo refuses and leaves it.
func TestUndoContinueIntoAntigravity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in's presence lock is POSIX")
	}
	root := t.TempDir()
	box, here := newLocation(t, "box", root), newLocation(t, "here", root)
	seed(t, box)
	ag := antigravity.New()
	ctx := context.Background()
	state := t.TempDir()
	in := move.Input{Source: move.Side{Machine: box.m, Module: claude.New(), Install: box.in}, Session: list(t, box)[sid],
		Target: move.Side{Machine: here.m, Module: ag, Install: agyInstall(here)}}
	reach := agyReach(ag, here)
	for _, used := range []bool{false, true} {
		p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo})
		if err != nil || len(p.Blockers) > 0 {
			t.Fatalf("plan: %v %v", err, p.Blockers)
		}
		res, err := move.Apply(ctx, p, in, move.Env{StateDir: state})
		if err != nil {
			t.Fatal(err)
		}
		made := string(p.Placement.Key.Session)
		j, err := journal.Load(state, res.Journal)
		if err != nil {
			t.Fatal(err)
		}
		v := vendorEntries(j)
		hasRoot := false
		for _, entry := range v {
			if !entry.Created || entry.Stamp == "" {
				t.Fatalf("the written conversation in the journal: %+v", v)
			}
			if string(entry.Key.Session) == made {
				hasRoot = true
			}
		}
		if len(v) == 0 || !hasRoot {
			t.Fatalf("the written conversation in the journal: %+v", v)
		}
		if used {
			agyTurn(t, here, made, "Keep going.", "Done.")
			if err := j.Undo(ctx, reach, false); !errors.Is(err, journal.ErrChanged) {
				t.Fatalf("undo over later work: %v", err)
			}
			if _, err := os.Stat(agyDB(here, made)); err != nil {
				t.Fatal("an unforced undo removed a used conversation")
			}
			if err := j.Undo(ctx, reach, true); err != nil {
				t.Fatal(err)
			}
		} else if err := j.Undo(ctx, reach, false); err != nil {
			t.Fatal(err)
		}
		listed := agySessions(t, here, ag)
		for _, entry := range v {
			sid := string(entry.Key.Session)
			if _, err := os.Stat(agyDB(here, sid)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("undo left the conversation %s (used %v)", sid, used)
			}
			if _, ok := listed[agent.SessionID(sid)]; ok {
				t.Fatalf("undo left the conversation %s listed (used %v)", sid, used)
			}
		}
	}
}

// A Codex thread and an OpenCode session continue in Antigravity.
func TestContinueCodexAndOpenCodeInAntigravity(t *testing.T) {
	_, box, here := ocWorld(t)
	boxCX := seedCodex(t, box)
	seedOpenCode(t, box)
	ag := antigravity.New()
	hereAG := agyInstall(here)
	ctx := context.Background()
	oc := opencode.New()
	var ocSrc agent.Summary
	for _, s := range ocSessions(t, box, oc) {
		ocSrc = s
	}
	var cxSrc agent.Summary
	for _, x := range listAgent(t, box, codex.New(), boxCX) {
		if x.Key.Session == codexThread {
			cxSrc = x
		}
	}
	for _, c := range []struct {
		from string
		src  move.Side
		s    agent.Summary
	}{
		{"Codex", move.Side{Machine: box.m, Module: codex.New(), Install: boxCX}, cxSrc},
		{"OpenCode", move.Side{Machine: box.m, Module: oc, Install: ocInstall(box)}, ocSrc},
	} {
		in := move.Input{Source: c.src, Session: c.s, Target: move.Side{Machine: here.m, Module: ag, Install: hereAG}}
		p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo})
		if err != nil || len(p.Blockers) > 0 || p.Continue.Relation != move.RelationNew {
			t.Fatalf("%s: plan: %v %v", c.from, err, p.Blockers)
		}
		res, err := move.Apply(ctx, p, in, move.Env{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("%s: %v", c.from, err)
		}
		s, ok := agySessions(t, here, ag)[p.Placement.Key.Session]
		if !ok || s.CWD != here.repo || !strings.Contains(res.Command, " -r "+string(s.Key.Session)) {
			t.Fatalf("%s: %+v %s", c.from, s, res.Command)
		}
		if code, out := agyResume(t, here, string(s.Key.Session), nil); code != 0 {
			t.Fatalf("%s: agy -r: %d %s", c.from, code, out)
		}
		checkSteps(t, here, string(s.Key.Session))
		if seg := readAll(t, here, ag, hereAG, s); !mentions(seg, "moved from "+c.from) || mentions(seg, box.repo) || len(seg.Nodes) < 4 {
			t.Fatalf("%s: the conversation: %+v", c.from, seg.Nodes)
		}
	}
}

// An Antigravity conversation continues in Claude Code, Codex and OpenCode: its prompts,
// replies, tool calls with their results, and its subagent's answer.
func TestContinueAntigravityInOthers(t *testing.T) {
	_, box, here := ocWorld(t)
	gemini := agyInstall(box).Root("gemini")
	if err := fakeagy.Write(gemini,
		fakeagy.Conversation{ID: agyConv, Dir: box.repo, Branch: "main", Annotation: "Build fix", Turns: []fakeagy.Turn{
			{Prompt: "Fix the build", Reply: "Reading it.", Tools: []string{"read_file"}, Output: "package main // KIWI-5"},
			{Prompt: "Add a test", Reply: "Added one.", Tools: []string{"edit_file"}},
		}},
		fakeagy.Conversation{ID: agyChild, Dir: box.repo, Parent: agyConv, Nesting: 1, Turns: []fakeagy.Turn{{Prompt: "Run the tests", Reply: "All pass."}}},
	); err != nil {
		t.Fatal(err)
	}
	ag := antigravity.New()
	ctx := context.Background()
	src := agySessions(t, box, ag)[agyConv]
	hereOC := ocInstall(here)
	os.MkdirAll(hereOC.Root("data"), 0o700)
	for _, c := range []struct {
		name string
		tgt  move.Side
	}{
		{"Claude Code", move.Side{Machine: here.m, Module: claude.New(), Install: here.in}},
		{"Codex", move.Side{Machine: here.m, Module: codex.New(), Install: codexInstall(here)}},
		{"OpenCode", move.Side{Machine: here.m, Module: opencode.New(), Install: hereOC}},
	} {
		in := move.Input{Source: move.Side{Machine: box.m, Module: ag, Install: agyInstall(box)}, Session: src, Target: c.tgt}
		p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo})
		if err != nil || len(p.Blockers) > 0 || p.Kind != move.KindContinue {
			t.Fatalf("%s: plan: %v %v", c.name, err, p.Blockers)
		}
		if _, err := move.Apply(ctx, p, in, move.Env{StateDir: t.TempDir()}); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var got agent.Summary
		for _, s := range listAgent(t, here, c.tgt.Module, c.tgt.Install) {
			if s.Key.Session == p.Placement.Key.Session {
				got = s
			}
		}
		if got.Path == "" {
			t.Fatalf("%s: not listed", c.name)
		}
		seg := readAll(t, here, c.tgt.Module, c.tgt.Install, got)
		if !mentions(seg, "Fix the build") || !mentions(seg, "Added one.") || !mentions(seg, "moved from Antigravity") || !mentions(seg, "KIWI-5") {
			t.Fatalf("%s: the conversation: %+v", c.name, seg.Nodes)
		}
		if mentions(seg, "Thinking it over.") {
			t.Errorf("%s: Antigravity's reasoning went to another agent", c.name)
		}
	}
}

// An Antigravity conversation of the demo home is handed off to Claude Code cloud through
// the IR, as a Claude Code session is.
func TestHandoffFromAntigravity(t *testing.T) {
	w := newHandoffWorld(t)
	a := w.app()
	ctx := context.Background()
	opt := a.HandoffDefaults("claude-cloud")
	inv := a.Scan(ctx, app.ScanOptions{})
	defer inv.Close()
	e, err := inv.Find(app.ParseRef("antigravity/" + fakeagy.DemoMain))
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.PlanHandoff(ctx, inv, e, "claude-cloud", opt)
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != move.KindHandoff || len(p.Blockers) > 0 {
		t.Fatalf("plan: %v", p.Blockers)
	}
	if hp := p.Handoff; !strings.Contains(hp.Brief, "Antigravity") || !strings.Contains(hp.Brief, "Speed up the search index") {
		t.Fatalf("brief:\n%s", hp.Brief)
	}
	res, err := a.Apply(ctx, p, move.Input{}, nil)
	if err != nil {
		t.Fatalf("apply: %v %+v", err, res.Handoff)
	}
	s, err := fakecloud.Open(w.store).Get(res.Handoff.Session)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(s.Messages[0].Text, "[hopsesh] ") || !strings.Contains(s.Messages[0].Text, "Antigravity") {
		t.Fatalf("the cloud session: %+v", s.Messages)
	}
	if g, _ := lineage.Read(host.LocalFS(), e.Session.Path); g == nil {
		t.Error("no lineage beside the conversation")
	}
}

func TestContinueClaudeInAntigravityDesktopApp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in's presence lock is POSIX")
	}
	root := t.TempDir()
	box, here := newLocation(t, "box", root), newLocation(t, "here", root)
	seed(t, box)
	src := list(t, box)[sid]
	ag, cl := antigravity.New(), claude.New()
	hereAG := agyInstall(here)
	ctx := context.Background()
	env := move.Env{StateDir: t.TempDir()}

	in := move.Input{
		Source:  move.Side{Machine: box.m, Module: cl, Install: box.in},
		Session: src,
		Target:  move.Side{Machine: here.m, Module: ag, Install: hereAG},
	}
	p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo, TargetStore: "antigravity"})
	if err != nil || len(p.Blockers) > 0 {
		t.Fatalf("plan: %v %v", err, p.Blockers)
	}
	if len(p.Resume.Argv) != 0 {
		t.Fatalf("expected empty Resume.Argv for desktop app store, got %v", p.Resume.Argv)
	}
	if len(p.Warnings) == 0 {
		t.Fatal("expected landing warning for desktop app store")
	}
	res, err := move.Apply(ctx, p, in, env)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if res.Command != "" {
		t.Fatalf("expected empty Command for desktop app store, got %q", res.Command)
	}
	s := agyOnly(t, here, ag)
	if ag.SessionStoreOf(s) != "antigravity" || len(s.Kinds) != 1 || s.Kinds[0] != "app" {
		t.Fatalf("expected desktop app store summary, got %+v", s)
	}
	appDBPath := strings.ReplaceAll(agyDB(here, string(s.Key.Session)), "antigravity-cli", "antigravity")
	db, err := sql.Open("sqlite", "file:"+appDBPath+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	var sourceVal int64
	err = db.QueryRow(`SELECT source FROM trajectory_meta LIMIT 1`).Scan(&sourceVal)
	db.Close()
	if err != nil || sourceVal != pb.TrajectoryCascadeClient {
		t.Fatalf("desktop app DB source = %d (err=%v), want %d", sourceVal, err, pb.TrajectoryCascadeClient)
	}

	j, err := journal.Load(env.StateDir, res.Journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Undo(ctx, agyReach(ag, here), false); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if got := agySessions(t, here, ag); len(got) != 0 {
		t.Fatalf("undo left desktop app conversation: %+v", got)
	}
}
