package antigravity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// Test machine: a fake machine whose gemini folder holds conversations made here, with
// made-up text and paths (never a real conversation), in the tables agy 1.5.30 creates
// (testdata/1.5.30), with the steps' protobuf encoded by package pb.

const (
	home   = "/home/u"
	gemini = home + "/.gemini"
	cliDir = gemini + "/antigravity-cli"
	appDir = gemini + "/antigravity"
)

// Conversations of the fixture.
const (
	convMain     = "11111111-1111-4111-8111-111111111111" // agy's, in the cache, renamed, with a subagent
	convChild    = "22222222-2222-4222-8222-222222222222" // a subagent of convMain
	convUncached = "33333333-3333-4333-8333-333333333333" // agy's, missing from the cache
	convFuture   = "44444444-4444-4444-8444-444444444444" // a step format hopsesh does not read
	convApp      = "55555555-5555-4555-8555-555555555555" // the desktop app's
)

const (
	t0      = 1797000000 // the fixture's first step, in Unix seconds
	demoURI = "file:///Users/alice/src/demo"
	demoDir = "/Users/alice/src/demo"
)

// fixtureDir holds the tables agy 1.5.30 creates (no rows).
const fixtureDir = "testdata/1.5.30"

func schema(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(fixtureDir + "/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// step is one row of steps.
type step struct {
	typ     int
	payload []byte
	meta    []byte
	format  int
}

func meta(sec int64) *pb.Builder {
	return new(pb.Builder).Message(1, new(pb.Builder).Varint(1, uint64(sec)).Varint(2, 0))
}

func userStep(text string, sec int64) step {
	in := new(pb.Builder).String(2, text).Message(3, new(pb.Builder).String(1, text)).String(19, "client-message")
	m := meta(sec).Varint(3, 4)
	return step{typ: pb.StepUserInput, meta: m.Encode(), payload: new(pb.Builder).Varint(1, pb.StepUserInput).Varint(4, 3).Message(5, m).Message(19, in).Encode()}
}

func replyStep(text string, sec int64, tools ...string) step {
	pr := new(pb.Builder).String(1, text).String(3, "thinking it over")
	for i, name := range tools {
		pr.Message(7, new(pb.Builder).String(1, fmt.Sprintf("call_%d", i)).String(2, name).String(3, `{"path":"`+demoDir+`/main.go"}`))
	}
	m := meta(sec).Varint(3, 2).Message(9, new(pb.Builder).Varint(1, 532).Varint(2, 900).Varint(3, 40))
	return step{typ: pb.StepPlannerResponse, meta: m.Encode(), payload: new(pb.Builder).Varint(1, pb.StepPlannerResponse).Varint(4, 3).Message(5, m).Message(20, pr).Encode()}
}

func toolStep(sec int64) step {
	m := meta(sec).Message(4, new(pb.Builder).String(1, "call_0").String(2, "read_file"))
	return step{typ: pb.StepGeneric, meta: m.Encode(), payload: new(pb.Builder).Varint(1, pb.StepGeneric).Varint(4, 3).Message(5, m).Message(140, new(pb.Builder).Message(2, new(pb.Builder).String(1, "package main"))).Encode()}
}

func trajectory(workspace, parent string, nesting int) []byte {
	b := new(pb.Builder).Message(1, new(pb.Builder).String(1, workspace).String(4, "main")).
		Message(2, new(pb.Builder).Varint(1, t0)).String(7, workspace).String(18, "default-cli-project")
	if parent != "" {
		b.String(5, parent).String(6, parent).Varint(17, uint64(nesting))
	}
	return b.Encode()
}

func generation(model string, used, window int) []byte {
	cm := new(pb.Builder).Varint(3, 532).Message(4, new(pb.Builder).Varint(2, 1200).Varint(3, 300)).String(19, model).String(21, "Gemini Test")
	if window > 0 {
		cm.Message(9, new(pb.Builder).Varint(1, 0).Message(10, new(pb.Builder).Varint(1, uint64(used)).Varint(4, uint64(window))))
	}
	return new(pb.Builder).Message(1, cm).Varint(2, 1).Encode()
}

// addConv makes a conversation's database in a store.
func addConv(t *testing.T, fh *agenttest.FakeHost, dir, sid string, source int, traj []byte, steps []step, gens ...[]byte) {
	t.Helper()
	db := dir + "/conversations/" + sid + ".db"
	fh.LoadSQL(t, db)
	exec := func(q string, args ...any) {
		t.Helper()
		if err := fh.ExecSQL(db, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(schema(t, "conversation.sql"))
	exec(`INSERT INTO trajectory_meta VALUES (?, ?, 4, ?)`, "traj-"+sid, sid, source)
	if traj != nil {
		exec(`INSERT INTO trajectory_metadata_blob (id, data) VALUES ('main', ?)`, traj)
	}
	for i, s := range steps {
		exec(`INSERT INTO steps (idx, step_type, status, has_subtrajectory, metadata, step_payload, step_format) VALUES (?, ?, 3, 0, ?, ?, ?)`,
			i, s.typ, s.meta, s.payload, s.format)
	}
	for i, g := range gens {
		exec(`INSERT INTO gen_metadata VALUES (?, ?, ?)`, i, g, len(g))
	}
}

// summaryRow adds a conversation to a store's summaries cache.
func addSummary(t *testing.T, fh *agenttest.FakeHost, dir, sid, title, preview, parent string, nesting int, status string) {
	t.Helper()
	db := dir + "/conversation_summaries.db"
	if _, ok := fh.SQLFile(db); !ok {
		fh.LoadSQL(t, db)
		if err := fh.ExecSQL(db, schema(t, "summaries.sql")); err != nil {
			t.Fatal(err)
		}
	}
	if err := fh.ExecSQL(db, `INSERT INTO conversation_summaries (conversation_id, title, preview, step_count, last_modified_time,
		workspace_uris, status, source, project_id, parent_conversation_id, nesting_depth, last_user_input_time, app_data_dir)
		VALUES (?, ?, ?, 2, '2026-12-14 10:18:49.452799+00:00', ?, ?, 'CLI', 'default-cli-project', ?, ?, '2026-12-14 10:18:40+00:00', 'antigravity-cli')`,
		sid, title, preview, `["`+demoURI+`"]`, status, parent, nesting); err != nil {
		t.Fatal(err)
	}
	if err := fh.ExecSQL(db, `INSERT INTO conversations_fts (conversation_id, title, user_body) VALUES (?, ?, ?)`, sid, title, preview); err != nil {
		t.Fatal(err)
	}
}

// fixture is the test machine: agy 1.5.30 and the conversations above.
func fixture(t *testing.T) (*agenttest.FakeHost, *Module, agent.Install) {
	t.Helper()
	fh := agenttest.NewFakeHost(home)
	fh.AddBinary(binName, "1.5.30")
	addConv(t, fh, cliDir, convMain, 17, trajectory(demoURI, "", 0), []step{
		userStep("Fix the failing build please", t0),
		replyStep("Looking at the build.", t0+5, "read_file", "run_command"),
		toolStep(t0 + 6),
		userStep("Now add a test", t0+60),
		replyStep("Added a test in main_test.go.", t0+70, "edit_file"),
	}, generation("gemini-test-model", 28000, 512000))
	addSummary(t, fh, cliDir, convMain, "Fix the failing build please", "Fix the failing build please", "", 0, "CASCADE_RUN_STATUS_RUNNING")
	fh.Put(cliDir+"/annotations/"+convMain+".pbtxt", []byte("tags: \"work\"\ntitle: \"Build fix\"\narchived: false\n"), time.Unix(t0, 0))

	addConv(t, fh, cliDir, convChild, 16, trajectory(demoURI, convMain, 1), []step{userStep("Run the tests", t0+7), replyStep("All pass.", t0+8)})
	addSummary(t, fh, cliDir, convChild, "Run the tests", "Run the tests", convMain, 1, "CASCADE_RUN_STATUS_IDLE")

	addConv(t, fh, cliDir, convUncached, 17, trajectory("file:///Users/alice/src/other", "", 0), []step{
		userStep("<USER_REQUEST>\nExplain the parser\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nnone\n</ADDITIONAL_METADATA>", t0+100),
		replyStep("It reads tokens.", t0+110),
	})

	future := userStep("From a newer Antigravity", t0+200)
	future.format = 1
	addConv(t, fh, cliDir, convFuture, 17, trajectory(demoURI, "", 0), []step{future})
	addSummary(t, fh, cliDir, convFuture, "Newer format", "From a newer Antigravity", "", 0, "CASCADE_RUN_STATUS_IDLE")

	addConv(t, fh, appDir, convApp, 18, trajectory(demoURI, "", 0), []step{userStep("Plan the release", t0+300), replyStep("Here is a plan.", t0+310)},
		generation("gemini-test-model", 0, 0))
	addSummary(t, fh, appDir, convApp, "Release plan", "Plan the release", "", 0, "CASCADE_RUN_STATUS_IDLE")

	m := New()
	in, err := m.Detect(context.Background(), fh)
	if err != nil {
		t.Fatal(err)
	}
	return fh, m, in
}

func confined(fh agent.Host, m *Module, in agent.Install) agent.Host {
	return agent.Confine(fh, m.Spec(), in)
}

func byID(l agent.Listing) map[agent.SessionID]agent.Summary {
	out := map[agent.SessionID]agent.Summary{}
	for _, s := range l.Sessions {
		out[s.Key.Session] = s
	}
	return out
}

func TestDetect(t *testing.T) {
	fh, m, in := fixture(t)
	if !in.Present || in.Version != "1.5.30" || in.Root(rootGemini) != gemini || in.NativeDefaultRoot != gemini {
		t.Fatalf("%+v", in)
	}
	// ~/.gemini alone is Gemini CLI's.
	bare := agenttest.NewFakeHost(home)
	bare.Put(gemini+"/settings.json", []byte("{}"), time.Now())
	if in, _ := m.Detect(context.Background(), bare); in.Present {
		t.Fatal("a gemini folder without Antigravity's stores is Antigravity")
	}
	// hopsesh's variable moves the folder, and makes it no default one.
	fh.SetEnv(envGeminiDir, "/data/gemini")
	fh.Put("/data/gemini/antigravity/conversations/.keep", nil, time.Now())
	in, _ = m.Detect(context.Background(), fh)
	if !in.Present || in.Root(rootGemini) != "/data/gemini" || in.NativeDefaultRoot != "" {
		t.Fatalf("%+v", in)
	}
}

// darwin is the fake machine as a Mac.
type darwin struct{ *agenttest.FakeHost }

func (d darwin) Facts() agent.Facts {
	f := d.FakeHost.Facts()
	f.OS = "darwin"
	return f
}

func TestDetectDesktop(t *testing.T) {
	fh := agenttest.NewFakeHost(home)
	plist := `<plist><dict><key>CFBundleIdentifier</key><string>com.google.antigravity</string>
<key>CFBundleShortVersionString</key><string>2.40.1</string></dict></plist>`
	fh.Put(home+"/Applications/Antigravity.app/Contents/Info.plist", []byte(plist), time.Now())
	in, err := New().Detect(context.Background(), darwin{fh})
	if err != nil {
		t.Fatal(err)
	}
	if in.Desktop != home+"/Applications/Antigravity.app" || in.DesktopVersion != "2.40.1" {
		t.Fatalf("%+v", in)
	}
}

func TestVersionGate(t *testing.T) {
	for _, c := range []struct {
		cli, app string
		ok       bool
	}{
		{"1.5.30", "", true}, {"1.5.0", "", true}, {"2.0.0", "", true}, {"", "", true},
		{"1.4.9", "", false}, {"", "2.39.0", false}, {"", "2.40.0", true},
		{"1.4.0", "2.41.0", true}, {"1.6.0", "2.10.0", true}, {"1.4.0", "2.10.0", false},
	} {
		err := versionGate(agent.Install{Version: c.cli, DesktopVersion: c.app})
		var ve *agent.VersionError
		if (err == nil) != c.ok || (err != nil && (!errors.As(err, &ve) || !ve.Blocking)) {
			t.Errorf("agy %q app %q: %v", c.cli, c.app, err)
		}
	}
	fh, m, in := fixture(t)
	in.Version = "1.4.2"
	if _, err := m.List(context.Background(), confined(fh, m, in), in); err == nil {
		t.Fatal("an agy older than 1.5 was listed")
	}
}

func TestList(t *testing.T) {
	fh, m, in := fixture(t)
	l, err := m.List(context.Background(), confined(fh, m, in), in)
	if err != nil {
		t.Fatal(err)
	}
	got := byID(l)
	if len(got) != 4 {
		t.Fatalf("listed %d conversations: %v", len(got), got)
	}
	if _, ok := got[convChild]; ok {
		t.Fatal("a subagent's conversation was listed")
	}
	s := got[convMain]
	if s.Title != "Build fix" || s.TitleSource != "custom" || s.Subagents != 1 || s.Size != 4 || s.CWD != demoDir ||
		s.GitBranch != "main" || s.LastPrompt != "Now add a test" || s.Path != gemini+"/hopsesh/antigravity/sessions/"+convMain+".jsonl" ||
		len(s.Kinds) != 0 || s.Key.Agent != id {
		t.Fatalf("main: %+v", s)
	}
	// The cache's time is newer than the steps'.
	if want := summaryTime("2026-12-14 10:18:49.452799+00:00"); !s.LastActivity.Equal(want) {
		t.Fatalf("main's last activity %v, want %v", s.LastActivity, want)
	}
	s = got[convUncached]
	if s.Title != "Explain the parser" || s.TitleSource != "prompt" || s.CWD != "/Users/alice/src/other" || s.Size != 2 ||
		!s.LastActivity.Equal(time.Unix(t0+110, 0).UTC()) {
		t.Fatalf("uncached: %+v", s)
	}
	s = got[convApp]
	if s.Title != "Release plan" || s.TitleSource != "generated" || len(s.Kinds) != 1 || s.Kinds[0] != kindApp {
		t.Fatalf("app: %+v", s)
	}
	// A newer format is listed, from the cache, and noted.
	s = got[convFuture]
	if s.Title != "Newer format" || s.Size != 0 {
		t.Fatalf("future: %+v", s)
	}
	if len(l.Errors) != 1 || !errors.Is(l.Errors[0].Err, errFormat) || !strings.HasSuffix(l.Errors[0].Path, convFuture+".db") {
		t.Fatalf("errors: %v", l.Errors)
	}
	// Newest first.
	if l.Sessions[0].Key.Session != convMain {
		t.Fatalf("order: %v", l.Sessions[0].Key)
	}
	// The full-text index was never read.
	for _, r := range fh.SQLReads() {
		if strings.Contains(r, "fts") {
			t.Fatalf("read %s", r)
		}
	}
}

// agy 1.5.30 makes the summaries cache without conversation_parents, and adds it only some
// starts later: such a cache is still read (titles, the subagent left out by its row).
func TestListCacheWithoutParents(t *testing.T) {
	fh, m, in := fixture(t)
	if err := fh.ExecSQL(cliDir+"/conversation_summaries.db", `DROP TABLE conversation_parents`); err != nil {
		t.Fatal(err)
	}
	l, err := m.List(context.Background(), confined(fh, m, in), in)
	if err != nil {
		t.Fatal(err)
	}
	got := byID(l)
	if _, ok := got[convChild]; ok {
		t.Fatal("a subagent's conversation was listed")
	}
	if s := got[convFuture]; s.Title != "Newer format" {
		t.Fatalf("the cache was not read: %+v", s)
	}
	if s := got[convMain]; s.Subagents != 1 {
		t.Fatalf("main: %+v", s)
	}
}

// A listed conversation is read once while its files stay the same.
func TestListCache(t *testing.T) {
	fh, m, in := fixture(t)
	h := confined(fh, m, in)
	cache := map[string]agent.Summary{}
	parsed := 0
	ctx := agent.WithListingHooks(context.Background(), agent.ListingHooks{
		Load: func(p, sig string) (*agent.Summary, bool) {
			s, ok := cache[p+"\x00"+sig]
			return &s, ok
		},
		Save: func(p, sig string, s *agent.Summary) { parsed++; cache[p+"\x00"+sig] = *s },
	})
	if _, err := m.List(ctx, h, in); err != nil {
		t.Fatal(err)
	}
	first := parsed
	if first != 2 { // convMain and convApp; the uncached and unreadable ones are never kept
		t.Fatalf("kept %d summaries", first)
	}
	if _, err := m.List(ctx, h, in); err != nil || parsed != first {
		t.Fatalf("a second listing parsed again (%d, %v)", parsed, err)
	}
	// A renamed conversation's annotation changes its signature.
	fh.Put(cliDir+"/annotations/"+convMain+".pbtxt", []byte("title: \"Another\"\n"), time.Unix(t0+1, 0))
	l, err := m.List(ctx, h, in)
	if err != nil || parsed != first+1 || byID(l)[convMain].Title != "Another" {
		t.Fatalf("after a rename: %d %v %q", parsed, err, byID(l)[convMain].Title)
	}
}

// A machine without SQL lists nothing, and says so when it has conversations: the
// databases are never read another way. A peer's package has none, which is no error.
type noSQL struct{ agent.Host }

func TestListWithoutSQL(t *testing.T) {
	fh, m, in := fixture(t)
	l, err := m.List(context.Background(), confined(noSQL{fh}, m, in), in)
	if !errors.Is(err, agent.ErrUnsupported) || len(l.Sessions) != 0 {
		t.Fatalf("with conversations it cannot read: %v %v", l, err)
	}
	fh = agenttest.NewFakeHost(home)
	fh.Put(cliDir+"/conversations/notes.txt", nil, time.Unix(t0, 0))
	if l, err := m.List(context.Background(), confined(noSQL{fh}, m, in), in); err != nil || len(l.Sessions) != 0 {
		t.Fatalf("without any: %v %v", l, err)
	}
}

func TestConfined(t *testing.T) {
	fh, m, in := fixture(t)
	h := confined(fh, m, in)
	ctx := context.Background()
	for _, p := range []string{cliDir + "/conversations/" + convMain + ".db", cliDir + "/conversation_summaries.db", gemini + "/antigravity-unified-session", appDir + "/daemon/hub_1234.json", gemini + "/config/mcp_config.json"} {
		fh.Put(p+".probe", nil, time.Now())
		if _, err := h.FS().ReadFile(p, 1<<20); !errors.Is(err, agent.ErrDenied) {
			t.Errorf("%s was read: %v", p, err)
		}
	}
	sq, _ := agent.HostSQL(h)
	if _, err := sq.Query(ctx, cliDir+"/conversation_summaries.db", `SELECT * FROM conversations_fts`); err == nil {
		t.Fatal("the full-text index was read")
	}
	if _, err := sq.Query(ctx, cliDir+"/conversation_summaries.db", `SELECT * FROM search_schema_version`); !errors.Is(err, agent.ErrDenied) {
		t.Fatal("a table off the list was read")
	}
	if _, err := sq.Query(ctx, cliDir+"/conversations/"+convMain+".db", `SELECT user_version FROM pragma_user_version()`); err != nil {
		t.Fatal(err)
	}
}

func TestPreview(t *testing.T) {
	fh, m, in := fixture(t)
	h := confined(fh, m, in)
	s := agent.Summary{Key: agent.SessionKey{Agent: id, Session: convMain}}
	p, err := m.Preview(context.Background(), h, in, s, 2)
	if err != nil {
		t.Fatal(err)
	}
	if p.First == nil || p.First.Text != "Fix the failing build please" || !p.More {
		t.Fatalf("%+v", p)
	}
	var roles []string
	for _, it := range p.Items {
		roles = append(roles, string(it.Role))
	}
	// A reply's text comes before the tools it calls.
	if strings.Join(roles, " ") != "user agent tools" || p.Items[0].Text != "Now add a test" || p.Items[1].Text != "Added a test in main_test.go." ||
		p.Items[2].Tools[ir.ToolEdit] != 1 {
		t.Fatalf("items %v: %+v", roles, p.Items)
	}
	p, err = m.Preview(context.Background(), h, in, agent.Summary{Key: agent.SessionKey{Agent: id, Session: convMain}}, 10)
	if err != nil || p.More || len(p.Items) != 6 || p.Items[2].Tools[ir.ToolRead] != 1 || p.Items[2].Tools[ir.ToolExecute] != 1 {
		t.Fatalf("%+v %v", p, err)
	}
	// Antigravity's wrapper around a prompt is not shown.
	p, err = m.Preview(context.Background(), h, in, agent.Summary{Key: agent.SessionKey{Agent: id, Session: convUncached}}, 4)
	if err != nil || p.First == nil || p.First.Text != "Explain the parser" || p.Items[0].Text != "Explain the parser" {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := m.Preview(context.Background(), h, in, agent.Summary{Key: agent.SessionKey{Agent: id, Session: convFuture}}, 4); !errors.Is(err, errFormat) {
		t.Fatalf("a newer format was previewed: %v", err)
	}
	if _, err := m.Preview(context.Background(), h, in, agent.Summary{Key: agent.SessionKey{Agent: id, Session: "nope"}}, 4); !errors.Is(err, agent.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestRename(t *testing.T) {
	fh, m, in := fixture(t)
	h := confined(fh, m, in)
	ctx := context.Background()
	rename := func(sid, title string) error {
		return m.Rename(ctx, h, in, agent.Summary{Key: agent.SessionKey{Agent: id, Session: agent.SessionID(sid)}}, title)
	}
	if err := rename(convMain, `Say "hi" \ there`); err != nil {
		t.Fatal(err)
	}
	b, _ := fh.Get(cliDir + "/annotations/" + convMain + ".pbtxt")
	if string(b) != "tags: \"work\"\ntitle: \"Say \\\"hi\\\" \\\\ there\"\narchived: false\n" {
		t.Fatalf("%q", b)
	}
	if got, _, _, _ := annotationTitle(b); got != `Say "hi" \ there` {
		t.Fatalf("%q", got)
	}
	// A conversation without an annotation gets one.
	if err := rename(convUncached, "Parser notes"); err != nil {
		t.Fatal(err)
	}
	if b, _ := fh.Get(cliDir + "/annotations/" + convUncached + ".pbtxt"); string(b) != "title: \"Parser notes\"\n" {
		t.Fatalf("%q", b)
	}
	l, _ := m.List(ctx, h, in)
	if s := byID(l)[convUncached]; s.Title != "Parser notes" || s.TitleSource != "custom" {
		t.Fatalf("%+v", s)
	}
	// An open conversation is not renamed, nor one in a format hopsesh does not read.
	lock := appDir + "/presence/" + convApp + ".lock"
	fh.Put(lock, nil, time.Now())
	fh.LocksHeld[lock] = true
	writes := len(fh.Writes)
	if err := rename(convApp, "Mine"); !errors.Is(err, agent.ErrLive) {
		t.Fatalf("got %v", err)
	}
	if err := rename(convFuture, "Mine"); !errors.Is(err, agent.ErrUnsupported) || !errors.Is(err, errFormat) {
		t.Fatalf("got %v", err)
	}
	if err := rename(convMain, "bad\ntitle"); err == nil {
		t.Fatal("a title with a line break was set")
	}
	if len(fh.Writes) != writes {
		t.Fatalf("written: %v", fh.Writes[writes:])
	}
}

func TestAnnotationTitle(t *testing.T) {
	for in, want := range map[string]string{
		`title: "A"`:                                    "A",
		"tags: \"x\"\ntitle:'it\\'s'\n":                 "it's",
		`title: "a" "b"`:                                "ab",
		"# title: \"no\"\ntitle: \"yes\"":               "yes",
		`meta { title: "inner" } title: "outer"`:        "outer",
		`meta { title: "inner" }`:                       "",
		`title: "caf\303\251 é"`:                        "café é",
		"title: \"one\"\ntitle: \"two\"\n":              "two",
		`pinned: true archived: false tags: ["a", "b"]`: "",
		`title: 'say \"hi\" and "bye"'`:                 `say "hi" and "bye"`,
		`title: "it\'s 'here'"`:                         "it's 'here'",
		`title: '\\'`:                                   `\`,
		`title: "\x41\101\u00e9"`:                       "AAé",
	} {
		got, _, _, err := annotationTitle([]byte(in))
		if err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	if _, _, _, err := annotationTitle([]byte(`title: "open`)); err == nil {
		t.Error("an unended string read")
	}
	out, err := withTitle([]byte("meta { title: \"inner\" }\npinned: true"), "New")
	if err != nil || string(out) != "meta { title: \"inner\" }\npinned: true\ntitle: \"New\"\n" {
		t.Fatalf("%q %v", out, err)
	}
	out, _ = withTitle([]byte("title: \"x\" # old\n"), "tab\there")
	if string(out) != "title: \"tab\\there\" # old\n" {
		t.Fatalf("%q", out)
	}
}

func TestLive(t *testing.T) {
	fh, m, in := fixture(t)
	h := confined(fh, m, in)
	ctx := context.Background()
	held, free := cliDir+"/presence/"+convMain+".lock", appDir+"/presence/"+convApp+".lock"
	fh.Put(held, nil, time.Now())
	fh.Put(free, nil, time.Now())
	fh.LocksHeld[held] = true
	fh.LockHolders[held] = []int{4242}
	ids := []agent.SessionID{convMain, convApp, convUncached}
	got, err := m.Live(ctx, h, in, ids)
	if err != nil {
		t.Fatal(err)
	}
	if g := got[convMain]; g.State != agent.Live || g.PID != 4242 || len(g.Procs) != 1 || g.App || g.Status != "working" {
		t.Fatalf("main: %+v", g)
	}
	if got[convApp].State != agent.Ended || got[convUncached].State != agent.Ended {
		t.Fatalf("%+v", got)
	}
	if len(fh.Probed) != 0 {
		t.Fatalf("a presence lock was probed: %v", fh.Probed)
	}
	// A machine that cannot name a file's openers is probed, for a moment.
	fh.NoOpeners = true
	fh.LocksHeld[free] = true
	got, err = m.Live(ctx, h, in, ids)
	if err != nil {
		t.Fatal(err)
	}
	if g := got[convApp]; g.State != agent.Live || !g.App || g.Status != "idle" || len(fh.Probed) != 2 {
		t.Fatalf("app: %+v (probed %v)", g, fh.Probed)
	}
}

// A CLI conversation held open by the app's language server (or the app) is the app's:
// it is known by its name or its arguments. agy, and a language server agy's store is
// opened by, are not.
func TestLiveAppProcesses(t *testing.T) {
	fh, m, in := fixture(t)
	h := confined(fh, m, in)
	held := cliDir + "/presence/" + convMain + ".lock"
	fh.Put(held, nil, time.Now())
	fh.LocksHeld[held] = true
	fh.LockHolders[held] = []int{4242, 4343}
	fh.PIDs[4242], fh.PIDs[4343] = true, true
	fh.PIDNames[4242], fh.PIDNames[4343] = "agy", "language_server"
	fh.PIDCommands = map[int]string{4242: "/Users/u/.local/bin/agy -r " + convMain,
		4343: "/Applications/Antigravity.app/Contents/Resources/bin/language_server --standalone --subclient_type hub --app_data_dir antigravity"}
	got, err := m.Live(context.Background(), h, in, []agent.SessionID{convMain})
	if err != nil {
		t.Fatal(err)
	}
	g := got[convMain]
	if g.State != agent.Live || !g.App || len(g.Procs) != 2 || g.Procs[0].App || !g.Procs[1].App {
		t.Fatalf("%+v", g)
	}
}

func TestLiveDeduplicatesInheritedAppOpeners(t *testing.T) {
	fh, m, in := fixture(t)
	h := confined(fh, m, in)
	ctx := context.Background()

	appLock := appDir + "/presence/" + convApp + ".lock"
	fh.Put(appLock, nil, time.Now())
	fh.LocksHeld[appLock] = true
	fh.LockHolders[appLock] = []int{5101, 5102, 5103}
	fh.PIDs[5101], fh.PIDs[5102], fh.PIDs[5103] = true, true, true
	fh.PIDNames[5101] = "Antigravity"
	fh.PIDNames[5102] = "Antigravity Help"
	fh.PIDNames[5103] = "language_server"
	fh.PIDCommands = map[int]string{
		5101: "/Applications/Antigravity.app/Contents/MacOS/Antigravity",
		5102: "/Applications/Antigravity.app/Contents/Frameworks/Antigravity Helper.app/Contents/MacOS/Antigravity Helper",
		5103: "/Applications/Antigravity.app/Contents/Resources/bin/language_server --app_data_dir antigravity",
	}

	got, err := m.Live(ctx, h, in, []agent.SessionID{convApp})
	if err != nil {
		t.Fatal(err)
	}
	g := got[convApp]
	if g.State != agent.Live || !g.App || len(g.Procs) != 1 || !g.Procs[0].App {
		t.Fatalf("expected 1 deduplicated app proc, got %+v", g)
	}

	// Separate locks held across CLI and App stores still aggregate both places.
	cliLock := cliDir + "/presence/" + convApp + ".lock"
	fh.Put(cliLock, nil, time.Now())
	fh.LocksHeld[cliLock] = true
	fh.LockHolders[cliLock] = []int{6101}
	fh.PIDs[6101] = true
	fh.PIDNames[6101] = "agy"
	fh.PIDCommands[6101] = "/Users/u/.local/bin/agy -r " + convApp

	got, err = m.Live(ctx, h, in, []agent.SessionID{convApp})
	if err != nil {
		t.Fatal(err)
	}
	g = got[convApp]
	if g.State != agent.Live || !g.App || len(g.Procs) != 2 {
		t.Fatalf("expected 2 procs across separate store locks, got %+v", g)
	}
}

func TestLiveIgnoresHopseshProcessOnLock(t *testing.T) {
	fh, m, in := fixture(t)
	h := confined(fh, m, in)
	ctx := context.Background()

	cliLock := cliDir + "/presence/" + convMain + ".lock"
	fh.Put(cliLock, nil, time.Now())
	fh.LocksHeld[cliLock] = true
	fh.LockHolders[cliLock] = []int{84016}
	fh.PIDs[84016] = true
	fh.PIDNames[84016] = "hopsesh"
	fh.PIDCommands = map[int]string{
		84016: "/Applications/hopsesh.app/Contents/MacOS/hopsesh",
	}

	got, err := m.Live(ctx, h, in, []agent.SessionID{convMain})
	if err != nil {
		t.Fatal(err)
	}
	if g := got[convMain]; g.State != agent.Ended || len(g.Procs) != 0 {
		t.Fatalf("expected hopsesh-only lock to report Ended, got %+v", g)
	}
}

func TestAppProcess(t *testing.T) {
	for _, c := range []struct {
		name, command string
		want          bool
	}{
		{"Antigravity", "/Applications/Antigravity.app/Contents/MacOS/Antigravity", true},
		{"Antigravity Help", "", true}, // "Antigravity Helper (Renderer)", cut by macOS
		{"language_server", "/opt/x/language_server --standalone --subclient_type hub", true},
		{"language_server", "/opt/x/language_server --app_data_dir=antigravity", true},
		{"", "/opt/x/language_server --app_data_dir antigravity --http_server_port 0", true},
		{"language_server", "/x/Antigravity.app/Contents/Resources/bin/language_server", true},
		{"language_server", "/opt/x/language_server --app_data_dir antigravity-cli", false},
		{"language_server", "", false},
		{"agy", "/Users/u/.local/bin/agy -r 1", false},
		{"agy", "", false},
		{"zsh", "zsh --app_data_dir antigravity", false},
	} {
		if got := appProcess(c.name, c.command); got != c.want {
			t.Errorf("appProcess(%q, %q) = %v, want %v", c.name, c.command, got, c.want)
		}
	}
}

func TestContextCapacity(t *testing.T) {
	fh, m, in := fixture(t)
	h := confined(fh, m, in)
	ctx := context.Background()
	c, err := m.ContextCapacity(ctx, h, in, &agent.Summary{Key: agent.SessionKey{Agent: id, Session: convMain}})
	if err != nil || c.Window != 512000 || c.Existing != 28300 || c.Model != "gemini-test-model" || c.Unknown {
		t.Fatalf("%+v %v", c, err)
	}
	c, _ = m.ContextCapacity(ctx, h, in, &agent.Summary{Key: agent.SessionKey{Agent: id, Session: convApp}})
	if c.Window != 1_048_576 || c.Existing != 1500 || c.Unknown {
		t.Fatalf("app: %+v", c)
	}
	for _, s := range []*agent.Summary{{Key: agent.SessionKey{Agent: id, Session: convUncached}}, nil} {
		c, err = m.ContextCapacity(ctx, h, in, s)
		if err != nil || c.Window != ir.FallbackWindow || c.Unknown != (s != nil) {
			t.Fatalf("%v: %+v %v", s, c, err)
		}
	}
}

func TestSessionStamp(t *testing.T) {
	fh, m, in := fixture(t)
	h := confined(fh, m, in)
	ctx := context.Background()
	a, err := m.SessionStamp(ctx, h, in, convMain)
	if err != nil || !strings.HasPrefix(string(a), "steps1:5:4:") {
		t.Fatalf("%q %v", a, err)
	}
	s := userStep("One more thing", t0+500)
	if err := fh.ExecSQL(cliDir+"/conversations/"+convMain+".db", `INSERT INTO steps (idx, step_type, status, metadata, step_payload) VALUES (5, 14, 3, ?, ?)`, s.meta, s.payload); err != nil {
		t.Fatal(err)
	}
	if b, _ := m.SessionStamp(ctx, h, in, convMain); b == a {
		t.Fatal("a new step left the stamp")
	}
	if err := fh.ExecSQL(cliDir+"/conversations/"+convMain+".db", `UPDATE steps SET status = 2 WHERE idx = 5`); err != nil {
		t.Fatal(err)
	}
	b, _ := m.SessionStamp(ctx, h, in, convMain)
	if c, _ := m.SessionStamp(ctx, h, in, convMain); b != c {
		t.Fatal("a stamp changed with nothing")
	}
	if _, err := m.SessionStamp(ctx, h, in, "99999999-9999-4999-8999-999999999999"); !errors.Is(err, agent.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	if _, err := m.SessionStamp(ctx, h, in, "../../etc/passwd"); !errors.Is(err, agent.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestResume(t *testing.T) {
	fh, m, in := fixture(t)
	key := agent.SessionKey{Agent: id, Session: convMain}
	c := m.Resume(in, key, agent.Placement{CWD: demoDir}, agent.ResumeOptions{})
	if strings.Join(c.Argv, " ") != "agy -r "+convMain || c.Dir != demoDir {
		t.Fatalf("%+v", c)
	}
	other := in
	other.Roots = map[string]string{rootGemini: "/data/gemini"}
	other.NativeDefaultRoot = ""
	if c := m.Resume(other, key, agent.Placement{CWD: demoDir}, agent.ResumeOptions{}); strings.Join(c.Argv, " ") != "agy --gemini_dir=/data/gemini -r "+convMain {
		t.Fatalf("%+v", c)
	}
	h := confined(fh, m, in)
	ctx := context.Background()
	if c, err := m.ResumeOn(ctx, h, in, key, agent.Placement{CWD: demoDir}, agent.ResumeOptions{}); err != nil || c.Argv[0] != binName {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := m.ResumeOn(ctx, h, in, agent.SessionKey{Agent: id, Session: convApp}, agent.Placement{CWD: demoDir}, agent.ResumeOptions{}); !errors.Is(err, agent.ErrUnsupported) {
		t.Fatalf("an app conversation resumed in agy: %v", err)
	}
	if _, err := m.ResumeOn(ctx, h, in, key, agent.Placement{CWD: demoDir}, agent.ResumeOptions{App: true}); !errors.Is(err, agent.ErrUnsupported) {
		t.Fatalf("got %v", err)
	}
}

func TestSessionWatchPaths(t *testing.T) {
	_, m, in := fixture(t)
	paths := m.SessionWatchPaths(in, agent.PosixPath{})
	joined := strings.Join(paths, "\n")
	for _, want := range []string{cliDir + "/conversations", appDir + "/annotations", cliDir + "/presence", gemini + "/hopsesh/antigravity"} {
		if !strings.Contains(joined, want+"\n") && !strings.HasSuffix(joined, want) {
			t.Errorf("no %s in %v", want, paths)
		}
	}
	if strings.Contains(joined, "/brain") || strings.Contains(joined, "/logs") {
		t.Errorf("watches %v", paths)
	}
}

func TestToolKinds(t *testing.T) {
	for name, want := range map[string]ir.ToolKind{
		"read_file": ir.ToolRead, "edit_file": ir.ToolEdit, "write_file": ir.ToolEdit, "run_command": ir.ToolExecute,
		"search_web": ir.ToolFetch, "invoke_subagent": ir.ToolSubagent, "swarm_start": ir.ToolSubagent,
		"manage_task": ir.ToolPlan, "ask_question": ir.ToolOther,
	} {
		if got := toolKind(name); got != want {
			t.Errorf("%s: %s", name, got)
		}
	}
}

func TestStoreSelectorAndDesktopKind(t *testing.T) {
	src, m, in := fixture(t)
	opts := m.StoreOptions(in)
	seen := map[string]bool{}
	for _, o := range opts {
		seen[o.ID] = true
	}
	if !seen[storeCLI] || !seen[storeApp] {
		t.Fatalf("StoreOptions = %+v, want %q and %q", opts, storeCLI, storeApp)
	}
	if got := m.TargetStoreFor(in, true, ""); got != storeApp {
		t.Fatalf("TargetStoreFor(app=true) = %q, want %q", got, storeApp)
	}
	if got := m.TargetStoreFor(in, false, storeApp); got != storeApp {
		t.Fatalf("TargetStoreFor(targetStore=app) = %q, want %q", got, storeApp)
	}
	kinds := map[string]bool{}
	for _, k := range m.Spec().Kinds {
		kinds[k.ID] = true
	}
	if !kinds[kindApp] || !kinds[kindIDE] {
		t.Fatalf("Spec().Kinds = %+v, want %q and %q", m.Spec().Kinds, kindApp, kindIDE)
	}

	listed, err := m.List(context.Background(), confined(src, m, in), in)
	if err != nil {
		t.Fatal(err)
	}
	sApp, ok := byID(listed)[convApp]
	if !ok {
		t.Fatalf("convApp missing from list")
	}
	if got := m.SessionStoreOf(sApp); got != storeApp {
		t.Fatalf("SessionStoreOf(convApp) = %q, want %q", got, storeApp)
	}
	if len(sApp.Kinds) != 1 || sApp.Kinds[0] != kindApp {
		t.Fatalf("convApp.Kinds = %v, want [%q]", sApp.Kinds, kindApp)
	}
	if cmd := m.Resume(in, sApp.Key, agent.Placement{CWD: demoDir, TargetStore: storeApp}, agent.ResumeOptions{}); len(cmd.Argv) != 0 {
		t.Fatalf("Resume for desktop store returned command %+v, want empty", cmd)
	}
	if _, err := m.ResumeOn(context.Background(), confined(src, m, in), in, sApp.Key, agent.Placement{CWD: demoDir}, agent.ResumeOptions{}); !errors.Is(err, agent.ErrUnsupported) {
		t.Fatalf("ResumeOn(convApp) err = %v, want ErrUnsupported", err)
	}
}
