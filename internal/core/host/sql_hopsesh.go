package host

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Windows has neither a sqlite3 shell nor a python3 hopsesh can count on, so hopsesh there
// reads a database for another machine's: `hopsesh sql --stdio` answers one request, one
// JSON object on standard input, with one on standard output, and ends. It reads with this
// machine's own reader (localSQL): read only, one SELECT per statement, only the tables the
// request names, behind SQLite's authorizer. Whoever can run it can already read the file.

// sqlProtocol is the version of that exchange; `hopsesh sql` alone prints it.
const sqlProtocol = 1

// SQLProtocolLine is what `hopsesh sql` prints, for another machine's hopsesh to see
// that this one reads databases for it.
func SQLProtocolLine() string { return "hopsesh-sql " + strconv.Itoa(sqlProtocol) }

type sqlRequest struct {
	DB    string    `json:"db"`
	Allow []string  `json:"allow"`
	Deny  []string  `json:"deny"`
	Stmts []sqlStmt `json:"stmts,omitempty"`
	Table string    `json:"table,omitempty"` // list this table's columns instead
}

type sqlStmt struct {
	Query    string `json:"q"` // its arguments bound as literals (bindSQL)
	MaxRows  int    `json:"maxRows,omitempty"`
	MaxBytes int64  `json:"maxBytes,omitempty"`
}

type sqlReply struct {
	Results []sqlResult `json:"results,omitempty"`
	Columns []string    `json:"columns,omitempty"`
	Error   string      `json:"error,omitempty"`
	Kind    string      `json:"kind,omitempty"` // which error it is (sqlKinds)
}

type sqlResult struct {
	Columns []string            `json:"columns"`
	Rows    [][]json.RawMessage `json:"rows"`
}

// sqlKinds are the errors a caller tells apart, by their name in a reply.
var sqlKinds = []struct {
	name string
	err  error
}{
	{"denied", agent.ErrDenied},
	{"large", agent.ErrTooLarge},
	{"missing", agent.ErrNotInstalled},
	{"busy", errBusy},
	{"open", errCantOpen},
	{"unsupported", agent.ErrUnsupported},
}

// ServeSQL answers one request of another machine's hopsesh (`hopsesh sql --stdio`). A
// read that fails is an answer; the error is for a request it cannot answer at all.
func ServeSQL(ctx context.Context, r io.Reader, w io.Writer) error {
	var req sqlRequest
	if err := json.NewDecoder(io.LimitReader(r, 64<<20)).Decode(&req); err != nil {
		return fmt.Errorf("reading the request: %w", err)
	}
	reply, err := answerSQL(ctx, req)
	if err != nil {
		reply = sqlReply{Error: err.Error(), Kind: "other"}
		for _, k := range sqlKinds {
			if errors.Is(err, k.err) {
				reply.Kind = k.name
				break
			}
		}
	}
	return json.NewEncoder(w).Encode(reply)
}

func answerSQL(ctx context.Context, req sqlRequest) (sqlReply, error) {
	s := localSQL{limited: true, allow: req.Allow, deny: req.Deny}
	if req.Table != "" {
		cols, err := s.Columns(ctx, req.DB, req.Table)
		return sqlReply{Columns: cols}, err
	}
	stmts := make([]agent.Statement, len(req.Stmts))
	for i, st := range req.Stmts {
		if err := agent.CheckSQLQuery(st.Query, req.Allow, req.Deny); err != nil {
			return sqlReply{}, err
		}
		stmts[i] = agent.Statement{Query: st.Query, Limits: agent.SQLLimits{MaxRows: st.MaxRows, MaxBytes: st.MaxBytes}}
	}
	out, err := s.Batch(ctx, req.DB, stmts)
	if err != nil {
		return sqlReply{}, err
	}
	reply := sqlReply{Results: make([]sqlResult, 0, len(out))}
	for _, rows := range out {
		res := sqlResult{Columns: rows.Columns, Rows: make([][]json.RawMessage, 0, len(rows.Rows))}
		for _, row := range rows.Rows {
			vals := make([]json.RawMessage, len(rows.Columns))
			for i, c := range rows.Columns {
				if vals[i], err = sqlJSON(row[c]); err != nil {
					return sqlReply{}, err
				}
			}
			res.Rows = append(res.Rows, vals)
		}
		reply.Results = append(reply.Results, res)
	}
	return reply, nil
}

// sqlJSON is a Row value as jsonValue reads it back: a REAL keeps its point, bytes are
// {"b64": …}, and so is text that is not UTF-8 ({"t64": …}), which JSON would change.
func sqlJSON(v any) (json.RawMessage, error) {
	switch x := v.(type) {
	case float64:
		if math.IsInf(x, 0) || math.IsNaN(x) {
			return nil, fmt.Errorf("%w: a value that is not a number", agent.ErrUnsupported)
		}
		s := strconv.FormatFloat(x, 'g', -1, 64)
		if !strings.ContainsAny(s, ".e") {
			s += ".0"
		}
		return json.RawMessage(s), nil
	case []byte:
		return json.Marshal(map[string]string{"b64": base64.StdEncoding.EncodeToString(x)})
	case string:
		if !utf8.ValidString(x) {
			return json.Marshal(map[string]string{"t64": base64.StdEncoding.EncodeToString([]byte(x))})
		}
	}
	return json.Marshal(v)
}

// sqlServer runs `hopsesh sql` there with one request and returns its output; with none,
// it asks which protocol it speaks.
type sqlServer func(ctx context.Context, request []byte) (agent.Result, error)

// windowsTier is tierHopsesh when hopsesh on this Windows machine reads databases for
// another, else tierNone: hopsesh is not there, or is one from before it could. A machine
// that did not answer is asked again later. The caller holds sqlMu.
func (m *Machine) windowsTier(ctx context.Context) string {
	if !m.HopseshThere() {
		return tierNone
	}
	serve := m.sqlServe
	if serve == nil {
		w, err := m.WindowsHopsesh(ctx)
		if err != nil {
			m.sqlProbeFailed(err)
			return tierNone
		}
		m.sqlLine = w.Line("sql")
		serve = m.runHopseshSQL
	}
	res, err := serve(ctx, nil)
	if err != nil {
		m.sqlProbeFailed(err)
		return tierNone
	}
	m.sqlTier = tierNone
	if res.Code == 0 && strings.TrimSpace(string(res.Stdout)) == SQLProtocolLine() {
		m.sqlTier = tierHopsesh
	}
	return m.sqlTier
}

// runHopseshSQL is the sqlServer over SSH.
func (m *Machine) runHopseshSQL(ctx context.Context, request []byte) (agent.Result, error) {
	if request == nil {
		return remoteExec{m}.runPiped(ctx, m.sqlLine, agent.RunOptions{})
	}
	return remoteExec{m}.runPiped(ctx, m.sqlLine+" --stdio", agent.RunOptions{Stdin: request})
}

// hopseshSQL reads a database on a Windows machine reached over SSH through hopsesh
// there. Like the other remote readers it reads only once limited to a module's tables,
// and checks each query's text before it is sent; hopsesh there checks both again.
type hopseshSQL struct {
	m           *Machine
	limited     bool
	allow, deny []string
}

func (s hopseshSQL) Only(allow, deny []string) agent.SQL {
	return hopseshSQL{m: s.m, limited: true, allow: allow, deny: deny}
}

func (s hopseshSQL) Query(ctx context.Context, db, q string, args ...any) (agent.Rows, error) {
	out, err := s.Batch(ctx, db, []agent.Statement{{Query: q, Args: args}})
	if err != nil {
		return agent.Rows{}, err
	}
	return out[0], nil
}

func (s hopseshSQL) Batch(ctx context.Context, db string, stmts []agent.Statement) ([]agent.Rows, error) {
	req := sqlRequest{DB: db, Stmts: make([]sqlStmt, len(stmts))}
	for i, st := range stmts {
		q, err := bindSQL(strings.TrimSpace(st.Query), st.Args)
		if err != nil {
			return nil, err
		}
		if err := (remoteSQL{limited: s.limited, allow: s.allow, deny: s.deny}).check(q); err != nil {
			return nil, err
		}
		req.Stmts[i] = sqlStmt{Query: q, MaxRows: st.Limits.MaxRows, MaxBytes: st.Limits.MaxBytes}
	}
	reply, err := s.ask(ctx, req)
	if err != nil {
		return nil, err
	}
	out, err := rowsOf(reply.Results, len(stmts))
	if err != nil {
		return nil, fmt.Errorf("reading %s's answer: %w", s.m.Name, err)
	}
	budget := agent.NewSQLBudget(stmts)
	for i, r := range out {
		if err := budget.CheckRows(r, stmts[i].Limits); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (s hopseshSQL) Columns(ctx context.Context, db, table string) ([]string, error) {
	if !s.limited || !containsFold(s.allow, table) || containsFold(s.deny, table) {
		return nil, fmt.Errorf("%w: the table %s is not read", agent.ErrDenied, table)
	}
	reply, err := s.ask(ctx, sqlRequest{DB: db, Table: table})
	return reply.Columns, err
}

// ask sends one request to hopsesh there and names a refusal the way the SDK does.
func (s hopseshSQL) ask(ctx context.Context, req sqlRequest) (sqlReply, error) {
	req.Allow, req.Deny = s.allow, s.deny
	b, err := json.Marshal(req)
	if err != nil {
		return sqlReply{}, err
	}
	serve := s.m.sqlServe
	if serve == nil {
		serve = s.m.runHopseshSQL
	}
	res, err := serve(ctx, append(b, '\n'))
	if err != nil {
		return sqlReply{}, err
	}
	if res.Code != 0 {
		return sqlReply{}, remoteSQLError(req.DB, string(res.Stderr), res.Code)
	}
	var reply sqlReply
	if err := json.Unmarshal(res.Stdout, &reply); err != nil {
		return sqlReply{}, fmt.Errorf("reading %s's answer: %w", s.m.Name, err)
	}
	if reply.Error == "" {
		return reply, nil
	}
	for _, k := range sqlKinds {
		if k.name == reply.Kind {
			// Before 0.12.3 hopsesh read 128 MiB at most, whatever it was asked for.
			if k.err == agent.ErrTooLarge && strings.Contains(reply.Error, fmt.Sprintf("a batch over %d bytes", agent.DefaultSQLBatchMaxBytes)) {
				reply.Error += "; hopsesh on " + s.m.Name + " may be older than this one: update it there"
			}
			return sqlReply{}, answeredError{msg: reply.Error, kind: k.err}
		}
	}
	return sqlReply{}, errors.New(reply.Error)
}

// answeredError is an error hopsesh there reported: its words, and which one it is.
type answeredError struct {
	msg  string
	kind error
}

func (e answeredError) Error() string { return e.msg }
func (e answeredError) Unwrap() error { return e.kind }

// rowsOf is the rows of n results as sent in JSON.
func rowsOf(results []sqlResult, n int) ([]agent.Rows, error) {
	if len(results) != n {
		return nil, errors.New("a result is missing")
	}
	out := make([]agent.Rows, 0, n)
	for _, r := range results {
		rows := agent.Rows{Columns: r.Columns, Rows: make([]agent.Row, 0, len(r.Rows))}
		for _, vals := range r.Rows {
			if len(vals) != len(r.Columns) {
				return nil, errors.New("a row and its columns differ")
			}
			row := agent.Row{}
			for i, raw := range vals {
				v, err := jsonValue(raw)
				if err != nil {
					return nil, err
				}
				row[r.Columns[i]] = v
			}
			rows.Rows = append(rows.Rows, row)
		}
		out = append(out, rows)
	}
	return out, nil
}
