package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	_ "modernc.org/sqlite"
)

// The databases hopsesh reads: a conversation's (conversations/<id>.db, every table, as a
// move carries all of them) and the summaries cache's tables it lists from. Their schema
// as hopsesh was tested with it is the testdata's SQL; agy makes these databases only
// when a conversation runs (a model turn), so the binary is what is compared: the CREATE
// TABLE statements it holds, else the gorm column tags of the table's record type
// (`gorm:"column:step_format;not null;default:0"`).

// dbTables are the tables compared, by database file.
var dbTables = map[string][]string{
	"conversation.sql": {"trajectory_meta", "steps", "gen_metadata", "executor_metadata", "parent_references", "trajectory_metadata_blob", "battle_mode_infos"},
	"summaries.sql":    {"conversation_summaries", "conversation_parents"},
}

// column is a column as SQLite reports it.
type column struct {
	Name    string
	Type    string // upper case; "" when only a tag was found (tags carry no type)
	NotNull bool
	Default string // normalized: no quotes, lower case; "" for none
	PK      bool
}

func (c column) String() string {
	var b strings.Builder
	b.WriteString(c.Name)
	if c.Type != "" {
		b.WriteString(" " + c.Type)
	}
	if c.PK {
		b.WriteString(" primary key")
	}
	if c.NotNull {
		b.WriteString(" not null")
	}
	if c.Default != "" {
		b.WriteString(" default " + c.Default)
	}
	return b.String()
}

// tested is the schema hopsesh was tested with: table → columns, and each file's user_version.
type tested struct {
	tables   map[string][]column
	versions map[string]int
}

// loadTested reads the testdata folder's conversation.sql and summaries.sql.
func loadTested(dir string) (*tested, error) {
	t := &tested{tables: map[string][]column{}, versions: map[string]int{}}
	files := make([]string, 0, len(dbTables))
	for f := range dbTables {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			return nil, err
		}
		db, err := sql.Open("sqlite", "file::memory:?mode=memory")
		if err != nil {
			return nil, err
		}
		db.SetMaxOpenConns(1)
		if _, err := db.Exec(string(b)); err != nil {
			db.Close()
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		var v int
		if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
			db.Close()
			return nil, err
		}
		t.versions[f] = v
		for _, tb := range dbTables[f] {
			cols, err := tableInfo(db, tb)
			if err != nil {
				db.Close()
				return nil, fmt.Errorf("%s: %w", f, err)
			}
			if len(cols) == 0 {
				db.Close()
				return nil, fmt.Errorf("%s: no table %s", f, tb)
			}
			t.tables[tb] = cols
		}
		db.Close()
	}
	return t, nil
}

func tableInfo(db *sql.DB, table string) ([]column, error) {
	rows, err := db.Query(`SELECT name, type, "notnull", dflt_value, pk FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []column
	for rows.Next() {
		var c column
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&c.Name, &c.Type, &c.NotNull, &dflt, &pk); err != nil {
			return nil, err
		}
		c.Type, c.Default, c.PK = strings.ToUpper(c.Type), normDefault(dflt.String), pk > 0
		out = append(out, c)
	}
	return out, rows.Err()
}

// normDefault makes "main", 'main' and main the same, and FALSE false; an empty string
// ("" or ”) is ”, so it differs from no default.
func normDefault(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		if s = s[1 : len(s)-1]; s == "" {
			return "''"
		}
	}
	return strings.ToLower(s)
}

// createStatements are the binary's CREATE TABLE statements for a table: each from its
// keyword to the parenthesis that closes its columns (and WITHOUT ROWID after it).
func createStatements(data []byte, table string) []string {
	seen := map[string]bool{}
	var out []string
	for _, head := range []string{"CREATE TABLE IF NOT EXISTS " + table, "CREATE TABLE " + table} {
		for off := 0; ; {
			i := bytes.Index(data[off:], []byte(head))
			if i < 0 {
				break
			}
			start := off + i
			off = start + len(head)
			j := off
			for j < len(data) && (data[j] == ' ' || data[j] == '\t' || data[j] == '\n') {
				j++
			}
			if j >= len(data) || data[j] != '(' {
				continue // another table whose name starts with this one's
			}
			depth, end := 0, -1
			for k := j; k < len(data) && k < j+8192; k++ {
				if data[k] == '(' {
					depth++
				} else if data[k] == ')' {
					if depth--; depth == 0 {
						end = k + 1
						break
					}
				}
			}
			if end < 0 {
				continue
			}
			stmt := string(data[start:end])
			if bytes.HasPrefix(data[end:], []byte(" WITHOUT ROWID")) {
				stmt += " WITHOUT ROWID"
			}
			if !seen[stmt] {
				seen[stmt] = true
				out = append(out, stmt)
			}
		}
	}
	return out
}

// columnsOf runs a CREATE TABLE statement in a scratch in-memory database and reads its columns.
func columnsOf(stmt, table string) ([]column, error) {
	db, err := sql.Open("sqlite", "file::memory:?mode=memory")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(stmt); err != nil {
		return nil, err
	}
	return tableInfo(db, table)
}

// gormTag is one `gorm:"…"` struct tag naming a column.
var gormTag = regexp.MustCompile(`gorm:"([^"]{0,300})"`)

// gormColumns are the binary's gorm tags by column name: each tag's not null and default.
func gormColumns(data []byte) map[string][]column {
	out := map[string][]column{}
	for _, m := range gormTag.FindAllSubmatch(data, -1) {
		var c column
		for _, opt := range strings.Split(string(m[1]), ";") {
			k, v, _ := strings.Cut(opt, ":")
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "column":
				c.Name = v
			case "not null":
				c.NotNull = true
			case "default":
				c.Default = normDefault(v)
			case "primarykey", "primary_key":
				c.PK = true
			}
		}
		if c.Name != "" {
			out[c.Name] = append(out[c.Name], c)
		}
	}
	return out
}

// compareDB checks each table hopsesh reads: with the binary's CREATE TABLE statements
// when it holds any (every column, its type, key, not null and default, and no column
// added), else each column's gorm tag (not null and default; tags carry no type, and a
// column added to the record is not seen). The databases' user_version is a number in
// agy's code, not in its data: it is listed as not checked here (hopsesh's format gate
// refuses a conversation of another version when it reads one).
func compareDB(data []byte, t *tested) []finding {
	var out []finding
	tags := gormColumns(data)
	files := make([]string, 0, len(dbTables))
	for f := range dbTables {
		files = append(files, f)
	}
	sort.Strings(files)
	for _, f := range files {
		for _, tb := range dbTables[f] {
			want := t.tables[tb]
			if stmts := createStatements(data, tb); len(stmts) > 0 {
				for _, s := range stmts {
					out = append(out, compareCreate(tb, s, want)...)
				}
				continue
			}
			for _, c := range want {
				fd := finding{At: tb + "." + c.Name, Want: c.String()}
				cands := tags[c.Name]
				switch {
				case len(cands) == 0:
					fd.Bad, fd.Note = true, "no CREATE TABLE and no column tag in the binary"
				default:
					var seen []string
					for _, g := range cands {
						if g.NotNull == c.NotNull && g.Default == c.Default {
							fd.Got = "tag " + g.String()
							break
						}
						seen = append(seen, g.String())
					}
					if fd.Got == "" {
						fd.Got = "tags: " + strings.Join(uniq(seen), " | ")
						fd.Bad, fd.Note = true, "no column tag with the same not null and default"
					}
				}
				out = append(out, fd)
			}
		}
		out = append(out, finding{At: strings.TrimSuffix(f, ".sql") + " user_version", Want: fmt.Sprint(t.versions[f]),
			Got: "not in the binary's data", Note: "not checked here (hopsesh's format gate refuses another version)"})
	}
	return out
}

// compareCreate compares one CREATE TABLE statement of the binary with the tested columns.
func compareCreate(table, stmt string, want []column) []finding {
	got, err := columnsOf(stmt, table)
	if err != nil {
		return []finding{{At: table, Want: "a CREATE TABLE that SQLite runs", Got: firstLine(stmt), Bad: true, Note: err.Error()}}
	}
	byName := map[string]column{}
	for _, c := range got {
		byName[c.Name] = c
	}
	var out []finding
	for _, c := range want {
		fd := finding{At: table + "." + c.Name, Want: c.String()}
		g, ok := byName[c.Name]
		switch {
		case !ok:
			fd.Bad, fd.Note = true, "the column is gone"
		case g.Type != c.Type || g.NotNull != c.NotNull || g.Default != c.Default || g.PK != c.PK:
			fd.Got, fd.Bad, fd.Note = g.String(), true, "the column changed"
		default:
			fd.Got = g.String()
		}
		delete(byName, c.Name)
		out = append(out, fd)
	}
	extra := make([]string, 0, len(byName))
	for n := range byName {
		extra = append(extra, n)
	}
	sort.Strings(extra)
	for _, n := range extra {
		out = append(out, finding{At: table + "." + n, Got: byName[n].String(), Bad: true, Note: "a column hopsesh does not know (a move carries the tested columns only)"})
	}
	return out
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

func uniq(s []string) []string {
	sort.Strings(s)
	out := s[:0]
	for i, v := range s {
		if i == 0 || v != s[i-1] {
			out = append(out, v)
		}
	}
	return out
}
