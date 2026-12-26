package host

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// windowsMachine is a Windows machine reached over SSH with hopsesh there, answered by
// ServeSQL in this process.
func windowsMachine(serve sqlServer) *Machine {
	return &Machine{Name: "there", sqlServe: serve, Facts: Facts{OS: "windows", Home: `C:\Users\u`,
		Binaries: map[string]agent.BinaryFact{Hopsesh.Name: {Path: `C:\hopsesh.exe`}}}}
}

func servedHere(asked *int) sqlServer {
	return func(ctx context.Context, request []byte) (agent.Result, error) {
		if request == nil {
			*asked++
			return agent.Result{Stdout: []byte(SQLProtocolLine() + "\r\n")}, nil
		}
		var out bytes.Buffer
		err := ServeSQL(ctx, bytes.NewReader(request), &out)
		return agent.Result{Stdout: out.Bytes()}, err
	}
}

// A Windows machine's databases are read by hopsesh there, and read the same as here: the
// types, bytes, text that is not UTF-8, columns without rows, and the refusals.
func TestWindowsReadsThroughHopsesh(t *testing.T) {
	ctx := context.Background()
	file := filepath.Join(t.TempDir(), "a b ü.db")
	d, err := sql.Open("sqlite", file)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE TABLE session (id TEXT, n INTEGER, r REAL, b BLOB, x TEXT)",
		"CREATE TABLE credential (value TEXT)",
		"INSERT INTO session VALUES ('ses_a', 9007199254740993, 2.0, x'00ff41', NULL), ('日本 \"q\"', -1, 1e300, x'01', CAST(x'ff41' AS TEXT))",
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	asked := 0
	m := windowsMachine(servedHere(&asked))
	allow, deny := []string{"session"}, []string{"credential"}
	there := m.SQL().(agent.SQLTableLimiter).Only(allow, deny)
	here := localSQL{}.Only(allow, deny)
	stmts := []agent.Statement{
		{Query: "SELECT id, n, r, b, x FROM session WHERE n < ? ORDER BY n", Args: []any{int64(1) << 60}},
		{Query: "SELECT id, r FROM session WHERE id = ?", Args: []any{"none"}},
	}
	want, err := here.Batch(ctx, file, stmts)
	if err != nil {
		t.Fatal(err)
	}
	got, err := there.Batch(ctx, file, stmts)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("read there:\n%#v\nhere:\n%#v", got, want)
	}
	if len(want[0].Rows) != 2 || want[0].Rows[1].Int("n") != 9007199254740993 {
		t.Fatalf("the rows compared: %#v", want)
	}
	cols, err := there.Columns(ctx, file, "session")
	if err != nil || strings.Join(cols, ",") != "id,n,r,b,x" {
		t.Fatalf("columns: %v %v", cols, err)
	}
	if _, err := there.Query(ctx, file, "SELECT value FROM credential"); !errors.Is(err, agent.ErrDenied) {
		t.Errorf("a denied table: %v", err)
	}
	if _, err := there.Query(ctx, file+".none", "SELECT id FROM session"); !errors.Is(err, agent.ErrNotInstalled) {
		t.Errorf("a missing database: %v", err)
	}
	if _, err := there.Batch(ctx, file, []agent.Statement{{Query: "SELECT id FROM session", Limits: agent.SQLLimits{MaxRows: 1}}}); !errors.Is(err, agent.ErrTooLarge) {
		t.Errorf("over its limit: %v", err)
	}
	if _, err := m.SQL().Query(ctx, file, "SELECT id FROM session"); !errors.Is(err, agent.ErrDenied) {
		t.Errorf("an unlimited read: %v", err)
	}
	if asked != 1 {
		t.Errorf("asked hopsesh there %d times whether it reads", asked)
	}
}

// hopsesh there checks a request itself, whatever the asking side let through.
func TestServeSQLChecksTheRequest(t *testing.T) {
	for _, q := range []string{"DELETE FROM session", "SELECT value FROM credential", "SELECT id FROM other", "SELECT 1; SELECT 2"} {
		var out bytes.Buffer
		req := `{"db":"/nowhere.db","allow":["session"],"deny":["credential"],"stmts":[{"q":"` + q + `"}]}`
		if err := ServeSQL(context.Background(), strings.NewReader(req), &out); err != nil || !strings.Contains(out.String(), `"kind":"denied"`) {
			t.Errorf("%s: %v %s", q, err, out.String())
		}
	}
}

// Without hopsesh there, or with one from before it read databases for another machine,
// there is no reader; the answer is kept.
func TestWindowsWithoutAReader(t *testing.T) {
	asked := 0
	old := windowsMachine(func(context.Context, []byte) (agent.Result, error) {
		asked++
		return agent.Result{Code: 1, Stderr: []byte(`error: unknown command "sql" for "hopsesh"`)}, nil
	})
	for range 2 {
		if old.SQL() != nil {
			t.Error("a reader through an older hopsesh")
		}
	}
	if asked != 1 {
		t.Errorf("asked an older hopsesh %d times whether it reads", asked)
	}
	none := windowsMachine(func(context.Context, []byte) (agent.Result, error) {
		t.Error("ran hopsesh where it is not")
		return agent.Result{}, nil
	})
	none.Facts.Binaries = nil
	if none.SQL() != nil {
		t.Error("a reader without hopsesh")
	}
}
