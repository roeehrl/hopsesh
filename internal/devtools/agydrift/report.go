package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type report struct {
	binary   string
	files    int
	testdata string
	schema   []finding
	db       []finding
}

func (r *report) failed() bool {
	for _, f := range append(append([]finding(nil), r.schema...), r.db...) {
		if f.Bad {
			return true
		}
	}
	return false
}

func count(fs []finding) (n, bad, notes int) {
	for _, f := range fs {
		n++
		if f.Bad {
			bad++
		} else if f.Note != "" {
			notes++
		}
	}
	return
}

// write prints the report: a verdict, then every fact that changed (or carries a note).
func (r *report) write(w io.Writer) {
	sn, sb, snote := count(r.schema)
	dn, db, dnote := count(r.db)
	fmt.Fprintf(w, "## agydrift: %s\n\n", r.binary)
	if r.failed() {
		fmt.Fprintf(w, "**Mismatch:** %d of hopsesh's schema facts and %d database facts no longer match this agy.\n\n", sb, db)
	} else {
		fmt.Fprintf(w, "Everything hopsesh relies on matches.\n\n")
	}
	fmt.Fprintf(w, "- Protobuf: %d descriptor files in the binary; %d facts of hopsesh's partial schema compared (messages, field numbers, wire kinds, message types, repeated, enum values): %d changed, %d noted.\n", r.files, sn, sb, snote)
	fmt.Fprintf(w, "- Databases: %d facts compared with %s: %d changed, %d noted.\n", dn, r.testdata, db, dnote)
	for _, part := range []struct {
		title string
		fs    []finding
	}{{"Partial schema (agents/antigravity/pb)", r.schema}, {"Databases", r.db}} {
		var rows []finding
		for _, f := range part.fs {
			if !f.ok() {
				rows = append(rows, f)
			}
		}
		if len(rows) == 0 {
			continue
		}
		fmt.Fprintf(w, "\n### %s\n\n| | where | hopsesh | this agy | note |\n|---|---|---|---|---|\n", part.title)
		for _, f := range rows {
			mark := "note"
			if f.Bad {
				mark = "**changed**"
			}
			fmt.Fprintf(w, "| %s | `%s` | %s | %s | %s |\n", mark, f.At, cell(f.Want), cell(orNone(f.Got)), cell(f.Note))
		}
	}
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

func cell(s string) string { return strings.ReplaceAll(strings.ReplaceAll(s, "|", `\|`), "\n", " ") }

// snapshot writes every compared fact, one per line, so the drift probe can diff this
// week's with last week's. Only what hopsesh's own schema and testdata name is written:
// never the binary's descriptors.
func (r *report) snapshot(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for name, fs := range map[string][]finding{"agy-schema.tsv": r.schema, "agy-db.tsv": r.db} {
		var b strings.Builder
		b.WriteString("where\thopsesh\tagy\tstate\n")
		for _, f := range fs {
			state := "ok"
			if f.Bad {
				state = "changed: " + f.Note
			} else if f.Note != "" {
				state = "note: " + f.Note
			}
			fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", f.At, f.Want, f.Got, state)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(b.String()), 0o644); err != nil {
			return err
		}
	}
	return nil
}
