package e2e

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/testkit/fakeagy"
)

// The stand-in agy answers what hopsesh relies on as the installed agy does
// (HOPSESH_REAL_AGENTS=1; the nightly job installs agy on its runners). Each side runs
// with a home and a gemini folder of its own (--gemini_dir on every call), never this
// machine's ~/.gemini, and only commands that run no turn and need no sign-in:
// --version and `conversations list`. The same made-up conversations are written into
// both. Exit codes, the first line, the table's columns and each row's id and title must
// match (sizes, times and version numbers are normalized).
//
// Opening a conversation (-r) is not compared: with a conversation that exists it would
// start a turn, and a change in how a missing one is answered could too.
func TestRealAgyMatchesStandIn(t *testing.T) {
	realAgy := realAgents(t, "agy")
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is linked in, which needs a POSIX system here")
	}
	root := t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	standIn := filepath.Join(root, "standin-bin", "agy")
	if err := os.MkdirAll(filepath.Dir(standIn), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(self, standIn); err != nil {
		t.Fatal(err)
	}
	type side struct{ bin, home, gemini string }
	sides := map[string]side{}
	for _, name := range []string{"real", "standin"} {
		home := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Join(home, "demo"), 0o700); err != nil {
			t.Fatal(err)
		}
		bin := realAgy
		if name == "standin" {
			bin = standIn
		}
		sides[name] = side{bin, home, filepath.Join(home, ".gemini")}
	}
	run := func(s side, args ...string) (int, string, string) {
		cmd := exec.Command(s.bin, append([]string{"--gemini_dir=" + s.gemini}, args...)...)
		cmd.Dir = s.home
		cmd.Env = append(os.Environ(), "HOME="+s.home, "USERPROFILE="+s.home, "FAKE_AGY_HOLD=", "FAKE_AGY_VERSION=")
		var o, e bytes.Buffer
		cmd.Stdout, cmd.Stderr = &o, &e
		err := cmd.Run()
		code := 0
		if x, ok := err.(*exec.ExitError); ok {
			code = x.ExitCode()
		} else if err != nil {
			t.Fatalf("%s %v: %v", s.bin, args, err)
		}
		return code, o.String(), e.String()
	}
	version := regexp.MustCompile(`\b\d+\.\d+\.\d+\b`)
	size := regexp.MustCompile(`\b\d+(\.\d+)? ?(B|KB|MB|GB|KiB|MiB|GiB)\b`)
	columns := regexp.MustCompile(`\s{2,}`)
	norm := func(s side, out string) string {
		out = strings.ReplaceAll(out, s.home, "$HOME")
		lines := strings.Split(strings.TrimSpace(out), "\n")
		first := size.ReplaceAllString(version.ReplaceAllString(lines[0], "<version>"), "<size>")
		var header string
		var rows []string
		for _, l := range lines[1:] {
			f := columns.Split(strings.TrimSpace(l), -1)
			switch {
			case len(f) > 0 && f[0] == "ID":
				header = strings.Join(f, " | ")
			case header != "" && len(f) >= 2:
				rows = append(rows, f[0]+" "+strconv.Quote(f[len(f)-1]))
			}
		}
		slices.Sort(rows)
		return first + " || " + header + " || " + strings.Join(rows, ", ")
	}
	compare := func(name string, args ...string) {
		t.Helper()
		var got [2]string
		for i, n := range []string{"real", "standin"} {
			s := sides[n]
			code, o, e := run(s, args...)
			got[i] = "exit " + strconv.Itoa(code) + " | " + norm(s, o) + " | " + norm(s, e)
		}
		if got[0] != got[1] {
			t.Errorf("%s:\n  agy:      %s\n  stand-in: %s", name, got[0], got[1])
		} else {
			t.Logf("%s: %s", name, got[0])
		}
	}

	compare("version", "--version")
	compare("an empty list", "conversations", "list")
	at := func(h int) time.Time { return fakeagy.DefaultStart.Add(time.Duration(h) * time.Hour) }
	for _, s := range sides {
		demo := filepath.Join(s.home, "demo")
		if err := fakeagy.Write(s.gemini,
			fakeagy.Conversation{ID: "11111111-1111-4111-8111-111111111111", Dir: demo, Start: at(1), Title: "Speed up the search index", Turns: []fakeagy.Turn{
				{Prompt: "The search page is slow. Find out why.", Reply: "The index is rebuilt on every request.", Tools: []string{"read_file"}}}},
			fakeagy.Conversation{ID: "22222222-2222-4222-8222-222222222222", Dir: demo, Parent: "11111111-1111-4111-8111-111111111111", Nesting: 1, Start: at(2),
				Turns: []fakeagy.Turn{{Prompt: "Time the search handler.", Reply: "It takes 840 ms."}}},
			fakeagy.Conversation{ID: "33333333-3333-4333-8333-333333333333", Dir: demo, Uncached: true, Start: at(3),
				Turns: []fakeagy.Turn{{Prompt: "Explain how the query parser works.", Reply: "It splits the query into terms."}}},
			fakeagy.Conversation{ID: "55555555-5555-4555-8555-555555555555", Store: fakeagy.App, Dir: demo, Start: at(4), Title: "Release plan",
				Turns: []fakeagy.Turn{{Prompt: "Plan the next release.", Reply: "Here is a plan."}}},
		); err != nil {
			t.Fatal(err)
		}
	}
	compare("a list", "conversations", "list")
	compare("a list by age, one shown", "conversations", "list", "--sort", "age", "--limit", "1")
	compare("a list with a bad sort", "conversations", "list", "--sort", "name")
}
