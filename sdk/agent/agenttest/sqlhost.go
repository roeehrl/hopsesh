package agenttest

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// LoadSQL makes a SQLite database at p on the fake machine from SQL files run in order
// (a schema, then rows): a real database in a temporary folder, which the Host's SQL reads
// and ExecSQL changes. p itself holds a placeholder in the fake filesystem, so it exists.
func (h *FakeHost) LoadSQL(t testing.TB, p string, files ...string) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "fake.db")
	h.mu.Lock()
	if h.dbs == nil {
		h.dbs = map[string]string{}
	}
	h.dbs[path.Clean(p)] = file
	h.mu.Unlock()
	h.Put(p, []byte("SQLite format 3\x00"), time.Now())
	if len(files) == 0 {
		return
	}
	// All files in one transaction: a statement of its own each would wait for the disk
	// (on Windows that alone takes seconds for a few hundred rows).
	db, err := sql.Open("sqlite", writeDSN(file))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }() // after Commit, ErrTxDone
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// writeDSN opens a test database for writing. Nothing outlives the test, so no write
// waits for the disk.
func writeDSN(file string) string {
	return "file:" + file + "?_pragma=busy_timeout(2000)&_pragma=synchronous(OFF)"
}

// ExecSQL changes a database made by LoadSQL, as the agent's own program does: Programs
// call it so List sees what a fake import wrote.
func (h *FakeHost) ExecSQL(p, q string, args ...any) error {
	file, ok := h.dbFile(p)
	if !ok {
		return fmt.Errorf("agenttest: no database at %s", p)
	}
	db, err := sql.Open("sqlite", writeDSN(file))
	if err != nil {
		return err
	}
	defer db.Close()
	_, err = db.Exec(q, args...)
	return err
}

// SQLReads are the tables the Host's SQL has read, in order (one entry per column read;
// refused reads are left out): a spy for tests that a table is never read.
func (h *FakeHost) SQLReads() []string {
	h.sqlMu.Lock()
	defer h.sqlMu.Unlock()
	return append([]string(nil), h.sqlReads...)
}

// SQLFile is the real file behind a database made by LoadSQL, for an agent's stand-in
// program that writes it the way the agent does.
func (h *FakeHost) SQLFile(p string) (string, bool) { return h.dbFile(p) }

func (h *FakeHost) dbFile(p string) (string, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f, ok := h.dbs[path.Clean(p)]
	return f, ok
}

// SQL makes FakeHost an agent.SQLHost. Like the core's local reader it opens the database
// read only, runs a batch in one transaction within one SQLBudget, caps a value's length
// at the statements' MaxBytes and, once limited (SQLTableLimiter), refuses reads of other
// tables in SQLite's authorizer (agent.SQLTableFuncs stay readable).
func (h *FakeHost) SQL() agent.SQL { return fakeSQL{h: h} }

type fakeSQL struct {
	h           *FakeHost
	limited     bool
	allow, deny []string
}

func (s fakeSQL) Only(allow, deny []string) agent.SQL {
	return fakeSQL{h: s.h, limited: true, allow: allow, deny: deny}
}

func (s fakeSQL) Query(ctx context.Context, db, q string, args ...any) (agent.Rows, error) {
	out, err := s.Batch(ctx, db, []agent.Statement{{Query: q, Args: args}})
	if err != nil {
		return agent.Rows{}, err
	}
	return out[0], nil
}

func (s fakeSQL) Batch(ctx context.Context, db string, stmts []agent.Statement) ([]agent.Rows, error) {
	conn, done, err := s.open(ctx, db)
	if err != nil {
		return nil, err
	}
	defer done()
	// The database's own tables and views, read before the authorizer is in place: a
	// read of any other name with no column is a WITH name (SELECT count(*) FROM cte).
	rs, err := conn.QueryContext(ctx, "SELECT name FROM sqlite_schema WHERE type IN ('table', 'view')")
	if err != nil {
		return nil, err
	}
	names, err := agent.ScanRows(rs, agent.SQLLimits{})
	if err != nil {
		return nil, err
	}
	var stored []string
	for _, r := range names.Rows {
		stored = append(stored, r.String("name"))
	}
	if err := conn.Raw(func(dc any) error {
		r, ok := dc.(sqlite.AuthorizerRegisterer)
		if !ok {
			return fmt.Errorf("agenttest: the SQLite driver has no authorizer")
		}
		return r.RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, arg1, arg2, arg3, arg4 string) sqlite.AuthorizerReturnCode {
			return s.authorize(stored, action, arg1, arg2)
		})
	}); err != nil {
		return nil, err
	}
	// No value longer than a statement may keep: SQLite refuses it before it is read whole.
	var longest int64
	for _, st := range stmts {
		longest = max(longest, st.Limits.WithDefaults().MaxBytes)
	}
	if _, err := sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_LENGTH, int(min(longest, 1<<30))); err != nil {
		return nil, err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }() // after Commit, ErrTxDone
	budget := agent.NewSQLBudget(stmts)
	var out []agent.Rows
	for _, st := range stmts {
		rs, err := tx.QueryContext(ctx, st.Query, st.Args...)
		if err != nil {
			return nil, tooBig(err)
		}
		r, err := budget.ScanRows(rs, st.Limits)
		if err != nil {
			return nil, tooBig(err)
		}
		out = append(out, r)
	}
	return out, tx.Commit()
}

// tooBig reports SQLite's length limit as ErrTooLarge.
func tooBig(err error) error {
	if strings.Contains(err.Error(), "too big") {
		return fmt.Errorf("%w: %v", agent.ErrTooLarge, err)
	}
	return err
}

func (s fakeSQL) Columns(ctx context.Context, db, table string) ([]string, error) {
	if s.limited && (!containsFold(s.allow, table) || containsFold(s.deny, table)) {
		return nil, fmt.Errorf("%w: the table %s is not read", agent.ErrDenied, table)
	}
	conn, done, err := s.open(ctx, db)
	if err != nil {
		return nil, err
	}
	defer done()
	rs, err := conn.QueryContext(ctx, "SELECT name FROM pragma_table_info(?) ORDER BY cid", table)
	if err != nil {
		return nil, err
	}
	r, err := agent.ScanRows(rs, agent.SQLLimits{})
	if err != nil {
		return nil, err
	}
	var cols []string
	for _, row := range r.Rows {
		cols = append(cols, row.String("name"))
	}
	return cols, nil
}

func (s fakeSQL) open(ctx context.Context, db string) (*sql.Conn, func(), error) {
	file, ok := s.h.dbFile(db)
	if !ok {
		return nil, nil, fmt.Errorf("%w: no database at %s", agent.ErrNotInstalled, db)
	}
	d, err := sql.Open("sqlite", "file:"+file+"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(2000)")
	if err != nil {
		return nil, nil, err
	}
	d.SetMaxOpenConns(1)
	conn, err := d.Conn(ctx)
	if err != nil {
		d.Close()
		return nil, nil, err
	}
	return conn, func() { conn.Close(); d.Close() }, nil
}

// authorize allows reading, and once limited only the allowed tables, the table-valued
// functions and WITH names; of the pragmas, only agent.SQLPragmas are read, never set.
func (s fakeSQL) authorize(stored []string, action sqlite.AuthorizerActionCode, arg1, arg2 string) sqlite.AuthorizerReturnCode {
	switch action {
	case sqlite.AuthSelect, sqlite.AuthTransaction, sqlite.AuthRecursive:
		return sqlite.AuthorizerOK
	case sqlite.AuthPragma:
		if arg2 == "" && containsFold(agent.SQLPragmas(), arg1) {
			return sqlite.AuthorizerOK
		}
		return sqlite.AuthorizerDeny
	case sqlite.AuthFunction:
		switch strings.ToLower(arg2) {
		case "load_extension", "readfile", "writefile", "edit", "fts3_tokenizer":
			return sqlite.AuthorizerDeny
		}
		return sqlite.AuthorizerOK
	case sqlite.AuthRead:
		if withName(stored, arg1, arg2) {
			return sqlite.AuthorizerOK // no table of the database
		}
		if s.limited && (containsFold(s.deny, arg1) || !containsFold(s.allow, arg1) && !containsFold(agent.SQLTableFuncs(), arg1)) {
			return sqlite.AuthorizerDeny
		}
		s.h.sqlMu.Lock()
		s.h.sqlReads = append(s.h.sqlReads, arg1)
		s.h.sqlMu.Unlock()
		return sqlite.AuthorizerOK
	}
	return sqlite.AuthorizerDeny
}

// withName reports whether a read is of a WITH name: no column, of a name that is no
// table or view of the database and not one of SQLite's own (sqlite_master, pragma_*).
// A read of a real table with no column (SELECT count(*) FROM t) names a stored table.
func withName(stored []string, table, column string) bool {
	lower := strings.ToLower(table)
	return column == "" && !containsFold(stored, table) && !strings.HasPrefix(lower, "sqlite_") && !strings.HasPrefix(lower, "pragma_")
}

func containsFold(list []string, s string) bool {
	for _, x := range list {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

// MakeDB makes a database on the fake machine (agent.SQLMaker): a real file in a temporary
// folder, as LoadSQL's, with a placeholder at db. A database already there is fs.ErrExist.
func (s fakeSQL) MakeDB(ctx context.Context, db, schema string, tables []agent.SQLTable, perm fs.FileMode) error {
	if _, ok := s.h.Get(db); ok {
		return fmt.Errorf("%w: %s", fs.ErrExist, db)
	}
	// Beside a database LoadSQL made (in the test's temporary folder), else in a new one.
	dir := ""
	s.h.mu.Lock()
	for _, f := range s.h.dbs {
		dir = filepath.Dir(f)
		break
	}
	s.h.mu.Unlock()
	if dir == "" {
		var err error
		if dir, err = os.MkdirTemp("", "agenttest-db-"); err != nil {
			return err
		}
	}
	f, err := os.CreateTemp(dir, "made-*.db")
	if err != nil {
		return err
	}
	file := f.Name()
	f.Close()
	d, err := sql.Open("sqlite", writeDSN(file))
	if err != nil {
		return err
	}
	defer d.Close()
	tx, err := d.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return err
	}
	for _, t := range tables {
		if len(t.Columns) == 0 {
			continue
		}
		marks := strings.TrimSuffix(strings.Repeat("?, ", len(t.Columns)), ", ")
		q := "INSERT INTO " + t.Name + " (" + strings.Join(t.Columns, ", ") + ") VALUES (" + marks + ")"
		for _, row := range t.Rows {
			if _, err := tx.ExecContext(ctx, q, row...); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.h.mu.Lock()
	if s.h.dbs == nil {
		s.h.dbs = map[string]string{}
	}
	s.h.dbs[path.Clean(db)] = file
	s.h.mu.Unlock()
	s.h.Put(db, []byte("SQLite format 3\x00"), time.Now())
	return nil
}

// RemoveDB removes a database made by LoadSQL or MakeDB, with its -wal, -shm and -journal
// files on the fake machine.
func (s fakeSQL) RemoveDB(_ context.Context, db string) error {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	p := path.Clean(db)
	if f, ok := s.h.files[p]; !ok || f.dir {
		return fmt.Errorf("%w: %s", fs.ErrNotExist, db)
	}
	for _, x := range []string{p, p + "-wal", p + "-shm", p + "-journal"} {
		delete(s.h.files, x)
	}
	if file, ok := s.h.dbs[p]; ok {
		os.Remove(file)
		delete(s.h.dbs, p)
	}
	return nil
}
