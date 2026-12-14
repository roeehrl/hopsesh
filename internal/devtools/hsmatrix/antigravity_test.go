package main

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/testkit/fakeagy"
)

// A conversation agy wrote is found by the text of its rows (its folder too, which agy
// keeps as a file:// URI), and a turn added as agy adds one is a new step the database
// still reads, with the conversation's text after it.
func TestAntigravityRowsAndTurn(t *testing.T) {
	gemini := t.TempDir()
	cwd := filepath.Join(t.TempDir(), "r001")
	const id = "a0a0a0a0-0000-4000-8000-00000000abcd"
	if err := fakeagy.Write(gemini, fakeagy.Conversation{ID: id, Dir: cwd, Turns: []fakeagy.Turn{{Prompt: "fix it hsm001xa0a0a0", Reply: "Edited"}}}); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(gemini, string(fakeagy.CLI), "conversations", id+".db")
	b, err := agyRows(file)
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if !agyHas(text, "fix it hsm001xa0a0a0") || !agyHas(text, cwd) || agyHas(text, filepath.Join(cwd, "elsewhere")) {
		t.Fatalf("rows: %q", text)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	if err := agyAddTurn(db, "and back again hsm001xa0a0a0", time.Now()); err != nil {
		t.Fatal(err)
	}
	db.Close()
	n, err := fakeagy.Check(file)
	if err != nil || n != 3 {
		t.Fatalf("after the turn: %d steps, %v", n, err)
	}
	after, err := agyRows(file)
	if err != nil || !agyHas(string(after), "and back again hsm001xa0a0a0") {
		t.Fatalf("the turn is not in the rows: %v", err)
	}
}
