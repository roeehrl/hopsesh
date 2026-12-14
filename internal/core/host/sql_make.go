package host

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// MakeDB writes a new database at db (agent.SQLMaker): the schema and rows go into a
// temporary file beside it, which is synced and then linked to db, so a program that lists
// the folder never sees a part of it, and a database already at db is never replaced. The
// connection may only create tables and indexes, insert, and set user_version: nothing is
// attached, and no function reaches a file.
func (s localSQL) MakeDB(ctx context.Context, db, schema string, tables []agent.SQLTable, perm fs.FileMode) error {
	if !filepath.IsAbs(db) {
		return fmt.Errorf("%w: %q is not a database path", agent.ErrDenied, db)
	}
	if _, err := os.Lstat(db); err == nil {
		return fmt.Errorf("%w: %s", fs.ErrExist, db)
	}
	dir := filepath.Dir(db)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var nonce [6]byte
	_, _ = rand.Read(nonce[:])
	// Not *.db: agents list their conversations by that suffix.
	tmp := db + ".hopsesh-" + hex.EncodeToString(nonce[:]) + ".tmp"
	defer os.Remove(tmp)
	defer os.Remove(tmp + "-journal")
	if err := writeNewDB(ctx, tmp, schema, tables); err != nil {
		return err
	}
	f, err := os.OpenFile(tmp, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := os.Chmod(tmp, perm); err != nil {
		return err
	}
	if err := os.Link(tmp, db); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%w: %s", fs.ErrExist, db)
		}
		// A file system without hard links: rename, after looking once more.
		if _, e := os.Lstat(db); e == nil {
			return fmt.Errorf("%w: %s", fs.ErrExist, db)
		}
		if err := os.Rename(tmp, db); err != nil {
			return err
		}
	}
	syncDir(dir)
	return nil
}

// syncDir makes a folder's new entries durable, where the system can.
func syncDir(dir string) {
	if runtime.GOOS == "windows" {
		return
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// writeNewDB makes the database file at p from the schema and rows, in one transaction.
func writeNewDB(ctx context.Context, p, schema string, tables []agent.SQLTable) error {
	d, err := sql.Open("sqlite", "file:"+uriPath(p, runtime.GOOS == "windows")+"?_pragma=busy_timeout(2000)&_pragma=journal_mode(DELETE)")
	if err != nil {
		return err
	}
	defer d.Close()
	d.SetMaxOpenConns(1)
	conn, err := d.Conn(ctx)
	if err != nil {
		return sqlError(err)
	}
	defer conn.Close()
	if _, err := sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_ATTACHED, 0); err != nil {
		return err
	}
	if err := conn.Raw(func(dc any) error {
		r, ok := dc.(sqlite.AuthorizerRegisterer)
		if !ok {
			return errors.New("the SQLite driver has no authorizer")
		}
		return r.RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, arg1, arg2, _, _ string) sqlite.AuthorizerReturnCode {
			if makeAuthorized(int(action), arg1, arg2) {
				return sqlite.AuthorizerOK
			}
			return sqlite.AuthorizerDeny
		})
	}); err != nil {
		return err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return sqlError(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("the database's schema: %w", sqlError(err))
	}
	for _, t := range tables {
		if len(t.Columns) == 0 {
			continue
		}
		cols := make([]string, len(t.Columns))
		marks := make([]string, len(t.Columns))
		for i, c := range t.Columns {
			cols[i], marks[i] = quoteIdent(c), "?"
		}
		st, err := tx.PrepareContext(ctx, "INSERT INTO "+quoteIdent(t.Name)+" ("+strings.Join(cols, ", ")+") VALUES ("+strings.Join(marks, ", ")+")")
		if err != nil {
			return fmt.Errorf("the table %s: %w", t.Name, sqlError(err))
		}
		for _, row := range t.Rows {
			if len(row) != len(t.Columns) {
				st.Close()
				return fmt.Errorf("a row of %s has %d values for %d columns", t.Name, len(row), len(t.Columns))
			}
			if _, err := st.ExecContext(ctx, row...); err != nil {
				st.Close()
				return fmt.Errorf("a row of %s: %w", t.Name, sqlError(err))
			}
		}
		st.Close()
	}
	return sqlError(tx.Commit())
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// SQLite's authorizer action codes MakeDB allows, beside sqlRead, sqlSelect,
// sqlTransaction and sqlFunction (sqlite3.h).
const (
	sqlCreateIndex = 1
	sqlCreateTable = 2
	sqlInsert      = 18
	sqlUpdate      = 23
	sqlReindex     = 27 // asked as an index is created
)

// makeAuthorized is MakeDB's authorizer: tables, indexes and rows in the new file, and
// user_version; SQLite's own bookkeeping (its schema table) as it creates them.
func makeAuthorized(action int, arg1, arg2 string) bool {
	switch action {
	case sqlCreateIndex, sqlCreateTable, sqlInsert, sqlRead, sqlSelect, sqlTransaction, sqlReindex:
		return true
	case sqlUpdate:
		return strings.HasPrefix(strings.ToLower(arg1), "sqlite_")
	case sqlPragma:
		return strings.EqualFold(arg1, "user_version") || strings.EqualFold(arg1, "journal_mode") && arg2 == ""
	case sqlFunction:
		switch strings.ToLower(arg2) {
		case "load_extension", "readfile", "writefile", "edit", "fts3_tokenizer":
			return false
		}
		return true
	}
	return false
}

// RemoveDB removes a database with its -wal, -shm and -journal files (agent.SQLMaker).
func (s localSQL) RemoveDB(_ context.Context, db string) error {
	if !filepath.IsAbs(db) {
		return fmt.Errorf("%w: %q is not a database path", agent.ErrDenied, db)
	}
	fi, err := os.Lstat(db)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%w: %s is not a database file", agent.ErrDenied, db)
	}
	if err := os.Remove(db); err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := os.Remove(db + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	syncDir(filepath.Dir(db))
	return nil
}
