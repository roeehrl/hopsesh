package e2e

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/testkit/fakeagy"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"

	_ "modernc.org/sqlite"
)

// Antigravity conversations move as files: hopsesh's copy of the conversation's rows (read
// in one snapshot), its subagents' and its brain/ files, rewritten for the target; the
// target's databases are then made from the copies, where none is and agy does not have
// the conversation open. The stand-in agy 1.5.30 (internal/testkit/fakeagy) opens the
// result. Undo removes exactly what the move made, while it is unused.

const (
	agyConv  = "a0a0a0a0-0000-4000-8000-000000000001"
	agyChild = "a0a0a0a0-0000-4000-8000-000000000002"
)

func agyInstall(l location) agent.Install {
	return agent.Install{Agent: "antigravity", Version: fakeagy.Version, MainRoot: "gemini", Present: true,
		Binary: "/nonexistent/agy", Roots: map[string]string{"gemini": filepath.Join(l.m.Facts.Home, ".gemini")}}
}

func agyStore(l location) string {
	return filepath.Join(agyInstall(l).Root("gemini"), "antigravity-cli")
}

func agyDB(l location, sid string) string {
	return filepath.Join(agyStore(l), "conversations", sid+".db")
}

// agyWorld is two machines; box has a conversation with a subagent's, a title and brain
// files that link into its store.
func agyWorld(t *testing.T) (location, location) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in's presence lock and the paths here are POSIX")
	}
	root := t.TempDir()
	box, here := newLocation(t, "box", root), newLocation(t, "here", root)
	gemini := agyInstall(box).Root("gemini")
	if err := fakeagy.Write(gemini,
		fakeagy.Conversation{ID: agyConv, Dir: box.repo, Branch: "main", Annotation: "Build fix", Turns: []fakeagy.Turn{
			{Prompt: "Fix the build", Reply: "Reading it.", Tools: []string{"read_file"}},
			{Prompt: "Add a test", Reply: "Added one.", Tools: []string{"edit_file"}},
		}},
		fakeagy.Conversation{ID: agyChild, Dir: box.repo, Parent: agyConv, Nesting: 1, Turns: []fakeagy.Turn{{Prompt: "Run the tests", Reply: "All pass."}}},
	); err != nil {
		t.Fatal(err)
	}
	brain := filepath.Join(agyStore(box), "brain", agyConv)
	if err := os.MkdirAll(filepath.Join(brain, ".system_generated", "logs"), 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(p, s string) {
		t.Helper()
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(brain, "task.md"), "- [x] fix "+box.repo+"/main.go\n- see "+fakeagy.URI(brain)+"/walkthrough.md\n")
	write(filepath.Join(brain, ".system_generated", "logs", "overview.txt"), "worked in "+box.repo+"\n")
	write(filepath.Join(brain, "shot.png"), "\x89PNG\x00\x01"+box.repo)
	return box, here
}

func agySessions(t *testing.T, l location, m *antigravity.Module) map[agent.SessionID]agent.Summary {
	t.Helper()
	out := map[agent.SessionID]agent.Summary{}
	for _, s := range listAgent(t, l, m, agyInstall(l)) {
		out[s.Key.Session] = s
	}
	return out
}

func agyInput(t *testing.T, m *antigravity.Module, from, to location, sid agent.SessionID) move.Input {
	t.Helper()
	s, ok := agySessions(t, from, m)[sid]
	if !ok {
		t.Fatalf("%s is not listed at %s", sid, from.m.Name)
	}
	lin, _ := lineage.Read(host.LocalFS(), s.Path)
	in := move.Input{Source: move.Side{Machine: from.m, Module: m, Install: agyInstall(from)}, Session: s, Lineage: lin,
		Target: move.Side{Machine: to.m, Module: m, Install: agyInstall(to)}}
	if c, ok := agySessions(t, to, m)[sid]; ok {
		cl, _ := lineage.Read(host.LocalFS(), c.Path)
		in.Copies = []move.Copy{{Summary: c, Live: agent.LiveInfo{State: agent.Ended}, Lineage: cl}}
	}
	return in
}

// useAgy continues a conversation, as agy does: a step more (a prompt like its first).
func useAgy(t *testing.T, l location, sid, text string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+agyDB(l, sid)+"?_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var payload []byte
	if err := db.QueryRow(`SELECT step_payload FROM steps WHERE idx = 0`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	payload = bytes.Replace(payload, []byte("Fix the build"), []byte(text[:len("Fix the build")]), 1)
	if _, err := db.Exec(`INSERT INTO steps (idx, step_type, status, has_subtrajectory, metadata, step_payload, step_format)
		SELECT (SELECT max(idx) + 1 FROM steps), step_type, status, has_subtrajectory, metadata, ?, step_format FROM steps WHERE idx = 0`, payload); err != nil {
		t.Fatal(err)
	}
}

func agyReach(m *antigravity.Module, ls ...location) journal.Reach {
	var sides move.SideSessions
	for _, l := range ls {
		sides = append(sides, move.Side{Machine: l.m, Module: m, Install: agyInstall(l)})
	}
	return journal.Reach{FS: func(string) (host.FS, error) { return host.LocalFS(), nil }, Sessions: sides}
}

// agyResume runs the stand-in `agy -r <id>` at a location: 0 when it opens the conversation.
func agyResume(t *testing.T, l location, sid string, env map[string]string) (int, string) {
	t.Helper()
	var out, errb bytes.Buffer
	code := fakeagy.Main(fakeagy.Proc{Args: []string{"-r", sid}, Dir: l.repo, Stdout: &out, Stderr: &errb,
		Getenv: func(k string) (string, bool) {
			if k == "HOME" {
				return l.m.Facts.Home, true
			}
			v, ok := env[k]
			return v, ok
		}})
	return code, out.String() + errb.String()
}

// holdAgy has the stand-in hold a conversation open (its presence lock) until release.
func holdAgy(t *testing.T, l location, sid string) (release func()) {
	t.Helper()
	ready := filepath.Join(t.TempDir(), "held")
	done := make(chan struct{})
	go func() {
		defer close(done)
		agyResume(t, l, sid, map[string]string{"FAKE_AGY_HOLD": ready})
	}()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(ready); err == nil {
			return func() { os.Remove(ready); <-done }
		}
	}
	t.Fatal("the stand-in did not hold the conversation")
	return nil
}

func TestAntigravityMoveAndUndo(t *testing.T) {
	box, here := agyWorld(t)
	m := antigravity.New()
	ctx := context.Background()
	state := t.TempDir()
	in := agyInput(t, m, box, here, agyConv)
	p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Blockers) > 0 {
		t.Fatalf("blockers: %v", p.Blockers)
	}
	// The conversation's file, its subagent's, the annotation and three brain files.
	if len(p.Files.Files) != 6 {
		t.Fatalf("plan: %d files", len(p.Files.Files))
	}
	res, err := move.Apply(ctx, p, in, move.Env{StateDir: state})
	if err != nil {
		t.Fatal(err)
	}
	moved := agySessions(t, here, m)[agyConv]
	if moved.CWD != here.repo || moved.Title != "Build fix" || moved.Subagents != 1 {
		t.Fatalf("moved: %+v", moved)
	}
	if !strings.Contains(res.Command, " -r "+agyConv) || strings.Contains(res.Command, "prompts") {
		t.Fatalf("resume: %s", res.Command)
	}
	for _, sid := range []string{agyConv, agyChild} {
		fi, err := os.Stat(agyDB(here, sid))
		if err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", sid, fi, err)
		}
		if b, _ := os.ReadFile(agyDB(here, sid)); bytes.Contains(b, []byte(box.repo)) {
			t.Errorf("%s still holds the source folder", sid)
		}
		if code, out := agyResume(t, here, sid, nil); code != 0 {
			t.Fatalf("agy -r %s: %d %s", sid, code, out)
		}
	}
	brain := filepath.Join(agyStore(here), "brain", agyConv)
	task, _ := os.ReadFile(filepath.Join(brain, "task.md"))
	if want := "- [x] fix " + here.repo + "/main.go\n- see " + fakeagy.URI(brain) + "/walkthrough.md\n"; string(task) != want {
		t.Fatalf("task.md: %q", task)
	}
	if png, _ := os.ReadFile(filepath.Join(brain, "shot.png")); string(png) != "\x89PNG\x00\x01"+box.repo {
		t.Fatalf("a binary file changed: %q", png)
	}
	if fi, _ := os.Stat(filepath.Join(brain, "task.md")); fi.Mode().Perm() != 0o600 {
		t.Errorf("task.md mode %v", fi.Mode().Perm())
	}
	for _, never := range []string{"conversation_summaries.db", "history.jsonl"} {
		if _, err := os.Stat(filepath.Join(agyStore(here), never)); err == nil {
			t.Errorf("wrote %s", never)
		}
	}
	j, err := journal.Load(state, res.Journal)
	if err != nil {
		t.Fatal(err)
	}
	if v := vendorEntries(j); len(v) != 1 || !v[0].Created || v[0].Stamp == "" {
		t.Fatalf("the made conversation in the journal: %+v", v)
	}

	// Open in agy: undo refuses, and changes nothing.
	release := holdAgy(t, here, agyConv)
	err = j.Undo(ctx, agyReach(m, box, here), false)
	release()
	if !errors.Is(err, journal.ErrChanged) || !strings.Contains(err.Error(), "open") {
		t.Fatalf("undo while open: %v", err)
	}
	if _, err := os.Stat(filepath.Join(brain, "task.md")); err != nil {
		t.Fatal("an undo refused removed the brain files")
	}
	// Closed and unused: undo removes the databases, the files and the copies.
	if err := j.Undo(ctx, agyReach(m, box, here), false); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{agyDB(here, agyConv), agyDB(here, agyChild), brain, moved.Path} {
		if _, err := os.Stat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("undo left %s", p)
		}
	}
	if _, ok := agySessions(t, box, m)[agyConv]; !ok {
		t.Fatal("the source was touched")
	}
}

// Used since the move: undo refuses unless forced.
func TestAntigravityUndoAfterUse(t *testing.T) {
	box, here := agyWorld(t)
	m := antigravity.New()
	ctx := context.Background()
	state := t.TempDir()
	in := agyInput(t, m, box, here, agyConv)
	p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo})
	if err != nil {
		t.Fatal(err)
	}
	res, err := move.Apply(ctx, p, in, move.Env{StateDir: state})
	if err != nil {
		t.Fatal(err)
	}
	useAgy(t, here, agyConv, "Work on it here")
	j, _ := journal.Load(state, res.Journal)
	if err := j.Undo(ctx, agyReach(m, box, here), false); !errors.Is(err, journal.ErrChanged) {
		t.Fatalf("undo over later work: %v", err)
	}
	if _, err := os.Stat(agyDB(here, agyConv)); err != nil {
		t.Fatal("an unforced undo removed a used conversation")
	}
	if err := j.Undo(ctx, agyReach(m, box, here), true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(agyDB(here, agyConv)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a forced undo left it")
	}
}

// Both copies continued: the incoming one comes in beside the one here under a new id,
// its subagent's too, and every old id in it changes; undo removes only it. A fork on the
// same machine is the same copy.
func TestAntigravityKeepBothAndFork(t *testing.T) {
	box, here := agyWorld(t)
	m := antigravity.New()
	ctx := context.Background()
	env := move.Env{StateDir: t.TempDir()}
	in := agyInput(t, m, box, here, agyConv)
	p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := move.Apply(ctx, p, in, env); err != nil {
		t.Fatal(err)
	}
	useAgy(t, box, agyConv, "More work at box")
	useAgy(t, here, agyConv, "More work at here")
	in = agyInput(t, m, box, here, agyConv)
	p, err = move.Build(ctx, in, move.Options{TargetDir: here.repo})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Blockers) == 0 {
		t.Fatal("moved over a copy here with other work, without asking")
	}
	p, err = move.Build(ctx, in, move.Options{TargetDir: here.repo, Conflict: move.ConflictKeepBoth})
	if err != nil || len(p.Blockers) > 0 {
		t.Fatalf("keep both: %v %v", err, p.Blockers)
	}
	to := string(p.Placement.Key.Session)
	if to == agyConv || len(to) != 36 {
		t.Fatalf("new id %q", to)
	}
	res, err := move.Apply(ctx, p, in, env)
	if err != nil {
		t.Fatal(err)
	}
	both := agySessions(t, here, m)
	if _, ok := both[agyConv]; !ok {
		t.Fatal("the copy here is gone")
	}
	if c := both[agent.SessionID(to)]; c.Subagents != 1 || !strings.Contains(c.Title, "(from box)") {
		t.Fatalf("the copy kept beside: %+v", c)
	}
	if code, out := agyResume(t, here, to, nil); code != 0 {
		t.Fatalf("agy -r %s: %s", to, out)
	}
	for _, f := range []string{agyDB(here, to), filepath.Join(agyStore(here), "brain", to, "task.md")} {
		b, err := os.ReadFile(f)
		if err != nil || bytes.Contains(b, []byte(agyConv)) || bytes.Contains(b, []byte(agyChild)) {
			t.Fatalf("%s: an old id is left (%v)", f, err)
		}
	}
	j, _ := journal.Load(env.StateDir, res.Journal)
	if err := j.Undo(ctx, agyReach(m, box, here), false); err != nil {
		t.Fatal(err)
	}
	after := agySessions(t, here, m)
	if _, ok := after[agent.SessionID(to)]; ok {
		t.Fatal("undo left the copy kept beside")
	}
	if _, ok := after[agyConv]; !ok {
		t.Fatal("undo removed the copy here")
	}

	// A fork on box, into another folder: a new conversation beside the original.
	other := filepath.Join(filepath.Dir(box.repo), "demo-2")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	other, _ = filepath.EvalSymlinks(other)
	in = agyInput(t, m, box, box, agyConv)
	p, err = move.Build(ctx, in, move.Options{TargetDir: other, Fork: true})
	if err != nil || len(p.Blockers) > 0 {
		t.Fatalf("fork: %v %v", err, p.Blockers)
	}
	fork := string(p.Placement.Key.Session)
	before, _ := filepath.Glob(filepath.Join(agyStore(box), "conversations", "*.db"))
	if _, err := move.Apply(ctx, p, in, env); err != nil {
		t.Fatal(err)
	}
	if code, out := agyResume(t, box, fork, nil); code != 0 || fork == agyConv {
		t.Fatalf("agy -r %s: %s", fork, out)
	}
	if f := agySessions(t, box, m)[agent.SessionID(fork)]; f.CWD != other || f.Subagents != 1 {
		t.Fatalf("the fork: %+v", f)
	}
	// The fork's databases have trajectory ids of their own: neither the original's ids
	// nor its trajectory ids are in them.
	made, _ := filepath.Glob(filepath.Join(agyStore(box), "conversations", "*.db"))
	made = slices.DeleteFunc(made, func(p string) bool { return slices.Contains(before, p) })
	if len(made) != 2 {
		t.Fatalf("the fork made %v", made)
	}
	for _, db := range made {
		b, err := os.ReadFile(db)
		if err != nil {
			t.Fatal(err)
		}
		sid := filepath.Base(db)
		for _, old := range []string{agyConv, agyChild, fakeagy.TrajectoryID(agyConv), fakeagy.TrajectoryID(agyChild)} {
			if bytes.Contains(b, []byte(old)) {
				t.Errorf("the fork's %s still holds %s", sid, old)
			}
		}
	}
	if code, _ := agyResume(t, box, agyConv, nil); code != 0 {
		t.Fatal("the original no longer opens")
	}
}

// A peer's package carries the conversation's files made at the sender; the receiver,
// whose snapshot of the sender has no database, places them and makes the databases.
func TestAntigravityPeerPackage(t *testing.T) {
	box, here := agyWorld(t)
	m := antigravity.New()
	ctx := context.Background()
	s := agySessions(t, box, m)[agyConv]
	boxIn := agyInstall(box)
	h, err := box.m.For(ctx, m.Spec(), boxIn, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Bundle(ctx, h, boxIn, s)
	if err != nil {
		t.Fatal(err)
	}
	var files []host.SnapshotFile
	for _, f := range b.Files {
		p := filepath.Join(boxIn.Root(f.Root), filepath.FromSlash(f.Rel))
		var data []byte
		if f.Virtual {
			data, err = m.Materialize(ctx, h, boxIn, s, f)
		} else {
			data, err = os.ReadFile(p)
		}
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, host.SnapshotFile{Path: p, Data: data, Mode: 0o600, ModTime: time.Now()})
	}
	if err := box.m.CommitIdentity(ctx); err != nil {
		t.Fatal(err)
	}
	snap := host.NewSnapshot("box", host.Facts{OS: runtime.GOOS, Home: box.m.Facts.Home, Endpoint: box.m.Facts.Endpoint}, files)
	in := move.Input{Source: move.Side{Machine: snap, Module: m, Install: boxIn}, Session: s, Target: move.Side{Machine: here.m, Module: m, Install: agyInstall(here)}}
	p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo})
	if err != nil || len(p.Blockers) > 0 {
		t.Fatalf("plan from a snapshot: %v %v", err, p.Blockers)
	}
	if _, err := move.Apply(ctx, p, in, move.Env{StateDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	got := agySessions(t, here, m)[agyConv]
	if got.CWD != here.repo || got.Subagents != 1 {
		t.Fatalf("received: %+v", got)
	}
	if code, out := agyResume(t, here, agyConv, nil); code != 0 {
		t.Fatalf("agy -r: %s", out)
	}
}

// A likely secret in a conversation is found inside the steps (a prompt, a tool's output)
// and in its brain files, and reported as for other agents; --redact masks it everywhere,
// leaving steps agy reads, and without it only the paths change.
func TestAntigravitySecrets(t *testing.T) {
	key := "sk-ant-" + strings.Repeat("x", 30) // a made-up value in a key's format
	const sid = "a0a0a0a0-0000-4000-8000-000000000003"
	for _, redact := range []bool{false, true} {
		t.Run(map[bool]string{false: "reported", true: "redacted"}[redact], func(t *testing.T) {
			box, here := agyWorld(t)
			if err := fakeagy.Write(agyInstall(box).Root("gemini"), fakeagy.Conversation{ID: sid, Dir: box.repo, Branch: "main", Turns: []fakeagy.Turn{
				{Prompt: "Call the API with " + key, Reply: "Calling it.", Tools: []string{"run_command"}, Output: "ANTHROPIC_API_KEY=" + key + "\n200 OK"},
			}}); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(agyStore(box), "brain", sid, ".system_generated", "steps", "2")
			if err := os.MkdirAll(out, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(out, "output.txt"), []byte("ANTHROPIC_API_KEY="+key+"\nin "+box.repo+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			m := antigravity.New()
			ctx := context.Background()
			in := agyInput(t, m, box, here, sid)
			p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo, Redact: redact})
			if err != nil {
				t.Fatal(err)
			}
			if len(p.Blockers) > 0 {
				t.Fatalf("blockers: %v", p.Blockers)
			}
			res, err := move.Apply(ctx, p, in, move.Env{StateDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			// The prompt (agy keeps it twice), the tool's output and the full output in
			// the brain folder.
			if res.Secrets.Total < 4 || res.Secrets.ByRule["anthropic-api-key"] != res.Secrets.Total {
				t.Errorf("secrets: %+v", res.Secrets)
			}
			db, err := sql.Open("sqlite", "file:"+agyDB(here, sid)+"?mode=ro")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			var all bytes.Buffer
			for _, q := range []string{"SELECT step_payload FROM steps", "SELECT coalesce(metadata, x'') FROM steps", "SELECT data FROM trajectory_metadata_blob", "SELECT data FROM gen_metadata"} {
				rows, err := db.Query(q)
				if err != nil {
					t.Fatal(err)
				}
				for rows.Next() {
					var b []byte
					if err := rows.Scan(&b); err != nil {
						t.Fatal(err)
					}
					if strings.HasPrefix(q, "SELECT step_payload") {
						if err := pb.Check(b, pb.StepMessage); err != nil {
							t.Errorf("pb.Check: %v", err)
						}
					}
					all.Write(b)
				}
				rows.Close()
			}
			brain, _ := os.ReadFile(filepath.Join(agyStore(here), "brain", sid, ".system_generated", "steps", "2", "output.txt"))
			all.Write(brain)
			if bytes.Contains(all.Bytes(), []byte(box.repo)) {
				t.Error("the source folder is left")
			}
			n := bytes.Count(all.Bytes(), []byte(key))
			switch {
			case redact && (n != 0 || bytes.Count(all.Bytes(), []byte("[REDACTED:anthropic-api-key]")) < 4):
				t.Errorf("--redact left %d copies: %q", n, all.Bytes())
			case !redact && n < 4:
				t.Errorf("without --redact %d copies are kept", n)
			}
			if string(brain) != map[bool]string{false: "ANTHROPIC_API_KEY=" + key, true: "ANTHROPIC_API_KEY=[REDACTED:anthropic-api-key]"}[redact]+"\nin "+here.repo+"\n" {
				t.Errorf("output.txt: %q", brain)
			}
			if code, out := agyResume(t, here, sid, nil); code != 0 {
				t.Fatalf("agy -r: %d %s", code, out)
			}
		})
	}
}

func TestAntigravityCLIAppRoundTripWithSubagentsAndForks(t *testing.T) {
	box, _ := agyWorld(t)
	m := antigravity.New()
	ctx := context.Background()
	env := move.Env{StateDir: t.TempDir()}

	cliRoot := filepath.Join(agyInstall(box).Root("gemini"), "antigravity-cli")
	appRoot := filepath.Join(agyInstall(box).Root("gemini"), "antigravity")
	if err := os.WriteFile(filepath.Join(cliRoot, "brain", agyConv, "plan.md"), []byte("See "+filepath.Join(cliRoot, "brain", agyConv, "out.txt")+" in "+box.repo+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	noteRel := filepath.Join("hopsesh", "antigravity", "trees", agyConv, "notes", "shared.md")
	notePath := filepath.Join(agyInstall(box).Root("gemini"), noteRel)
	if err := os.MkdirAll(filepath.Dir(notePath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notePath, []byte("SHARED-CLI-APP-NOTE\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Add a spilled brain output step so native transfers verify staged brain resolution
	// instead of tripping "destination changed after native installation".
	spillFile := filepath.Join(cliRoot, "brain", agyConv, ".system_generated", "steps", "99", "output.txt")
	if err := os.MkdirAll(filepath.Dir(spillFile), 0o700); err != nil {
		t.Fatal(err)
	}
	const spilledLongBody = "SPILLED-OUTPUT-LONG-BODY\n" + "line 1 of spilled output\nline 2 of spilled output\nline 3 of spilled output\n"
	if err := os.WriteFile(spillFile, []byte(spilledLongBody), 0o600); err != nil {
		t.Fatal(err)
	}
	spillURI := "file://" + filepath.ToSlash(spillFile)
	seedDB, err := sql.Open("sqlite", "file:"+agyDB(box, agyConv)+"?_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatal(err)
	}
	seedTS := new(pb.Builder).Varint(1, uint64(time.Now().Unix()))
	callMeta := new(pb.Builder).Message(1, seedTS).Varint(3, 2)
	callMsg := new(pb.Builder).String(1, "call_spill").String(2, "run_command").String(3, `{"CommandLine":"echo spilled"}`)
	callPay := new(pb.Builder).Varint(1, pb.StepPlannerResponse).Varint(4, 3).Message(5, callMeta).
		Message(20, new(pb.Builder).String(1, "Running command.").Message(7, callMsg))
	genMeta := new(pb.Builder).Message(1, seedTS).Varint(3, 2).Message(4, callMsg)
	genBody := new(pb.Builder).Message(1, new(pb.Builder).String(1, "CommandLine").String(2, "echo spilled")).
		Message(2, new(pb.Builder).String(1, "short output").String(7, spillURI))
	genPay := new(pb.Builder).Varint(1, pb.StepGeneric).Varint(4, 3).Message(5, genMeta).Message(140, genBody)
	for _, st := range []struct {
		typ       int
		meta, pay []byte
	}{
		{pb.StepPlannerResponse, callMeta.Encode(), callPay.Encode()},
		{pb.StepGeneric, genMeta.Encode(), genPay.Encode()},
	} {
		if _, err := seedDB.Exec(`INSERT INTO steps (idx, step_type, status, has_subtrajectory, metadata, step_payload, step_format)
			VALUES ((SELECT coalesce(max(idx), -1) + 1 FROM steps), ?, 3, 0, ?, ?, 0)`, st.typ, st.meta, st.pay); err != nil {
			seedDB.Close()
			t.Fatal(err)
		}
	}
	seedDB.Close()

	// Create a native fork of agyConv on the CLI store first so --with-forks carries both branches.
	forkDir := filepath.Join(t.TempDir(), "fork-repo")
	if err := os.MkdirAll(forkDir, 0o700); err != nil {
		t.Fatal(err)
	}
	forkDir, _ = filepath.EvalSymlinks(forkDir)
	forkIn := agyInput(t, m, box, box, agyConv)
	forkPlan, err := move.Build(ctx, forkIn, move.Options{TargetDir: forkDir, Fork: true})
	if err != nil || len(forkPlan.Blockers) > 0 {
		t.Fatalf("fork plan: %v %v", err, forkPlan.Blockers)
	}
	if _, err := move.Apply(ctx, forkPlan, forkIn, env); err != nil {
		t.Fatal(err)
	}
	cliForkID := string(forkPlan.Placement.Key.Session)

	// 1. Move agyConv (with subagents, brain, annotation, shared note, and fork) from agy CLI -> Antigravity app.
	toAppIn := agyInput(t, m, box, box, agyConv)
	toAppPlan, err := move.Build(ctx, toAppIn, move.Options{TargetDir: box.repo, TargetStore: "antigravity", WithForks: true})
	if err != nil || len(toAppPlan.Blockers) > 0 {
		t.Fatalf("to-app plan: %v %v", err, toAppPlan.Blockers)
	}
	if len(toAppPlan.Resume.Argv) != 0 || toAppPlan.Graph == nil || len(toAppPlan.Graph.Nodes) < 3 {
		t.Fatalf("unexpected to-app plan: resume=%v graph=%+v", toAppPlan.Resume.Argv, toAppPlan.Graph)
	}
	if len(toAppPlan.Warnings) == 0 {
		t.Fatal("expected landing warning for desktop app store")
	}
	appRootID := string(toAppPlan.Placement.Key.Session)
	if appRootID == "" || appRootID == agyConv {
		t.Fatalf("same-machine store switch should mint a new UUID, got %q", appRootID)
	}
	if _, err := move.Apply(ctx, toAppPlan, toAppIn, env); err != nil {
		t.Fatalf("to-app apply: %v", err)
	}

	listed := agySessions(t, box, m)
	appSum, ok := listed[agent.SessionID(appRootID)]
	if !ok || m.SessionStoreOf(appSum) != "antigravity" || appSum.Subagents != 1 {
		t.Fatalf("desktop app session missing/bad: ok=%v sum=%+v", ok, appSum)
	}
	var appForkID string
	for _, n := range toAppPlan.Graph.Nodes {
		if n.Edge == ir.EdgeFork && n.SourceID == agent.SessionID(cliForkID) {
			appForkID = string(n.TargetID)
		}
	}
	if appForkID == "" || appForkID == cliForkID {
		t.Fatalf("expected switched fork UUID, got %q in %+v", appForkID, toAppPlan.Graph.Nodes)
	}
	if fSum, ok := listed[agent.SessionID(appForkID)]; !ok || m.SessionStoreOf(fSum) != "antigravity" {
		t.Fatalf("desktop app fork missing/bad: ok=%v sum=%+v", ok, fSum)
	}
	if b, err := os.ReadFile(filepath.Join(appRoot, "brain", appRootID, "plan.md")); err != nil || !strings.Contains(string(b), filepath.Join(appRoot, "brain", appRootID, "out.txt")) || strings.Contains(string(b), cliRoot) {
		t.Fatalf("rewritten desktop brain plan.md = %q (%v)", string(b), err)
	}
	if b, err := os.ReadFile(filepath.Join(agyInstall(box).Root("gemini"), "hopsesh", "antigravity", "trees", appRootID, "notes", "shared.md")); err != nil || string(b) != "SHARED-CLI-APP-NOTE\n" {
		t.Fatalf("copied shared note = %q (%v)", string(b), err)
	}

	// 2. Append work in the Desktop App DB, then return to agy CLI reusing the original CLI replica.
	appDBFile := filepath.Join(appRoot, "conversations", appRootID+".db")
	db, err := sql.Open("sqlite", "file:"+appDBFile+"?_pragma=busy_timeout(2000)")
	if err != nil {
		t.Fatal(err)
	}
	nowTS := new(pb.Builder).Varint(1, uint64(time.Now().Unix()))
	uMeta := new(pb.Builder).Message(1, nowTS).Varint(3, 4)
	uPay := new(pb.Builder).Varint(1, pb.StepUserInput).Varint(4, 3).Message(5, uMeta).Message(19, new(pb.Builder).String(2, "Work added inside Antigravity app").Message(3, new(pb.Builder).String(1, "Work added inside Antigravity app")))
	rMeta := new(pb.Builder).Message(1, nowTS).Varint(3, 2)
	rPay := new(pb.Builder).Varint(1, pb.StepPlannerResponse).Varint(4, 3).Message(5, rMeta).Message(20, new(pb.Builder).String(1, "Done in desktop app.").String(8, "Done in desktop app."))
	for _, st := range []struct {
		typ       int
		meta, pay []byte
	}{
		{pb.StepUserInput, uMeta.Encode(), uPay.Encode()},
		{pb.StepPlannerResponse, rMeta.Encode(), rPay.Encode()},
	} {
		if _, err := db.Exec(`INSERT INTO steps (idx, step_type, status, has_subtrajectory, metadata, step_payload, step_format)
			VALUES ((SELECT coalesce(max(idx), -1) + 1 FROM steps), ?, 3, 0, ?, ?, 0)`, st.typ, st.meta, st.pay); err != nil {
			db.Close()
			t.Fatal(err)
		}
	}
	db.Close()
	appEntryLin, _ := os.ReadFile(appSum.Path + ".hopsesh.json")
	if len(appEntryLin) == 0 {
		t.Fatal("missing lineage on desktop app session")
	}
	// Reload copies with parsed lineage manifests to plan the return move on the same machine.
	cliSum := agySessions(t, box, m)[agyConv]
	cliLinBytes, _ := os.ReadFile(cliSum.Path + ".hopsesh.json")
	appLin, err := lineage.Parse(appEntryLin)
	if err != nil {
		t.Fatal(err)
	}
	cliLin, err := lineage.Parse(cliLinBytes)
	if err != nil {
		t.Fatal(err)
	}
	backIn := agyInput(t, m, box, box, agent.SessionID(appRootID))
	backIn.Lineage = appLin
	backIn.Copies = []move.Copy{{Summary: cliSum, Lineage: cliLin}}
	backPlan, err := move.Build(ctx, backIn, move.Options{TargetDir: box.repo, TargetStore: "antigravity-cli", WithForks: true})
	if err != nil || len(backPlan.Blockers) > 0 {
		t.Fatalf("back-to-cli plan: %v %v", err, backPlan.Blockers)
	}
	if backPlan.Placement.Key.Session != agyConv {
		t.Fatalf("return to CLI should reuse %s, got %s", agyConv, backPlan.Placement.Key.Session)
	}
	if len(backPlan.Resume.Argv) == 0 {
		t.Fatal("expected CLI resume command on return to antigravity-cli")
	}
	backRes, err := move.Apply(ctx, backPlan, backIn, env)
	if err != nil {
		t.Fatalf("back-to-cli apply: %v", err)
	}
	if code, out := agyResume(t, box, agyConv, nil); code != 0 {
		t.Fatalf("agy -r %s after return: %s", agyConv, out)
	}
	h, err := box.m.For(ctx, m.Spec(), agyInstall(box), nil)
	if err != nil {
		t.Fatal(err)
	}
	seg, err := m.Read(ctx, h, agyInstall(box), agySessions(t, box, m)[agyConv], ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	var sawDesktopTurn, sawSpilledBody bool
	for _, n := range seg.Nodes {
		if strings.Contains(n.Text, "Work added inside Antigravity app") {
			sawDesktopTurn = true
		}
		if strings.Contains(n.Text, "SPILLED-OUTPUT-LONG-BODY") || (n.Result != nil && strings.Contains(n.Result.Output, "SPILLED-OUTPUT-LONG-BODY")) {
			sawSpilledBody = true
		}
	}
	if !sawDesktopTurn {
		t.Fatalf("returned CLI session missing desktop turn: %+v", seg.Nodes)
	}
	if !sawSpilledBody {
		t.Fatalf("returned CLI session missing spilled brain output: %+v", seg.Nodes)
	}

	// 3. Undo the return cleanly restores prior CLI session state.
	j, err := journal.Load(env.StateDir, backRes.Journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Undo(ctx, agyReach(m, box, box), false); err != nil {
		t.Fatalf("undo return: %v", err)
	}
	segAfterUndo, err := m.Read(ctx, h, agyInstall(box), agySessions(t, box, m)[agyConv], ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range segAfterUndo.Nodes {
		if strings.Contains(n.Text, "Work added inside Antigravity app") {
			t.Fatal("undo did not revert desktop turn from CLI session")
		}
	}
}
