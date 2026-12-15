package fakeagy

import (
	"crypto/sha256"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
)

// The tables agy 1.5.30 creates: copies of agents/antigravity/testdata/1.5.30 (a test
// keeps them equal).
var (
	//go:embed conversation.sql
	conversationSQL string
	//go:embed summaries.sql
	summariesSQL string
)

// Store is one program's folder in the gemini folder.
type Store string

// The stores: agy's, the desktop app's and the IDE's.
const (
	CLI Store = "antigravity-cli"
	App Store = "antigravity"
	IDE Store = "antigravity-ide"
)

// trajectory_meta.source of each store's conversations, and of a subagent's.
var sources = map[Store]int{CLI: 17, App: 18, IDE: 18}

const subagentSource = 16

// Turn is a prompt and the reply to it. Each tool the reply calls adds a tool step after
// it, with a made-up result.
type Turn struct {
	Prompt, Reply string
	Tools         []string
	// Output is what each tool printed; "" is a made-up line.
	Output string
}

// Conversation is a made-up conversation, written the way agy 1.5.30 keeps one: its
// database (conversations/<id>.db, steps encoded by package pb), its row in the store's
// summaries cache, and its annotation when the person titled it. Text and folders are
// whatever the test says: never a real conversation's.
type Conversation struct {
	ID    string // a UUID, as Antigravity's are
	Store Store  // "" is CLI
	Dir   string // the workspace folder (absolute)
	// Branch is the workspace's git branch, as the trajectory records it.
	Branch string
	// Parent and Nesting make it a subagent's conversation, of Parent.
	Parent  string
	Nesting int
	// Title is the title Antigravity made, in the summaries cache ("": the first prompt,
	// as the cache has it when Antigravity made none). Annotation is a title the person
	// set (annotations/<id>.pbtxt).
	Title, Annotation string
	Turns             []Turn
	// Start is the first step's time; each step comes a few seconds after the one before.
	// Zero: 2026-08-01 09:00 UTC.
	Start time.Time
	Model string // "" is gemini-test-model
	// Uncached leaves it out of the summaries cache (agy rebuilds the cache lazily).
	Uncached bool
	// StepFormat is the steps' step_format: anything but 0 is a format hopsesh does not
	// read (a newer Antigravity's).
	StepFormat int
	// Status is its run status in the summaries cache ("": CASCADE_RUN_STATUS_IDLE).
	Status string
}

// DefaultStart is a conversation's first step when it gives none.
var DefaultStart = time.Date(2026, 8, 1, 9, 0, 0, 0, time.UTC)

func (c Conversation) store() Store {
	if c.Store == "" {
		return CLI
	}
	return c.Store
}

// URI is a folder as Antigravity records a workspace: a file:// URI.
func URI(dir string) string {
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p // C:/src → /C:/src
	}
	return "file://" + p
}

// step is one row of steps.
type step struct {
	typ           int
	payload, meta []byte
}

func stamp(t time.Time) *pb.Builder {
	return new(pb.Builder).Varint(1, uint64(t.Unix())).Varint(2, uint64(t.Nanosecond()))
}

func stepMeta(t time.Time, source int) *pb.Builder {
	return new(pb.Builder).Message(1, stamp(t)).Varint(3, uint64(source))
}

func userStep(text string, t time.Time) step {
	in := new(pb.Builder).String(2, text).Message(3, new(pb.Builder).String(1, text)).String(19, "client-message")
	m := stepMeta(t, 4)
	return step{typ: pb.StepUserInput, meta: m.Encode(),
		payload: new(pb.Builder).Varint(1, pb.StepUserInput).Varint(4, 3).Message(5, m).Message(19, in).Encode()}
}

func replyStep(text, dir string, t time.Time, turn int, tools []string) step {
	pr := new(pb.Builder).String(1, text).String(3, "Thinking it over.")
	for i, name := range tools {
		args, _ := json.Marshal(map[string]string{"path": filepath.ToSlash(filepath.Join(dir, "main.go"))})
		pr.Message(7, new(pb.Builder).String(1, callID(turn, i)).String(2, name).String(3, string(args)))
	}
	m := stepMeta(t, 2).Message(9, new(pb.Builder).Varint(1, 532).Varint(2, 900).Varint(3, 40))
	return step{typ: pb.StepPlannerResponse, meta: m.Encode(),
		payload: new(pb.Builder).Varint(1, pb.StepPlannerResponse).Varint(4, 3).Message(5, m).Message(20, pr).Encode()}
}

// callID is a tool call's id: agy's are unique in a conversation.
func callID(turn, i int) string { return fmt.Sprintf("call_%d_%d", turn, i) }

// toolStep is a built-in tool's result step (GENERIC), as agy 1.5.30 records one: the
// call in the step's metadata, the output in CortexStepGeneric.result.result.
func toolStep(id, name, output string, t time.Time) step {
	if output == "" {
		output = "(made-up output)"
	}
	m := stepMeta(t, 2).Message(4, new(pb.Builder).String(1, id).String(2, name))
	return step{typ: pb.StepGeneric, meta: m.Encode(),
		payload: new(pb.Builder).Varint(1, pb.StepGeneric).Varint(4, 3).Message(5, m).Message(140, new(pb.Builder).Message(2, new(pb.Builder).String(1, output))).Encode()}
}

func trajectory(c Conversation, start time.Time) []byte {
	uri := URI(c.Dir)
	b := new(pb.Builder).Message(1, new(pb.Builder).String(1, uri).String(4, c.Branch)).
		Message(2, stamp(start)).String(7, uri).String(18, "default-cli-project")
	if c.Parent != "" {
		b.String(5, c.Parent).String(6, c.Parent).Varint(17, uint64(max(c.Nesting, 1)))
	}
	return b.Encode()
}

func generation(model string) []byte {
	cm := new(pb.Builder).Varint(3, 532).Message(4, new(pb.Builder).Varint(2, 1200).Varint(3, 300)).
		String(19, model).String(21, "Gemini Test").
		Message(9, new(pb.Builder).Varint(1, 0).Message(10, new(pb.Builder).Varint(1, 28000).Varint(4, 1048576)))
	return new(pb.Builder).Message(1, cm).Varint(2, 1).Encode()
}

// TrajectoryID is the trajectory id the stand-in gives a conversation: a UUID of its own,
// as agy's are, not made from the conversation id in any way a reader of it could see.
func TrajectoryID(conv string) string {
	b := sha256.Sum256([]byte("fakeagy trajectory\x00" + conv))
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// Write writes conversations into the gemini folder (~/.gemini, or what agy's --gemini_dir
// names), making its stores as agy does. A conversation already there is an error.
func Write(gemini string, convs ...Conversation) error {
	for _, c := range convs {
		if err := write(gemini, c); err != nil {
			return fmt.Errorf("conversation %s: %w", c.ID, err)
		}
	}
	return nil
}

func write(gemini string, c Conversation) error {
	if c.ID == "" || strings.ContainsAny(c.ID, `/\.`) {
		return fmt.Errorf("no conversation id")
	}
	if !filepath.IsAbs(c.Dir) {
		return fmt.Errorf("the workspace %q is not an absolute folder", c.Dir)
	}
	dir := filepath.Join(gemini, string(c.store()))
	file := filepath.Join(dir, "conversations", c.ID+".db")
	if _, err := os.Stat(file); err == nil {
		return fmt.Errorf("%s exists", file)
	}
	start := c.Start
	if start.IsZero() {
		start = DefaultStart
	}
	model := c.Model
	if model == "" {
		model = "gemini-test-model"
	}
	source := sources[c.store()]
	if c.Parent != "" {
		source = subagentSource
	}
	at := start
	next := func() time.Time { t := at; at = at.Add(5 * time.Second); return t }
	var steps []step
	var gens [][]byte
	for ti, t := range c.Turns {
		steps = append(steps, userStep(t.Prompt, next()))
		steps = append(steps, replyStep(t.Reply, c.Dir, next(), ti, t.Tools))
		gens = append(gens, generation(model))
		for i, name := range t.Tools {
			steps = append(steps, toolStep(callID(ti, i), name, t.Output, next()))
		}
	}
	last := at.Add(-5 * time.Second)

	db, err := open(file)
	if err != nil {
		return err
	}
	err = func() error {
		if _, err := db.Exec(conversationSQL); err != nil {
			return err
		}
		if _, err := db.Exec(`INSERT INTO trajectory_meta VALUES (?, ?, 4, ?)`, TrajectoryID(c.ID), c.ID, source); err != nil {
			return err
		}
		if _, err := db.Exec(`INSERT INTO trajectory_metadata_blob (id, data) VALUES ('main', ?)`, trajectory(c, start)); err != nil {
			return err
		}
		for i, s := range steps {
			if _, err := db.Exec(`INSERT INTO steps (idx, step_type, status, has_subtrajectory, metadata, step_payload, step_format) VALUES (?, ?, 3, 0, ?, ?, ?)`,
				i, s.typ, s.meta, s.payload, c.StepFormat); err != nil {
				return err
			}
		}
		for i, g := range gens {
			if _, err := db.Exec(`INSERT INTO gen_metadata VALUES (?, ?, ?)`, i, g, len(g)); err != nil {
				return err
			}
		}
		return nil
	}()
	if cerr := db.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	_ = os.Chtimes(file, last, last)

	if c.Annotation != "" {
		p := filepath.Join(dir, "annotations", c.ID+".pbtxt")
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(p, []byte("title: "+quote(c.Annotation)+"\narchived: false\n"), 0o600); err != nil {
			return err
		}
	}
	if c.Uncached {
		return nil
	}
	return addSummary(dir, c, start, last)
}

// addSummary adds the conversation to its store's summaries cache, making the cache.
func addSummary(dir string, c Conversation, start, last time.Time) error {
	file := filepath.Join(dir, "conversation_summaries.db")
	_, statErr := os.Stat(file)
	db, err := open(file)
	if err != nil {
		return err
	}
	defer db.Close()
	if errors.Is(statErr, os.ErrNotExist) {
		if _, err := db.Exec(summariesSQL); err != nil {
			return err
		}
	}
	preview := ""
	if len(c.Turns) > 0 {
		preview = c.Turns[0].Prompt
	}
	title := c.Title
	if title == "" {
		title = preview
	}
	status := c.Status
	if status == "" {
		status = "CASCADE_RUN_STATUS_IDLE"
	}
	uris, _ := json.Marshal([]string{URI(c.Dir)})
	const layout = "2006-01-02 15:04:05.999999-07:00"
	kind := map[Store]string{CLI: "CLI", App: "APP", IDE: "IDE"}[c.store()]
	if _, err := db.Exec(`INSERT INTO conversation_summaries (conversation_id, title, preview, step_count, last_modified_time,
		workspace_uris, status, source, project_id, parent_conversation_id, nesting_depth, last_user_input_time, app_data_dir)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'default-cli-project', ?, ?, ?, ?)`,
		c.ID, title, preview, 3*len(c.Turns), last.UTC().Format(layout), string(uris), status, kind, c.Parent, c.Nesting,
		start.UTC().Format(layout), string(c.store())); err != nil {
		return err
	}
	if c.Parent != "" {
		if _, err := db.Exec(`INSERT INTO conversation_parents VALUES (?, ?)`, c.ID, c.Parent); err != nil {
			return err
		}
	}
	_, err = db.Exec(`INSERT INTO conversations_fts (conversation_id, title, user_body) VALUES (?, ?, ?)`, c.ID, title, preview)
	return err
}

// open opens (or makes) a database as agy does: in WAL mode.
func open(file string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file)+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

// quote is a text-format proto string: UTF-8 kept, quotes, backslashes and line breaks
// escaped.
func quote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`, "\t", `\t`)
	return `"` + r.Replace(s) + `"`
}

// The demo conversations (Demo): made up, in a demo repository.
const (
	DemoMain    = "9b1d3c2e-5f4a-4e8b-a6c7-0d2e4f6a8b10" // agy's, with a subagent
	DemoChild   = "9b1d3c2e-5f4a-4e8b-a6c7-0d2e4f6a8b11" // the subagent's: counted, not listed
	DemoRenamed = "9b1d3c2e-5f4a-4e8b-a6c7-0d2e4f6a8b12" // agy's, titled by the person, not in the cache
	DemoAppConv = "9b1d3c2e-5f4a-4e8b-a6c7-0d2e4f6a8b13" // the desktop app's (a kind hidden by default)
)

// Demo writes Antigravity's demo conversations into the gemini folder, in demo (the
// demo repository's folder): DemoMain with its subagent DemoChild, DemoRenamed, and the
// app's DemoAppConv.
func Demo(gemini, demo string) error {
	at := func(h int) time.Time { return time.Date(2026, 8, 1, h, 0, 0, 0, time.UTC) }
	return Write(gemini,
		Conversation{ID: DemoMain, Dir: demo, Branch: "main", Title: "Speed up the search index", Start: at(9), Turns: []Turn{
			{Prompt: "The search page is slow. Find out why.", Reply: "The index is rebuilt on every request.", Tools: []string{"read_file", "run_command"}},
			{Prompt: "Cache it between requests.", Reply: "Done: the index is built once and kept.", Tools: []string{"edit_file"}},
		}},
		Conversation{ID: DemoChild, Dir: demo, Parent: DemoMain, Nesting: 1, Start: at(9).Add(10 * time.Second), Turns: []Turn{
			{Prompt: "Time the search handler.", Reply: "It takes 840 ms, 800 of them in the index."},
		}},
		Conversation{ID: DemoRenamed, Dir: demo, Annotation: "Parser notes", Uncached: true, Start: at(11), Turns: []Turn{
			{Prompt: "Explain how the query parser works.", Reply: "It splits the query into terms and filters."},
		}},
		Conversation{ID: DemoAppConv, Store: App, Dir: demo, Title: "Release plan", Start: at(13), Turns: []Turn{
			{Prompt: "Plan the next release.", Reply: "Here is a plan in three steps."},
		}},
	)
}
