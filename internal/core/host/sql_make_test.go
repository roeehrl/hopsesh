package host

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

const makeSchema = `CREATE TABLE t (id integer, name text, data blob, score real, PRIMARY KEY (id));
CREATE INDEX t_name ON t(name);
PRAGMA user_version = 7;`

func TestMakeDB(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db := filepath.Join(dir, "conversations", "a.db")
	rows := []agent.SQLTable{{Name: "t", Columns: []string{"id", "name", "data", "score"}, Rows: [][]any{
		{int64(1), "one", []byte{0, 1, 2}, 1.5},
		{int64(2), nil, nil, nil},
	}}}
	if err := (localSQL{}).MakeDB(ctx, db, makeSchema, rows, 0o600); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(db)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
	got, err := localSQL{}.Batch(ctx, db, []agent.Statement{
		{Query: "SELECT user_version FROM pragma_user_version()"},
		{Query: "SELECT id, name, data, score FROM t ORDER BY id"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if v := got[0].Rows[0].Int("user_version"); v != 7 {
		t.Errorf("user_version %d", v)
	}
	r := got[1].Rows
	if len(r) != 2 || r[0].String("name") != "one" || !bytes.Equal(r[0]["data"].([]byte), []byte{0, 1, 2}) || r[0]["score"] != 1.5 || r[1]["name"] != nil || r[1]["data"] != nil {
		t.Errorf("rows %v", r)
	}
	// Not in WAL mode (the header's read and write versions are 1, not 2).
	if b, _ := os.ReadFile(db); len(b) < 20 || b[18] != 1 || b[19] != 1 {
		t.Errorf("the database is not in rollback-journal mode")
	}
	// Nothing but the database is left in the folder.
	entries, _ := os.ReadDir(filepath.Dir(db))
	if len(entries) != 1 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("left %v", names)
	}
	// A database already there stays.
	before, _ := os.ReadFile(db)
	if err := (localSQL{}).MakeDB(ctx, db, makeSchema, nil, 0o600); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("over an existing one: %v", err)
	}
	if after, _ := os.ReadFile(db); !bytes.Equal(before, after) {
		t.Fatal("the existing database changed")
	}
	// A schema that does more than create tables is refused, and leaves nothing.
	other := filepath.Join(dir, "b.db")
	for _, bad := range []string{
		"ATTACH DATABASE '" + filepath.Join(dir, "x.db") + "' AS x; CREATE TABLE x.t (a);",
		"CREATE TABLE t (a); CREATE TRIGGER tr AFTER INSERT ON t BEGIN SELECT 1; END;",
		"CREATE VIEW v AS SELECT 1;",
	} {
		if err := (localSQL{}).MakeDB(ctx, other, bad, nil, 0o600); err == nil {
			t.Errorf("made %q", bad)
		}
		if _, err := os.Stat(other); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%q left a database", bad)
		}
	}
	if err := (localSQL{}).MakeDB(ctx, "rel.db", makeSchema, nil, 0o600); !errors.Is(err, agent.ErrDenied) {
		t.Errorf("a relative path: %v", err)
	}
}

func TestRemoveDB(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	db := filepath.Join(dir, "a.db")
	if err := (localSQL{}).MakeDB(ctx, db, makeSchema, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"-wal", "-shm"} {
		if err := os.WriteFile(db+s, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := (localSQL{}).RemoveDB(ctx, db); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left %d files", len(entries))
	}
	if err := (localSQL{}).RemoveDB(ctx, db); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("again: %v", err)
	}
	if err := os.Mkdir(db, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := (localSQL{}).RemoveDB(ctx, db); !errors.Is(err, agent.ErrDenied) {
		t.Fatalf("a folder: %v", err)
	}
}
