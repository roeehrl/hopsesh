package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// A store is one program's folder in the gemini folder: agy's, the desktop app's or the
// IDE's. Each keeps its conversations apart, in the same layout:
//
//	conversations/<id>.db       a conversation (SQLite, WAL)
//	conversation_summaries.db   a cache of their titles and folders, which may lag
//	annotations/<id>.pbtxt      a conversation's title as the person set it (text proto)
//	presence/<id>.lock          locked while a program has the conversation open
//	brain/<id>/                 tool outputs and transcripts
type store struct {
	Dir  string
	Kind string // "" for agy's, kindApp, kindIDE
}

const (
	storeCLI = "antigravity-cli"
	storeApp = "antigravity"
	storeIDE = "antigravity-ide"

	defaultAppProject = "outside-of-project"
)

var storeDirs = []struct{ name, kind string }{
	{storeCLI, ""},
	{storeApp, kindApp},
	{storeIDE, kindIDE},
}

// SessionStoreOf returns the store folder name ("antigravity-cli", "antigravity", or
// "antigravity-ide") that holds s.
func (*Module) SessionStoreOf(s agent.Summary) string {
	for _, k := range s.Kinds {
		switch k {
		case kindApp:
			return storeApp
		case kindIDE:
			return storeIDE
		}
	}
	return storeCLI
}

// TargetStoreFor resolves the destination store folder name from placement options.
func (*Module) TargetStoreFor(_ agent.Install, app bool, targetStore string) string {
	if slicesHasStore(targetStore) {
		return targetStore
	}
	if app {
		return storeApp
	}
	return storeCLI
}

// StoreOptions returns the selectable conversation stores for Antigravity on an install.
func (*Module) StoreOptions(in agent.Install) []agent.StoreOption {
	root := in.Root(rootGemini)
	note := func(name string) string {
		if root == "" {
			return "~/.gemini/" + name
		}
		sep := "/"
		if strings.Contains(root, `\`) {
			sep = `\`
		}
		return strings.TrimRight(root, `/\`) + sep + name
	}
	return []agent.StoreOption{
		{ID: storeCLI, Name: "agy CLI", Note: note(storeCLI)},
		{ID: storeApp, Name: "Antigravity app", Note: note(storeApp)},
	}
}

func rootSourceFor(storeName string) int {
	if storeName == storeApp {
		return pb.TrajectoryCascadeClient
	}
	return pb.TrajectoryCLI
}

func defaultProjectFor(storeName string) string {
	if storeName == storeApp {
		return defaultAppProject
	}
	return defaultProject
}

func rewriteStoreRel(rel, toStore string) string {
	if !slicesHasStore(toStore) {
		return rel
	}
	parts := strings.SplitN(rel, "/", 3)
	if len(parts) == 3 && slicesHasStore(parts[0]) && (parts[1] == "annotations" || parts[1] == "brain") {
		return toStore + "/" + parts[1] + "/" + parts[2]
	}
	return rel
}

// stores are the install's stores, whether or not each exists.
func stores(h agent.Host, in agent.Install) []store {
	root := in.Root(rootGemini)
	if root == "" {
		return nil
	}
	out := make([]store, 0, len(storeDirs))
	for _, s := range storeDirs {
		out = append(out, store{Dir: h.Path().Join(root, s.name), Kind: s.kind})
	}
	return out
}

func (s store) db(h agent.Host, sid string) string {
	return h.Path().Join(s.Dir, "conversations", sid+".db")
}
func (s store) summariesDB(h agent.Host) string {
	return h.Path().Join(s.Dir, "conversation_summaries.db")
}
func (s store) annotation(h agent.Host, sid string) string {
	return h.Path().Join(s.Dir, "annotations", sid+".pbtxt")
}
func (s store) presence(h agent.Host, sid string) string {
	return h.Path().Join(s.Dir, "presence", sid+".lock")
}
func (s store) kinds() []string {
	if s.Kind == "" {
		return nil
	}
	return []string{s.Kind}
}

// idRE is a conversation id as a file name may hold it (Antigravity's are UUIDs).
var idRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

// dbFile is a conversation's database as a store's folder lists it.
type dbFile struct {
	ID      string
	DB, WAL fs.FileInfo // WAL is nil when there is none
	Store   store
}

// conversations are the conversations in a store, by id, from its folder: the database
// files are Secrets, so their sizes and times come from the listing, never from Stat.
func conversations(h agent.Host, s store) (map[string]*dbFile, error) {
	infos, err := h.FS().ReadDir(h.Path().Join(s.Dir, "conversations"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]*dbFile{}
	wal := map[string]fs.FileInfo{}
	for _, fi := range infos {
		name := fi.Name()
		switch {
		case strings.HasSuffix(name, ".db-wal"):
			wal[strings.TrimSuffix(name, ".db-wal")] = fi
		case strings.HasSuffix(name, ".db") && fi.Mode().IsRegular():
			if sid := strings.TrimSuffix(name, ".db"); idRE.MatchString(sid) {
				out[sid] = &dbFile{ID: sid, DB: fi, Store: s}
			}
		}
	}
	for sid, f := range out {
		f.WAL = wal[sid]
	}
	return out, nil
}

// locate finds the store that holds a conversation (ErrNotFound when none does).
func locate(h agent.Host, in agent.Install, sid agent.SessionID) (store, error) {
	if !idRE.MatchString(string(sid)) {
		return store{}, fmt.Errorf("%w: %q is not an Antigravity conversation id", agent.ErrNotFound, sid)
	}
	for _, s := range stores(h, in) {
		convs, err := conversations(h, s)
		if err != nil {
			return store{}, err
		}
		if convs[string(sid)] != nil {
			return s, nil
		}
	}
	return store{}, fmt.Errorf("%w: no Antigravity conversation %s", agent.ErrNotFound, sid)
}

// sqlOf is the host's SQL reader, or ErrUnsupported: Antigravity's conversations are
// read only through it.
func sqlOf(h agent.Host) (agent.SQL, error) {
	sq, ok := agent.HostSQL(h)
	if !ok {
		if h.Facts().OS == "windows" {
			return nil, fmt.Errorf("%w: reading Antigravity's conversations on a Windows machine needs hopsesh there, up to date", agent.ErrUnsupported)
		}
		return nil, fmt.Errorf("%w: reading Antigravity's conversations needs SQLite on that machine", agent.ErrUnsupported)
	}
	return sq, nil
}

// errFormat is a conversation whose format is not the one hopsesh reads: it is listed,
// with a note, and read only.
var errFormat = errors.New("unsupported format; hopsesh only reads this conversation")

// The format the module reads (decision D9).
const (
	convUserVersion      = 1
	summariesUserVersion = 3
	stepFormat           = 0
)

// conv is what a listing, a stamp and a rename read of one conversation, in one snapshot.
type conv struct {
	Steps, Messages int64
	LastIdx         int64
	Bytes, Statuses int64
	Source          int64 // trajectory_meta.source: 17 agy, 18 the app, 16 a subagent
	Trajectory      pb.Trajectory
	First, Last     string    // the first and last prompts
	LastActivity    time.Time // the newest step's time
}

// subagentSource is trajectory_meta.source of a subagent's conversation.
const subagentSource = 16

func (c conv) stamp() agent.SessionStamp {
	return agent.SessionStamp(fmt.Sprintf("steps1:%d:%d:%d:%d", c.Steps, c.LastIdx, c.Bytes, c.Statuses))
}

func (c conv) child() bool {
	return c.Trajectory.ParentID != "" || c.Trajectory.Nesting > 0 || c.Source == subagentSource
}

var convStatements = []agent.Statement{
	{Query: `SELECT user_version FROM pragma_user_version()`},
	{Query: `SELECT COUNT(*) AS steps, COALESCE(MAX(idx), -1) AS last, COALESCE(MIN(step_format), 0) AS fmin,
		COALESCE(MAX(step_format), 0) AS fmax, COALESCE(SUM(step_type IN (14, 15)), 0) AS messages,
		COALESCE(SUM(length(step_payload)), 0) AS bytes, COALESCE(SUM(status), 0) AS statuses FROM steps`},
	{Query: `SELECT source FROM trajectory_meta LIMIT 1`},
	{Query: `SELECT data FROM trajectory_metadata_blob WHERE id = 'main'`},
	{Query: `SELECT step_payload FROM steps WHERE step_type = 14 ORDER BY idx LIMIT 1`},
	{Query: `SELECT step_payload FROM steps WHERE step_type = 14 ORDER BY idx DESC LIMIT 1`},
	{Query: `SELECT metadata FROM steps ORDER BY idx DESC LIMIT 1`},
}

// readConv reads a conversation's counts, metadata and prompts in one snapshot, after
// checking its format: another one is errFormat (as a FormatError).
func readConv(ctx context.Context, h agent.Host, db string) (conv, error) {
	sq, err := sqlOf(h)
	if err != nil {
		return conv{}, err
	}
	res, err := sq.Batch(ctx, db, convStatements)
	if err != nil {
		return conv{}, err
	}
	if len(res) != len(convStatements) || len(res[1].Rows) != 1 {
		return conv{}, &agent.FormatError{Path: db, Err: errors.New("the conversation's database did not read")}
	}
	if v := first(res[0]).Int("user_version"); v != convUserVersion {
		return conv{}, &agent.FormatError{Path: db, Err: fmt.Errorf("%w (database version %d)", errFormat, v)}
	}
	st := res[1].Rows[0]
	if st.Int("fmin") != stepFormat || st.Int("fmax") != stepFormat {
		return conv{}, &agent.FormatError{Path: db, Err: fmt.Errorf("%w (step format %d)", errFormat, max(st.Int("fmax"), st.Int("fmin")))}
	}
	c := conv{Steps: st.Int("steps"), LastIdx: st.Int("last"), Messages: st.Int("messages"), Bytes: st.Int("bytes"),
		Statuses: st.Int("statuses"), Source: first(res[2]).Int("source")}
	bad := func(err error) error {
		return &agent.FormatError{Path: db, Err: fmt.Errorf("%w (%v)", errFormat, err)}
	}
	if b := blob(first(res[3]), "data"); b != nil {
		if c.Trajectory, err = pb.ReadTrajectory(b); err != nil {
			return conv{}, bad(err)
		}
	}
	for i, p := range []*string{&c.First, &c.Last} {
		if b := blob(first(res[4+i]), "step_payload"); b != nil {
			s, err := pb.ReadStep(b)
			if err != nil {
				return conv{}, bad(err)
			}
			*p = promptText(s.UserText)
		}
	}
	if b := blob(first(res[6]), "metadata"); b != nil {
		c.LastActivity = pb.MetadataTime(b)
	}
	return c, nil
}

// summaryRow is a conversation as a store's summaries cache has it.
type summaryRow struct {
	ID, Title, Preview, Workspace, Parent, Status string
	Nesting                                       int64
	Modified                                      time.Time
	raw                                           string // the columns read, for a listing's signature
}

// summaries reads a store's summaries cache: its conversations by id and which are
// subagents' (by their parent). A cache of another version, or one that does not read, is
// none: every conversation is then read from its own database.
func summaries(ctx context.Context, h agent.Host, s store) map[string]summaryRow {
	sq, err := sqlOf(h)
	if err != nil {
		return nil
	}
	res, err := sq.Batch(ctx, s.summariesDB(h), []agent.Statement{
		{Query: `SELECT user_version FROM pragma_user_version()`},
		{Query: `SELECT conversation_id, title, preview, last_modified_time, workspace_uris, status,
			parent_conversation_id, nesting_depth FROM conversation_summaries`},
	})
	if err != nil || len(res) != 2 || first(res[0]).Int("user_version") != summariesUserVersion {
		return nil
	}
	out := make(map[string]summaryRow, len(res[1].Rows))
	for _, r := range res[1].Rows {
		row := summaryRow{
			ID: r.String("conversation_id"), Title: r.String("title"), Preview: r.String("preview"),
			Parent: r.String("parent_conversation_id"), Status: r.String("status"), Nesting: r.Int("nesting_depth"),
			Modified: summaryTime(r.String("last_modified_time")),
		}
		var uris []string
		if json.Unmarshal([]byte(r.String("workspace_uris")), &uris) == nil && len(uris) > 0 {
			row.Workspace = uris[0]
		}
		row.raw = strings.Join([]string{row.Title, row.Preview, r.String("last_modified_time"), r.String("workspace_uris"), row.Parent, fmt.Sprint(row.Nesting)}, "\x1f")
		out[row.ID] = row
	}
	// agy 1.5.30 adds conversation_parents only some starts after it made the cache, so a
	// cache without it is still read.
	parents, err := sq.Batch(ctx, s.summariesDB(h), []agent.Statement{
		{Query: `SELECT conversation_id, parent_id FROM conversation_parents`},
	})
	if err == nil && len(parents) == 1 {
		for _, r := range parents[0].Rows {
			if row, ok := out[r.String("conversation_id")]; ok && row.Parent == "" {
				row.Parent = r.String("parent_id")
				out[row.ID] = row
			}
		}
	}
	return out
}

func (r summaryRow) child() bool { return r.Parent != "" || r.Nesting > 0 }

// summaryTime reads the cache's times ("2026-12-14 10:18:49.452799+00:00").
func summaryTime(s string) time.Time {
	for _, layout := range []string{"2006-01-02 15:04:05.999999999-07:00", time.RFC3339Nano, "2006-01-02 15:04:05.999999999"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// uriPath is a file:// URI's path in the machine's own form ("" for another URI).
func uriPath(h agent.Host, uri string) string {
	if p, ok := strings.CutPrefix(uri, "file://"); ok && h.Path().Sep() == `\` && len(p) > 2 && p[1] == ':' && p[2] == '\\' {
		return h.Path().Clean(p) // file://C:\src, as hopsesh up to 0.12.2 wrote it
	}
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Path == "" {
		return ""
	}
	p := u.Path
	if h.Path().Sep() == `\` {
		// file:///C:/src → C:\src
		p = strings.TrimPrefix(p, "/")
		return h.Path().Clean(strings.ReplaceAll(p, "/", `\`))
	}
	return h.Path().Clean(p)
}

func first(r agent.Rows) agent.Row {
	if len(r.Rows) == 0 {
		return agent.Row{}
	}
	return r.Rows[0]
}

// blob is a BLOB value (nil when NULL).
func blob(r agent.Row, col string) []byte {
	switch v := r[col].(type) {
	case []byte:
		return v
	case string:
		return []byte(v)
	}
	return nil
}
