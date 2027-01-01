package antigravity

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// A conversation file is hopsesh's form of one conversation's database, for moves and
// peers' packages: JSON lines, a header and then every row of every table agy 1.5.30
// makes. It is read from the database in one read transaction (one snapshot, as VACUUM
// INTO would take, without writing a file on the source), carried and rewritten like any
// session file, and made into a new database on the target (agent.SQLMaker) from the
// tables agy 1.5.30 creates. A value is a JSON number (INTEGER), string (TEXT), null,
// {"b": base64} (BLOB) or {"f": number} (REAL).

// conversationSQL is the conversation database's tables as agy 1.5.30 creates them: a copy
// of testdata/1.5.30/conversation.sql (a test keeps them equal).
//
//go:embed conversation.sql
var conversationSQL string

const (
	convKind   = "antigravity-conversation"
	convFormat = 1
)

// convTables are the conversation database's tables and their columns, as agy 1.5.30
// makes them, with each table's key (rows are carried in its order).
var convTables = []struct {
	name, key string
	cols      []string
}{
	{"trajectory_meta", "trajectory_id", []string{"trajectory_id", "cascade_id", "trajectory_type", "source"}},
	{"trajectory_metadata_blob", "id", []string{"id", "data"}},
	{"steps", "idx", []string{"idx", "step_type", "status", "has_subtrajectory", "metadata", "error_details", "permissions", "task_details", "render_info", "step_payload", "step_format"}},
	{"gen_metadata", "idx", []string{"idx", "data", "size"}},
	{"executor_metadata", "idx", []string{"idx", "data"}},
	{"parent_references", "idx", []string{"idx", "data"}},
	{"battle_mode_infos", "idx", []string{"idx", "data"}},
}

// convHeader is a conversation file's first line.
type convHeader struct {
	Kind   string `json:"kind"`
	Format int    `json:"format"`
	ID     string `json:"id"`
	// Store is the store's folder ("antigravity-cli", "antigravity", "antigravity-ide").
	Store string `json:"store"`
	// Parent is the conversation that started it (a subagent's); Root the conversation it
	// moves with, for a subagent's file.
	Parent      string `json:"parent,omitempty"`
	Root        string `json:"root,omitempty"`
	UserVersion int64  `json:"userVersion"`
	// Children and Files are the root conversation's: its subagents' conversations, and
	// every other file that moves with it, relative to the gemini folder.
	Children []string `json:"children,omitempty"`
	Files    []string `json:"files,omitempty"`
	// Trajectories are the root's: the trajectory ids of its conversation and its
	// subagents' (agy's own, not made from the conversation ids), which a copy kept
	// beside the original renames too.
	Trajectories []string `json:"trajectories,omitempty"`
}

// convRow is one row of a conversation file.
type convRow struct {
	Table  string `json:"t"`
	Values []any  `json:"v"`
}

// convFile is a conversation file read: its header, and each table's rows.
type convFile struct {
	Header convHeader
	Rows   map[string][][]any // by table, values in convTables' column order
}

// columns are a table's columns.
func columns(table string) []string {
	for _, t := range convTables {
		if t.name == table {
			return t.cols
		}
	}
	return nil
}

// keyOf is a table's key.
func keyOf(table string) string {
	for _, t := range convTables {
		if t.name == table {
			return t.key
		}
	}
	return ""
}

// col is the position of a table's column (-1 when it has none).
func col(table, name string) int { return slices.Index(columns(table), name) }

// tableRead is what a read takes of one table: its columns (nil: every one) and, when last
// is set, only that many of its newest rows.
type tableRead struct {
	table string
	cols  []string
	last  int
}

// historyRead is what the conversation's history needs. The rest of a database (what each
// model call was sent and each executor kept) is most of a long conversation, and stays
// where it is: read only to move the conversation as it is (fileRead).
var historyRead = []tableRead{
	{table: "trajectory_metadata_blob"},
	{table: "steps", cols: []string{"idx", "step_payload", "step_format"}},
	{table: "gen_metadata", last: 8}, // the newest one that names a model
}

// answerRead is what a subagent's last answer needs.
var answerRead = []tableRead{{table: "steps", cols: []string{"idx", "step_payload", "step_format"}}}

// fileRead is every row, for the conversation file.
var fileRead = func() []tableRead {
	var out []tableRead
	for _, t := range convTables {
		out = append(out, tableRead{table: t.name})
	}
	return out
}()

// readRows reads rows of a conversation's database in one snapshot, after checking its
// format: the tables and columns are agy 1.5.30's, its version is 1, and what is read of
// the steps, the trajectory and the generations reads with the partial schema. Another
// format is errFormat: the conversation is not moved. A column not asked for is nil.
func readRows(ctx context.Context, h agent.Host, db string, want []tableRead, lim agent.SQLLimits) (map[string][][]any, error) {
	if _, err := readConv(ctx, h, db); err != nil {
		return nil, err
	}
	sq, err := sqlOf(h)
	if err != nil {
		return nil, err
	}
	bad := func(err error) error {
		return &agent.FormatError{Path: db, Err: fmt.Errorf("%w (%v)", errFormat, err)}
	}
	for _, t := range convTables {
		have, err := sq.Columns(ctx, db, t.name)
		if err != nil {
			return nil, err
		}
		if !sameSet(have, t.cols) {
			return nil, bad(fmt.Errorf("the table %s has the columns %s", t.name, strings.Join(have, ", ")))
		}
	}
	stmts := []agent.Statement{{Query: `SELECT user_version FROM pragma_user_version()`}}
	for _, w := range want {
		cols := w.cols
		if cols == nil {
			cols = columns(w.table)
		}
		q := "SELECT " + strings.Join(cols, ", ") + " FROM " + w.table + " ORDER BY " + keyOf(w.table)
		if w.last > 0 {
			q += fmt.Sprintf(" DESC LIMIT %d", w.last)
		}
		stmts = append(stmts, agent.Statement{Query: q, Limits: lim})
	}
	res, err := sq.Batch(ctx, db, stmts)
	if err != nil {
		return nil, err
	}
	if v := first(res[0]).Int("user_version"); v != convUserVersion {
		return nil, bad(fmt.Errorf("database version %d", v))
	}
	out := map[string][][]any{}
	for i, w := range want {
		cols, rows := columns(w.table), res[i+1].Rows
		res[i+1] = agent.Rows{} // its values are held once, by out
		if w.last > 0 {
			slices.Reverse(rows)
		}
		for _, r := range rows {
			row := make([]any, len(cols))
			for j, c := range cols {
				row[j] = r[c]
			}
			out[w.table] = append(out[w.table], row)
		}
	}
	if err := checkRows(out); err != nil {
		return nil, bad(err)
	}
	return out, nil
}

// checkRows checks a conversation's rows with the partial schema: step format 0, and
// every step, the trajectory and each generation as the schema knows them.
func checkRows(rows map[string][][]any) error {
	for _, r := range rows["steps"] {
		if f, _ := r[col("steps", "step_format")].(int64); f != stepFormat {
			return fmt.Errorf("step format %d", f)
		}
		if b, ok := r[col("steps", "step_payload")].([]byte); ok {
			if err := pb.Check(b, pb.StepMessage); err != nil {
				return err
			}
		}
	}
	for _, r := range rows["trajectory_metadata_blob"] {
		if b, ok := r[1].([]byte); ok {
			if err := pb.Check(b, pb.TrajectoryMessage); err != nil {
				return err
			}
		}
	}
	for _, r := range rows["gen_metadata"] {
		if b, ok := r[1].([]byte); ok {
			if err := pb.Check(b, pb.GeneratorMessage); err != nil {
				return err
			}
		}
	}
	return nil
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}
	return true
}

// encode is the conversation file.
func (c convFile) encode() ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	h := c.Header
	h.Kind, h.Format = convKind, convFormat
	if err := enc.Encode(h); err != nil {
		return nil, err
	}
	for _, t := range convTables {
		for _, r := range c.Rows[t.name] {
			vals := make([]any, len(r))
			for i, v := range r {
				switch x := v.(type) {
				case []byte:
					vals[i] = map[string]string{"b": base64.StdEncoding.EncodeToString(x)}
				case float64:
					vals[i] = map[string]float64{"f": x}
				case nil, int64, string:
					vals[i] = x
				default:
					return nil, fmt.Errorf("a value of %s is a %T", t.name, v)
				}
			}
			if err := enc.Encode(convRow{Table: t.name, Values: vals}); err != nil {
				return nil, err
			}
		}
	}
	return buf.Bytes(), nil
}

// parseConvFile reads a conversation file.
func parseConvFile(path string, data []byte) (convFile, error) {
	bad := func(line int, err error) (convFile, error) {
		return convFile{}, &agent.FormatError{Path: path, Line: line, Err: err}
	}
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 1<<20), 1<<30)
	c := convFile{Rows: map[string][][]any{}}
	n := 0
	for sc.Scan() {
		n++
		line := sc.Bytes()
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if n == 1 {
			if err := json.Unmarshal(line, &c.Header); err != nil {
				return bad(n, err)
			}
			if c.Header.Kind != convKind || c.Header.Format != convFormat || !idRE.MatchString(c.Header.ID) {
				return bad(n, errors.New("not an Antigravity conversation file hopsesh reads"))
			}
			if !slices.ContainsFunc(storeDirs, func(s struct{ name, kind string }) bool { return s.name == c.Header.Store }) {
				return bad(n, fmt.Errorf("the store %q is not one hopsesh knows", c.Header.Store))
			}
			continue
		}
		var r struct {
			Table  string            `json:"t"`
			Values []json.RawMessage `json:"v"`
		}
		if err := json.Unmarshal(line, &r); err != nil {
			return bad(n, err)
		}
		cols := columns(r.Table)
		if cols == nil || len(r.Values) != len(cols) {
			return bad(n, fmt.Errorf("a row of %q with %d values", r.Table, len(r.Values)))
		}
		row := make([]any, len(cols))
		for i, raw := range r.Values {
			v, err := decodeValue(raw)
			if err != nil {
				return bad(n, err)
			}
			row[i] = v
		}
		c.Rows[r.Table] = append(c.Rows[r.Table], row)
	}
	if err := sc.Err(); err != nil {
		return bad(n, err)
	}
	if n == 0 {
		return bad(0, errors.New("the conversation file is empty"))
	}
	return c, nil
}

func decodeValue(raw json.RawMessage) (any, error) {
	raw = bytes.TrimSpace(raw)
	switch {
	case len(raw) == 0 || string(raw) == "null":
		return nil, nil
	case raw[0] == '"':
		var s string
		err := json.Unmarshal(raw, &s)
		return s, err
	case raw[0] == '{':
		var o struct {
			B *string  `json:"b"`
			F *float64 `json:"f"`
		}
		if err := json.Unmarshal(raw, &o); err != nil {
			return nil, err
		}
		switch {
		case o.B != nil:
			return base64.StdEncoding.DecodeString(*o.B)
		case o.F != nil:
			return *o.F, nil
		}
		return nil, errors.New("a value hopsesh does not read")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var num json.Number
	if err := d.Decode(&num); err != nil {
		return nil, err
	}
	return num.Int64()
}

// stamp is the content stamp of the rows, as conv.stamp() reads it from the database.
func (c convFile) stamp() agent.SessionStamp {
	var cv conv
	cv.LastIdx = -1
	for _, r := range c.Rows["steps"] {
		cv.Steps++
		if idx, _ := r[col("steps", "idx")].(int64); idx > cv.LastIdx {
			cv.LastIdx = idx
		}
		if b, ok := r[col("steps", "step_payload")].([]byte); ok {
			cv.Bytes += int64(len(b))
		}
		st, _ := r[col("steps", "status")].(int64)
		cv.Statuses += st
	}
	return cv.stamp()
}

// tables are the rows for MakeDB.
func (c convFile) tables() []agent.SQLTable {
	out := make([]agent.SQLTable, 0, len(convTables))
	for _, t := range convTables {
		out = append(out, agent.SQLTable{Name: t.name, Columns: t.cols, Rows: c.Rows[t.name]})
	}
	return out
}
