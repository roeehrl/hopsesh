package antigravity

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// The move's tests: a conversation goes from the fixture's machine to another one (home
// /home/v, the folder /work/demo), the way the core moves it: Bundle, Materialize,
// PlanMove, RewriteFile, Verify, the files placed, AfterInstall.

const (
	toHome   = "/home/v"
	toGemini = toHome + "/.gemini"
	toDir    = "/work/demo"
)

// conformanceHost is the fixture without the conversation of a newer format, which is
// listed but cannot move.
func conformanceHost(t *testing.T) *agenttest.FakeHost {
	fh, _, _ := fixture(t)
	if err := fh.SQL().(agent.SQLMaker).RemoveDB(context.Background(), cliDir+"/conversations/"+convFuture+".db"); err != nil {
		t.Fatal(err)
	}
	return fh
}

func TestConformance(t *testing.T) { agenttest.Run(t, New(), conformanceHost) }

func TestSchemaCopy(t *testing.T) {
	if conversationSQL != schema(t, "conversation.sql") {
		t.Fatal("conversation.sql differs from testdata/1.5.30/conversation.sql")
	}
}

// testRewriter maps paths the way the core does for these tests' plain paths, and finds
// (and with redact masks) fake secrets the way the core's scan does: fakeKey's pattern.
type testRewriter struct {
	redact bool
	found  *int
	blind  bool // finds none
}

var fakeKeyRE = regexp.MustCompile(`sk-ant-[A-Za-z0-9_\-]{20,}`)

func (r testRewriter) Secrets(s string) string {
	if r.blind {
		return s
	}
	n := len(fakeKeyRE.FindAllStringIndex(s, -1))
	if r.found != nil {
		*r.found += n
	}
	if !r.redact || n == 0 {
		return s
	}
	return fakeKeyRE.ReplaceAllString(s, "[REDACTED:anthropic-api-key]")
}

func (r testRewriter) HasSecrets(b []byte) bool { return !r.blind && fakeKeyRE.Match(b) }

func (testRewriter) Text(s string, maps []agent.Mapping) string {
	sort.SliceStable(maps, func(i, j int) bool { return len(maps[i].From) > len(maps[j].From) })
	for _, m := range maps {
		if m.From != m.To && m.From != "" {
			s = strings.ReplaceAll(s, m.From, "\x00"+m.To+"\x00")
		}
	}
	return strings.ReplaceAll(s, "\x00", "")
}

func (r testRewriter) JSON(s string, maps []agent.Mapping) (string, error) {
	return r.Text(s, maps), nil
}

// richConv adds to the fixture a conversation whose every column holds the folder: the
// steps' copied columns, render_info, and every table of agy's.
const convRich = "66666666-6666-4666-8666-666666666666"

func addRich(t *testing.T, fh *agenttest.FakeHost) {
	t.Helper()
	db := cliDir + "/conversations/" + convRich + ".db"
	addConv(t, fh, cliDir, convRich, 17, trajectory(demoURI, "", 0), []step{userStep("Look at "+demoDir+"/main.go", t0)})
	errMsg := new(pb.Builder).String(1, "open "+demoDir+"/missing.go: no such file").Encode()
	perm := new(pb.Builder).String(2, demoURI+"/secrets").Encode()
	task := new(pb.Builder).String(1, "Fix "+demoDir+"/build.sh").Encode()
	m := meta(t0+1).Varint(3, 2).Encode()
	payload := new(pb.Builder).Varint(1, pb.StepPlannerResponse).Varint(4, 3).Raw(5, m).
		Message(20, new(pb.Builder).String(1, "Reading "+demoDir+"/main.go").Message(7,
			new(pb.Builder).String(1, "call_0").String(2, "read_file").String(3, `{"path":"`+demoDir+`/main.go"}`))).
		Raw(31, errMsg).Raw(133, perm).Raw(148, task).Encode()
	render := new(pb.Builder).String(4, "<a href=\""+demoURI+"/main.go\">main.go</a>").Encode()
	exec := func(q string, args ...any) {
		t.Helper()
		if err := fh.ExecSQL(db, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO steps VALUES (1, ?, 3, 0, ?, ?, ?, ?, ?, ?, 0)`, pb.StepPlannerResponse, m, errMsg, perm, task, render, payload)
	exec(`INSERT INTO executor_metadata VALUES (0, ?)`, new(pb.Builder).String(3, demoDir).Encode())
	exec(`INSERT INTO parent_references VALUES (0, ?)`, new(pb.Builder).Message(2, new(pb.Builder).String(1, demoURI)).Encode())
	exec(`INSERT INTO battle_mode_infos VALUES (0, ?)`, new(pb.Builder).String(1, "no paths here").Encode())
	exec(`INSERT INTO gen_metadata VALUES (0, ?, 12345)`, generation("gemini-test-model", 100, 1000))
	// Its brain folder: a text file with a link into the store, a transcript, a picture.
	brain := cliDir + "/brain/" + convRich
	fh.Put(brain+"/plan.md", []byte("See file://"+cliDir+"/brain/"+convRich+"/notes.txt and "+demoDir+"/main.go\n"), time.Unix(t0, 0))
	fh.Put(brain+"/.system_generated/logs/transcript.jsonl", []byte(`{"cwd":"`+demoDir+`","text":"hi"}`+"\n"), time.Unix(t0, 0))
	fh.Put(brain+"/shot.png", []byte{0x89, 'P', 'N', 'G', 0, 1, 2, '/', 'U'}, time.Unix(t0, 0))
	fh.Put(brain+"/.system_generated/worktrees/a/file.go", []byte("package a"), time.Unix(t0, 0))
}

// target is another machine with agy and an empty gemini folder.
func target(t *testing.T) (*agenttest.FakeHost, agent.Install) {
	t.Helper()
	fh := agenttest.NewFakeHost(toHome)
	fh.AddBinary(binName, "1.5.30")
	fh.Put(toGemini+"/antigravity-cli/conversations/.keep", nil, time.Now())
	// A database there, so the fake machine keeps its made ones in a test's folder.
	fh.LoadSQL(t, toGemini+"/antigravity-cli/conversation_summaries.db")
	in, err := New().Detect(context.Background(), fh)
	if err != nil {
		t.Fatal(err)
	}
	return fh, in
}

// moved is a move's result on the target.
type moved struct {
	plan   agent.MovePlan
	staged map[string][]byte
}

// move carries a conversation from the fixture's machine to the target as the core does,
// and returns the placed files.
func move(t *testing.T, src *agenttest.FakeHost, m *Module, in agent.Install, sid agent.SessionID, dst *agenttest.FakeHost, tin agent.Install, p agent.Placement) moved {
	t.Helper()
	return moveRW(t, src, m, in, sid, dst, tin, p, testRewriter{})
}

// moveRW is move with the given core rewriter.
func moveRW(t *testing.T, src *agenttest.FakeHost, m *Module, in agent.Install, sid agent.SessionID, dst *agenttest.FakeHost, tin agent.Install, p agent.Placement, rw testRewriter) moved {
	t.Helper()
	ctx := context.Background()
	h, th := confined(src, m, in), confined(dst, m, tin)
	l, err := m.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := byID(l)[sid]
	if !ok {
		s = agent.Summary{Key: agent.SessionKey{Agent: id, Session: sid}, Path: anchorOf(h, in, sid), Title: ""}
	}
	b, err := m.Bundle(ctx, h, in, s)
	if err != nil {
		t.Fatal(err)
	}
	if p.Key.Session == "" {
		p.Key = s.Key
	}
	p.SourceID = sid
	if dst != src {
		p.Mappings = append(p.Mappings, agent.Mapping{From: demoDir, To: toDir}, agent.Mapping{From: gemini, To: toGemini}, agent.Mapping{From: home, To: toHome})
	} else if s.CWD != "" && p.CWD != "" && p.CWD != s.CWD {
		p.Mappings = append(p.Mappings, agent.Mapping{From: s.CWD, To: p.CWD})
	}
	mp, err := m.PlanMove(in, tin, s, b, p)
	if err != nil {
		t.Fatal(err)
	}
	out := moved{plan: mp, staged: map[string][]byte{}}
	stagedPaths := map[string]string{}
	for _, f := range mp.Files {
		var data []byte
		if f.From.Virtual {
			data, err = m.Materialize(ctx, h, in, s, f.From)
		} else {
			data, err = h.FS().ReadFile(h.Path().Join(in.Root(f.From.Root), f.From.Rel), 1<<30)
		}
		if err != nil {
			t.Fatalf("%s: %v", f.From.Rel, err)
		}
		if f.From.Rewrite != agent.RewriteModule {
			t.Fatalf("%s is rewritten %s", f.From.Rel, f.From.Rewrite)
		}
		nb, err := m.RewriteFile(ctx, th, tin, f, data, p, rw)
		if err != nil {
			t.Fatalf("rewrite %s: %v", f.From.Rel, err)
		}
		out.staged[f.ToRel] = nb
		sp := "/staging/" + f.ToRel
		dst.Put(sp, nb, time.Now())
		stagedPaths[agent.StagedKey(f)] = sp
	}
	if err := m.Verify(ctx, dst, mp, stagedPaths, p); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	for _, f := range mp.Files {
		if err := th.FS().WriteFile(th.Path().Join(tin.Root(f.ToRoot), f.ToRel), out.staged[f.ToRel], 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.AfterInstall(ctx, th, tin, p.Key, p); err != nil {
		t.Fatalf("AfterInstall: %v", err)
	}
	return out
}

// rows reads a table of a conversation's database on a fake machine.
func rows(t *testing.T, fh *agenttest.FakeHost, db, q string) []agent.Row {
	t.Helper()
	r, err := fh.SQL().Query(context.Background(), db, q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return r.Rows
}

func TestMove(t *testing.T) {
	src, m, in := fixture(t)
	addRich(t, src)
	dst, tin := target(t)
	ctx := context.Background()
	res := move(t, src, m, in, convRich, dst, tin, agent.Placement{CWD: toDir})

	// The files: the conversation file, the annotation, the brain files but the worktree.
	var rels []string
	for _, f := range res.plan.Files {
		rels = append(rels, f.ToRel)
	}
	want := []string{
		"hopsesh/antigravity/sessions/" + convRich + ".jsonl",
		"antigravity-cli/annotations/" + convRich + ".pbtxt",
		"antigravity-cli/brain/" + convRich + "/.system_generated/logs/transcript.jsonl",
		"antigravity-cli/brain/" + convRich + "/plan.md",
		"antigravity-cli/brain/" + convRich + "/shot.png",
	}
	if strings.Join(rels, "\n") != strings.Join(want, "\n") {
		t.Fatalf("placed:\n%s", strings.Join(rels, "\n"))
	}
	if got := string(res.staged[want[3]]); got != "See file://"+toGemini+"/antigravity-cli/brain/"+convRich+"/notes.txt and "+toDir+"/main.go\n" {
		t.Errorf("plan.md: %q", got)
	}
	if got := string(res.staged[want[2]]); !strings.Contains(got, `"cwd":"`+toDir+`"`) {
		t.Errorf("transcript: %q", got)
	}
	if !bytes.Equal(res.staged[want[4]], []byte{0x89, 'P', 'N', 'G', 0, 1, 2, '/', 'U'}) {
		t.Errorf("the picture changed: %q", res.staged[want[4]])
	}

	// The database: made, mode 0600, listed, with no old path in any column.
	db := toGemini + "/antigravity-cli/conversations/" + convRich + ".db"
	th := confined(dst, m, tin)
	fi, err := dst.FS().Stat(db)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the database: %v, %v", fi, err)
	}
	l, err := m.List(ctx, th, tin)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := byID(l)[convRich]
	if !ok || s.CWD != toDir {
		t.Fatalf("listed on the target: %+v (%v)", s, l.Errors)
	}
	for _, tb := range convTables {
		for _, r := range rows(t, dst, db, "SELECT * FROM "+tb.name) {
			for c, v := range r {
				var b []byte
				switch x := v.(type) {
				case []byte:
					b = x
				case string:
					b = []byte(x)
				}
				if bytes.Contains(b, []byte(demoDir)) || bytes.Contains(b, []byte(gemini+"/")) {
					t.Errorf("%s.%s still holds an old path: %q", tb.name, c, b)
				}
			}
		}
	}
	// The copied columns are the rewritten step's fields again; size stays.
	r := rows(t, dst, db, "SELECT metadata, error_details, permissions, task_details, render_info, step_payload FROM steps WHERE idx = 1")[0]
	payload := r["step_payload"].([]byte)
	for col, num := range map[string]int{"metadata": 5, "error_details": 31, "permissions": 133, "task_details": 148} {
		f, _ := pb.FieldBytes(payload, protowire.Number(num))
		if !bytes.Equal(f, r[col].([]byte)) {
			t.Errorf("%s is not the step's field %d", col, num)
		}
	}
	if !bytes.Contains(r["error_details"].([]byte), []byte(toDir+"/missing.go")) || !bytes.Contains(r["render_info"].([]byte), []byte("file://"+toDir+"/main.go")) {
		t.Errorf("not rewritten: %q, %q", r["error_details"], r["render_info"])
	}
	if got := rows(t, dst, db, "SELECT size FROM gen_metadata")[0].Int("size"); got != 12345 {
		t.Errorf("gen_metadata.size %d", got)
	}
	// NULL stays NULL.
	if r := rows(t, dst, db, "SELECT error_details FROM steps WHERE idx = 0")[0]; r["error_details"] != nil {
		t.Errorf("a NULL column became %v", r["error_details"])
	}
	// Moving again is the same: AfterInstall leaves the database there.
	if err := m.AfterInstall(ctx, th, tin, s.Key, agent.Placement{Key: s.Key}); err != nil {
		t.Fatalf("AfterInstall again: %v", err)
	}
}

// A conversation moves with its subagents'; their databases are made first.
func TestMoveWithSubagent(t *testing.T) {
	src, m, in := fixture(t)
	dst, tin := target(t)
	res := move(t, src, m, in, convMain, dst, tin, agent.Placement{CWD: toDir})
	child := "hopsesh/antigravity/sessions/" + convMain + ".children/" + convChild + ".jsonl"
	if _, ok := res.staged[child]; !ok {
		t.Fatalf("no subagent's file in %v", keys(res.staged))
	}
	for _, sid := range []string{convMain, convChild} {
		if _, ok := dst.SQLFile(toGemini + "/antigravity-cli/conversations/" + sid + ".db"); !ok {
			t.Errorf("no database for %s", sid)
		}
	}
	if !strings.Contains(string(res.staged["antigravity-cli/annotations/"+convMain+".pbtxt"]), `title: "Build fix"`) {
		t.Errorf("annotation: %q", res.staged["antigravity-cli/annotations/"+convMain+".pbtxt"])
	}
	// Undo: a stale stamp, or a conversation open, deletes nothing; then both go.
	ctx := context.Background()
	th := confined(dst, m, tin)
	if err := m.Delete(ctx, th, tin, convMain, "steps1:0:0:0:0"); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("stale: %v", err)
	}
	stamp, err := m.SessionStamp(ctx, th, tin, convMain)
	if err != nil {
		t.Fatal(err)
	}
	lock := toGemini + "/antigravity-cli/presence/" + convChild + ".lock"
	dst.Put(lock, nil, time.Now())
	dst.LocksHeld[lock] = true
	dst.LockHolders[lock] = []int{77}
	if err := m.Delete(ctx, th, tin, convMain, stamp); !errors.Is(err, agent.ErrLive) {
		t.Fatalf("live: %v", err)
	}
	delete(dst.LocksHeld, lock)
	delete(dst.LockHolders, lock)
	if err := m.Delete(ctx, th, tin, convMain, stamp); err != nil {
		t.Fatal(err)
	}
	for _, sid := range []string{convMain, convChild} {
		if _, err := dst.FS().Stat(toGemini + "/antigravity-cli/conversations/" + sid + ".db"); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: %v", sid, err)
		}
	}
}

// A copy kept beside the original (keep-both, a fork) gets new ids everywhere.
func TestFork(t *testing.T) {
	src, m, in := fixture(t)
	// agy's trajectory ids are UUIDs of their own, kept in trajectory_meta and in the
	// steps (field 147), and a brain file may name them.
	const trajMain, trajChild = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa", "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"
	for sid, tr := range map[string]string{convMain: trajMain, convChild: trajChild} {
		db := cliDir + "/conversations/" + sid + ".db"
		if err := src.ExecSQL(db, `UPDATE trajectory_meta SET trajectory_id = ?`, tr); err != nil {
			t.Fatal(err)
		}
	}
	interactions := new(pb.Builder).Varint(1, pb.StepGeneric).Varint(4, 3).
		Message(147, new(pb.Builder).String(1, trajMain).String(2, trajChild)).Encode()
	if err := src.ExecSQL(cliDir+"/conversations/"+convMain+".db", `INSERT INTO steps (idx, step_type, status, has_subtrajectory, step_payload, step_format) VALUES (90, ?, 3, 0, ?, 0)`, pb.StepGeneric, interactions); err != nil {
		t.Fatal(err)
	}
	src.Put(cliDir+"/brain/"+convMain+"/notes.md", []byte("trajectory "+trajMain+", subagent "+trajChild+"\n"), time.Unix(t0, 0))

	const newID = "77777777-7777-4777-8777-777777777777"
	newChild := derivedID(newID, convChild)
	res := move(t, src, m, in, convMain, src, in, agent.Placement{Key: agent.SessionKey{Agent: id, Session: newID}, CWD: demoDir, Title: "Build fix (fork)"})
	old := []string{convMain, convChild, trajMain, trajChild}
	for rel, b := range res.staged {
		for _, o := range old {
			if strings.Contains(rel, o) {
				t.Errorf("placed at an old id: %s", rel)
			}
			if bytes.Contains(b, []byte(o)) {
				t.Errorf("%s still names the old id %s", rel, o)
			}
		}
	}
	if got := string(res.staged["antigravity-cli/brain/"+newID+"/notes.md"]); got != "trajectory "+derivedID(newID, trajMain)+", subagent "+derivedID(newID, trajChild)+"\n" {
		t.Errorf("notes.md: %q", got)
	}
	// The databases made hold no old id, in any column.
	for _, sid := range []string{newID, newChild} {
		db := cliDir + "/conversations/" + sid + ".db"
		for _, tb := range convTables {
			for _, r := range rows(t, src, db, "SELECT * FROM "+tb.name) {
				for c, v := range r {
					var b []byte
					switch x := v.(type) {
					case []byte:
						b = x
					case string:
						b = []byte(x)
					}
					for _, o := range old {
						if bytes.Contains(b, []byte(o)) {
							t.Errorf("%s: %s.%s still holds %s", sid, tb.name, c, o)
						}
					}
				}
			}
		}
	}
	db := cliDir + "/conversations/" + newID + ".db"
	if got := rows(t, src, db, "SELECT cascade_id FROM trajectory_meta")[0].String("cascade_id"); got != newID {
		t.Errorf("cascade_id %s", got)
	}
	if got := rows(t, src, db, "SELECT trajectory_id FROM trajectory_meta")[0].String("trajectory_id"); got != derivedID(newID, trajMain) {
		t.Errorf("trajectory_id %s", got)
	}
	if got := rows(t, src, cliDir+"/conversations/"+newChild+".db", "SELECT trajectory_id FROM trajectory_meta")[0].String("trajectory_id"); got != derivedID(newID, trajChild) {
		t.Errorf("the subagent's trajectory_id %s", got)
	}
	tr := rows(t, src, cliDir+"/conversations/"+newChild+".db", "SELECT data FROM trajectory_metadata_blob")[0]["data"].([]byte)
	if traj, err := pb.ReadTrajectory(tr); err != nil || traj.ParentID != newID {
		t.Errorf("the subagent's parent: %+v, %v", traj, err)
	}
	if !strings.Contains(string(res.staged["antigravity-cli/annotations/"+newID+".pbtxt"]), `title: "Build fix (fork)"`) {
		t.Errorf("annotation: %q", res.staged["antigravity-cli/annotations/"+newID+".pbtxt"])
	}
	// The original is as it was.
	l, err := m.List(context.Background(), confined(src, m, in), in)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := byID(l)[convMain]; !ok {
		t.Fatal("the original is gone")
	}
	if _, ok := byID(l)[newID]; !ok {
		t.Fatalf("the fork is not listed: %v", l.Errors)
	}
}

// A project the target does not have becomes the default one.
func TestMoveProject(t *testing.T) {
	src, m, in := fixture(t)
	const sid = "88888888-8888-4888-8888-888888888888"
	traj := new(pb.Builder).Message(1, new(pb.Builder).String(1, demoURI)).Message(2, new(pb.Builder).Varint(1, t0)).String(7, demoURI).String(18, "proj-1").Encode()
	addConv(t, src, cliDir, sid, 17, traj, []step{userStep("hello", t0)})
	ctx := context.Background()
	b, err := m.Bundle(ctx, confined(src, m, in), in, agent.Summary{Key: agent.SessionKey{Agent: id, Session: sid}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(b.Warnings, "\n"), `"proj-1"`) {
		t.Errorf("no warning about the project: %v", b.Warnings)
	}
	for _, setUp := range []bool{false, true} {
		dst, tin := target(t)
		if setUp {
			dst.Put(toGemini+"/config/projects/proj-1.json", []byte("{}"), time.Now())
		}
		move(t, src, m, in, sid, dst, tin, agent.Placement{CWD: toDir})
		tr := rows(t, dst, toGemini+"/antigravity-cli/conversations/"+sid+".db", "SELECT data FROM trajectory_metadata_blob")[0]["data"].([]byte)
		got, _ := pb.ReadTrajectory(tr)
		if want := map[bool]string{false: defaultProject, true: "proj-1"}[setUp]; got.ProjectID != want {
			t.Errorf("set up %v: project %q", setUp, got.ProjectID)
		}
	}
}

// A conversation already at the target with other rows is not overwritten; one open is
// not written.
func TestAfterInstallRefuses(t *testing.T) {
	src, m, in := fixture(t)
	dst, tin := target(t)
	move(t, src, m, in, convUncached, dst, tin, agent.Placement{CWD: toDir})
	ctx := context.Background()
	th := confined(dst, m, tin)
	db := toGemini + "/antigravity-cli/conversations/" + convUncached + ".db"
	if err := dst.ExecSQL(db, `UPDATE steps SET status = 9 WHERE idx = 0`); err != nil {
		t.Fatal(err)
	}
	key := agent.SessionKey{Agent: id, Session: convUncached}
	if err := m.AfterInstall(ctx, th, tin, key, agent.Placement{Key: key}); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("diverged: %v", err)
	}
	// Another conversation placed but not yet made, open in agy.
	const other = "99999999-9999-4999-8999-999999999999"
	data, _ := dst.Get(toGemini + "/hopsesh/antigravity/sessions/" + convUncached + ".jsonl")
	data = bytes.ReplaceAll(data, []byte(convUncached), []byte(other))
	dst.Put(toGemini+"/hopsesh/antigravity/sessions/"+other+".jsonl", data, time.Now())
	lock := toGemini + "/antigravity-cli/presence/" + other + ".lock"
	dst.Put(lock, nil, time.Now())
	dst.LocksHeld[lock] = true
	dst.LockHolders[lock] = []int{77}
	okey := agent.SessionKey{Agent: id, Session: other}
	if err := m.AfterInstall(ctx, th, tin, okey, agent.Placement{Key: okey}); !errors.Is(err, agent.ErrLive) {
		t.Fatalf("live: %v", err)
	}
	if _, ok := dst.SQLFile(toGemini + "/antigravity-cli/conversations/" + other + ".db"); ok {
		t.Fatal("made a database agy has open")
	}
}

// Where nothing reads databases (a peer's package), the placed files are the bundle.
func TestPlacedBundle(t *testing.T) {
	src, m, in := fixture(t)
	dst, tin := target(t)
	res := move(t, src, m, in, convMain, dst, tin, agent.Placement{CWD: toDir})
	h := agent.Confine(noSQL{dst}, m.Spec(), tin)
	b, err := m.Bundle(context.Background(), h, tin, agent.Summary{Key: agent.SessionKey{Agent: id, Session: convMain}})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Files) != len(res.plan.Files) {
		t.Fatalf("bundle %d files, placed %d", len(b.Files), len(res.plan.Files))
	}
	for i, f := range b.Files {
		if f.Rel != res.plan.Files[i].ToRel || f.Virtual {
			t.Errorf("file %d: %+v", i, f)
		}
	}
}

func TestCD(t *testing.T) {
	_, m, in := fixture(t)
	p, err := m.PlanChangeDir(context.Background(), nil, in, agent.Summary{Key: agent.SessionKey{Agent: id, Session: convMain}, Path: "/x", CWD: demoDir}, "/elsewhere")
	if err != nil || len(p.Blockers) != 1 || !strings.Contains(p.Blockers[0], "agy -r "+convMain+" --add-dir /elsewhere") {
		t.Fatalf("%+v, %v", p, err)
	}
}

func TestSafeRel(t *testing.T) {
	for rel, ok := range map[string]bool{
		"antigravity-cli/brain/x/a.md":              true,
		"antigravity/annotations/x.pbtxt":           true,
		"hopsesh/antigravity/sessions/x.jsonl":      true,
		"antigravity-cli/conversations/x.db":        false,
		"antigravity-cli/brain/../../config/x.json": false,
		"/etc/passwd":                                   false,
		"config/projects/p.json":                        false,
		"antigravity-cli/annotations/sub/x.pbtxt":       false,
		"antigravity-cli/conversation_summaries.db":     false,
		path.Join("antigravity-ide", "brain", "y", "z"): true,
	} {
		if safeRel(rel) != ok {
			t.Errorf("%s: %v", rel, !ok)
		}
	}
}

func keys(m map[string][]byte) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// A run that fails takes out the subagents' databases it made.
func TestAfterInstallCleansUp(t *testing.T) {
	src, m, in := fixture(t)
	dst, tin := target(t)
	move(t, src, m, in, convMain, dst, tin, agent.Placement{CWD: toDir})
	ctx := context.Background()
	th := confined(dst, m, tin)
	child := toGemini + "/antigravity-cli/conversations/" + convChild + ".db"
	if err := dst.SQL().(agent.SQLMaker).RemoveDB(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err := dst.ExecSQL(toGemini+"/antigravity-cli/conversations/"+convMain+".db", `UPDATE steps SET status = 9 WHERE idx = 0`); err != nil {
		t.Fatal(err)
	}
	key := agent.SessionKey{Agent: id, Session: convMain}
	if err := m.AfterInstall(ctx, th, tin, key, agent.Placement{Key: key}); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("diverged: %v", err)
	}
	if _, ok := dst.SQLFile(child); ok {
		t.Fatal("the subagent's database made by the failed run is left")
	}
}

// fakeKey is a made-up value in the format of a key the core's scan finds.
const fakeKey = "sk-ant-FAKEFAKEFAKEFAKEFAKE0123456789"

// convSecret has the fake key in a prompt, a tool call's arguments, a GENERIC tool's
// output and the full output agy keeps in its brain folder.
const convSecret = "77777777-7777-4777-8777-777777777777"

func addSecret(t *testing.T, fh *agenttest.FakeHost) {
	t.Helper()
	tool := toolStep(t0 + 2)
	m := meta(t0+2).Message(4, new(pb.Builder).String(1, "call_0").String(2, "run_command"))
	tool.payload = new(pb.Builder).Varint(1, pb.StepGeneric).Varint(4, 3).Message(5, m).
		Message(140, new(pb.Builder).Message(2, new(pb.Builder).String(1, "ANTHROPIC_API_KEY="+fakeKey+"\nin "+demoDir))).Encode()
	reply := replyStep("Checking", t0+1)
	pr := new(pb.Builder).String(1, "Checking").Message(7, new(pb.Builder).String(1, "call_0").String(2, "run_command").
		String(3, `{"cmd":"curl -H 'x-api-key: `+fakeKey+`' https://example.invalid","cwd":"`+demoDir+`"}`))
	reply.payload = new(pb.Builder).Varint(1, pb.StepPlannerResponse).Varint(4, 3).Message(5, meta(t0+1).Varint(3, 2)).Message(20, pr).Encode()
	addConv(t, fh, cliDir, convSecret, 17, trajectory(demoURI, "", 0),
		[]step{userStep("Use the key "+fakeKey+" for "+demoDir, t0), reply, tool})
	brain := cliDir + "/brain/" + convSecret + "/.system_generated/steps/2/"
	fh.Put(brain+"output.txt", []byte("ANTHROPIC_API_KEY="+fakeKey+"\ncwd "+demoDir+"\n"), time.Unix(t0, 0))
}

// decoded is every text a placed conversation's database and brain files hold, with
// the step payloads checked against the schema.
func decoded(t *testing.T, dst *agenttest.FakeHost, sid string) string {
	t.Helper()
	db := toGemini + "/antigravity-cli/conversations/" + sid + ".db"
	var all bytes.Buffer
	for _, tb := range convTables {
		for _, r := range rows(t, dst, db, "SELECT * FROM "+tb.name) {
			for _, c := range tb.cols {
				switch x := r[c].(type) {
				case []byte:
					all.Write(x) // protobuf text fields are their bytes
				case string:
					all.WriteString(x)
				}
			}
		}
	}
	for _, r := range rows(t, dst, db, "SELECT step_payload FROM steps") {
		if err := pb.Check(r["step_payload"].([]byte), pb.StepMessage); err != nil {
			t.Errorf("pb.Check: %v", err)
		}
	}
	b, err := dst.FS().ReadFile(toGemini+"/antigravity-cli/brain/"+sid+"/.system_generated/steps/2/output.txt", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	all.Write(b)
	return all.String()
}

func TestMoveSecrets(t *testing.T) {
	t.Run("reported", func(t *testing.T) {
		src, m, in := fixture(t)
		addSecret(t, src)
		dst, tin := target(t)
		found := 0
		res := moveRW(t, src, m, in, convSecret, dst, tin, agent.Placement{CWD: toDir}, testRewriter{found: &found})
		// Without --redact the bytes are those of a move that scans nothing: the paths
		// rewritten, nothing else.
		dst2, tin2 := target(t)
		blind := moveRW(t, src, m, in, convSecret, dst2, tin2, agent.Placement{CWD: toDir}, testRewriter{blind: true})
		for rel, b := range blind.staged {
			if !bytes.Equal(res.staged[rel], b) {
				t.Errorf("%s differs from a move that scans nothing", rel)
			}
		}
		// The prompt (agy keeps it twice), the arguments, the tool's output, the brain
		// file, and the annotation's title (the prompt's start): once each.
		if found != 6 {
			t.Errorf("found %d likely secrets, want 6", found)
		}
		all := decoded(t, dst, convSecret)
		if n := strings.Count(all, fakeKey); n < 4 {
			t.Errorf("without --redact the key is kept: %d copies", n)
		}
		if strings.Contains(all, demoDir) {
			t.Error("an old path is left")
		}
	})
	t.Run("redacted", func(t *testing.T) {
		src, m, in := fixture(t)
		addSecret(t, src)
		dst, tin := target(t)
		found := 0
		moveRW(t, src, m, in, convSecret, dst, tin, agent.Placement{CWD: toDir}, testRewriter{found: &found, redact: true})
		if found != 6 {
			t.Errorf("found %d likely secrets, want 6", found)
		}
		all := decoded(t, dst, convSecret)
		if a, _ := dst.Get(toGemini + "/antigravity-cli/annotations/" + convSecret + ".pbtxt"); bytes.Contains(a, []byte(fakeKey)) || !bytes.Contains(a, []byte("REDACTED")) {
			t.Errorf("annotation: %q", a)
		}
		if strings.Contains(all, fakeKey) || strings.Contains(all, "sk-ant-") {
			t.Errorf("the key is left after redaction")
		}
		if n := strings.Count(all, "[REDACTED:anthropic-api-key]"); n < 4 {
			t.Errorf("%d masks", n)
		}
		if !strings.Contains(all, toDir) {
			t.Error("the paths are not rewritten")
		}
		// The reader still reads it: the prompt, masked.
		th := confined(dst, m, tin)
		l, _ := m.List(context.Background(), th, tin)
		r, err := m.Read(context.Background(), th, tin, byID(l)[convSecret], ir.Cursor{})
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Nodes) == 0 || !strings.Contains(r.Nodes[0].Text, "[REDACTED:anthropic-api-key] for "+toDir) {
			t.Errorf("read back: %+v", r.Nodes)
		}
	})
	t.Run("unreadable bytes", func(t *testing.T) {
		// A secret in bytes hopsesh cannot re-encode (a binary brain file) is counted, and
		// fails a redacting move rather than being left.
		src, m, in := fixture(t)
		addSecret(t, src)
		src.Put(cliDir+"/brain/"+convSecret+"/blob.bin", append([]byte{0, 1, 2}, fakeKey...), time.Unix(t0, 0))
		ctx := context.Background()
		h := confined(src, m, in)
		l, _ := m.List(ctx, h, in)
		s := byID(l)[convSecret]
		b, err := m.Bundle(ctx, h, in, s)
		if err != nil {
			t.Fatal(err)
		}
		dst, tin := target(t)
		p := agent.Placement{Key: s.Key, SourceID: convSecret, CWD: toDir}
		mp, err := m.PlanMove(in, tin, s, b, p)
		if err != nil {
			t.Fatal(err)
		}
		th := confined(dst, m, tin)
		for _, f := range mp.Files {
			if !strings.HasSuffix(f.From.Rel, "blob.bin") {
				continue
			}
			data, _ := h.FS().ReadFile(h.Path().Join(in.Root(f.From.Root), f.From.Rel), 1<<20)
			found := 0
			if _, err := m.RewriteFile(ctx, th, tin, f, data, p, testRewriter{found: &found}); err != nil || found != 1 {
				t.Errorf("without --redact: %v, %d found", err, found)
			}
			if _, err := m.RewriteFile(ctx, th, tin, f, data, p, testRewriter{found: &found, redact: true}); err == nil || !strings.Contains(err.Error(), "cannot redact") {
				t.Errorf("with --redact: %v", err)
			}
			return
		}
		t.Fatal("blob.bin does not move")
	})
}

func TestSecretsInUnreadableField(t *testing.T) {
	rw := testRewriter{redact: true}
	// An opaque field (a signature) is never changed: a secret in it fails redaction.
	b := new(pb.Builder).Varint(1, pb.StepPlannerResponse).Message(20, new(pb.Builder).String(1, "ok").String(4, fakeKey)).Encode()
	if err := pb.Check(b, pb.StepMessage); err != nil {
		t.Fatal(err)
	}
	if _, err := pb.Secrets(b, pb.StepMessage, "step", rw.HasSecrets, rw.Secrets); err == nil || !strings.Contains(err.Error(), "cannot redact") {
		t.Errorf("%v", err)
	}
	// Without --redact it is counted and kept.
	n := 0
	out, err := pb.Secrets(b, pb.StepMessage, "step", rw.HasSecrets, testRewriter{found: &n}.Secrets)
	if err != nil || !bytes.Equal(out, b) || n != 1 {
		t.Errorf("%v, %d", err, n)
	}
}

func TestRewriteSubagentDescriptorJSON(t *testing.T) {
	src, m, in := fixture(t)
	dst, tin := target(t)
	srcSidecar := cliDir + "/brain/" + convMain + "/.system_generated/subagents/" + convChild + ".json"
	src.Put(srcSidecar, []byte(`{"conversationId":"`+convChild+`","subagentDescriptor":{"typeName":"research","role":"Audit"},"state":"SUBAGENT_STATE_ALIVE","spawnStepIndex":2,"workspaceUris":["file://`+demoDir+`"]}`), time.Unix(t0, 0))

	// Same-machine fork keeps both copies: child IDs and workspace paths must rewrite inside subagents/*.json.
	const newID = "88888888-8888-4888-8888-888888888888"
	newChild := derivedID(newID, convChild)
	res := move(t, src, m, in, convMain, dst, tin, agent.Placement{Key: agent.SessionKey{Agent: id, Session: newID}, CWD: toDir})
	dstRel := "antigravity-cli/brain/" + newID + "/.system_generated/subagents/" + newChild + ".json"
	got, ok := res.staged[dstRel]
	if !ok {
		t.Fatalf("missing rewritten sidecar %s in %v", dstRel, keys(res.staged))
	}
	if !bytes.Contains(got, []byte(newChild)) || !bytes.Contains(got, []byte("file://"+toDir)) {
		t.Fatalf("expected child id & workspace rewritten: %s", got)
	}
	if bytes.Contains(got, []byte(convChild)) || bytes.Contains(got, []byte(demoDir)) {
		t.Fatalf("old id or dir remained in rewritten sidecar: %s", got)
	}
}

func TestMoveBetweenCLIAndDesktopApp(t *testing.T) {
	src, m, in := fixture(t)
	src.Put(cliDir+"/brain/"+convMain+"/plan.md", []byte("See "+cliDir+"/brain/"+convMain+"/out.txt in "+demoDir+"\n"), time.Unix(t0, 0))
	src.Put(cliDir+"/brain/"+convMain+"/.system_generated/subagents/"+convChild+".json", []byte(`{"conversationId":"`+convChild+`","subagentDescriptor":{"typeName":"worker","role":"Verify"},"state":"SUBAGENT_STATE_IDLE","workspaceUris":["file://`+demoDir+`"]}`), time.Unix(t0, 0))

	ctx := context.Background()
	const appID = "99999999-8888-4777-8666-555555555555"
	appChild := derivedID(appID, convChild)
	resApp := move(t, src, m, in, convMain, src, in, agent.Placement{
		Key:         agent.SessionKey{Agent: id, Session: appID},
		TargetStore: storeApp,
		CWD:         toDir,
		Title:       "Desktop copy",
	})
	for rel := range resApp.staged {
		if strings.HasPrefix(rel, storeCLI+"/") {
			t.Fatalf("staged file remained under cli store: %s", rel)
		}
	}
	if plan := string(resApp.staged[storeApp+"/brain/"+appID+"/plan.md"]); !strings.Contains(plan, appDir+"/brain/"+appID+"/out.txt") || !strings.Contains(plan, toDir) {
		t.Fatalf("rewritten desktop plan.md = %q", plan)
	}
	if meta := rows(t, src, appDir+"/conversations/"+appID+".db", "SELECT source FROM trajectory_meta"); len(meta) == 0 || meta[0]["source"] != int64(pb.TrajectoryCascadeClient) {
		t.Fatalf("desktop root trajectory_meta.source = %+v, want %d", meta, pb.TrajectoryCascadeClient)
	}
	if meta := rows(t, src, appDir+"/conversations/"+appChild+".db", "SELECT source FROM trajectory_meta"); len(meta) == 0 || meta[0]["source"] != int64(pb.TrajectorySubagent) {
		t.Fatalf("desktop subagent trajectory_meta.source = %+v, want %d", meta, pb.TrajectorySubagent)
	}
	trBytes := rows(t, src, appDir+"/conversations/"+appID+".db", "SELECT data FROM trajectory_metadata_blob")[0]["data"].([]byte)
	if tr, err := pb.ReadTrajectory(trBytes); err != nil || tr.ProjectID != defaultAppProject {
		t.Fatalf("desktop trajectory ProjectID = %+v, %v (want %q)", tr, err, defaultAppProject)
	}
	listed, err := m.List(ctx, confined(src, m, in), in)
	if err != nil {
		t.Fatal(err)
	}
	if got := m.SessionStoreOf(byID(listed)[agent.SessionID(appID)]); got != storeApp {
		t.Fatalf("listed desktop session store = %q, want %q", got, storeApp)
	}

	// Move back from desktop app store to agy CLI store.
	const backID = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	resCLI := move(t, src, m, in, appID, src, in, agent.Placement{
		Key:         agent.SessionKey{Agent: id, Session: backID},
		TargetStore: storeCLI,
		CWD:         demoDir,
		Title:       "Back in CLI",
	})
	if plan := string(resCLI.staged[storeCLI+"/brain/"+backID+"/plan.md"]); !strings.Contains(plan, cliDir+"/brain/"+backID+"/out.txt") || !strings.Contains(plan, demoDir) {
		t.Fatalf("rewritten cli plan.md = %q", plan)
	}
	if meta := rows(t, src, cliDir+"/conversations/"+backID+".db", "SELECT source FROM trajectory_meta"); len(meta) == 0 || meta[0]["source"] != int64(pb.TrajectoryCLI) {
		t.Fatalf("cli return trajectory_meta.source = %+v, want %d", meta, pb.TrajectoryCLI)
	}
	trBackBytes := rows(t, src, cliDir+"/conversations/"+backID+".db", "SELECT data FROM trajectory_metadata_blob")[0]["data"].([]byte)
	if tr, err := pb.ReadTrajectory(trBackBytes); err != nil || tr.ProjectID != defaultProject {
		t.Fatalf("cli return trajectory ProjectID = %+v, %v (want %q)", tr, err, defaultProject)
	}
}
