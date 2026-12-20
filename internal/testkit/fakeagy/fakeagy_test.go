package fakeagy

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

const fixture = "../../../agents/antigravity/testdata/1.5.30"

// The embedded tables are the module's fixture: the tables agy 1.5.30 creates.
func TestSchemaIsTheFixtures(t *testing.T) {
	for name, got := range map[string]string{"conversation.sql": conversationSQL, "summaries.sql": summariesSQL} {
		want, err := os.ReadFile(filepath.Join(fixture, name))
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Errorf("%s differs from agents/antigravity/testdata/1.5.30", name)
		}
	}
}

type result struct {
	code           int
	stdout, stderr string
}

// run runs the stand-in with HOME at home.
func run(t *testing.T, home string, args ...string) result {
	t.Helper()
	var o, e bytes.Buffer
	env := map[string]string{"HOME": home}
	code := Main(Proc{Args: args, Dir: home, Stdout: &o, Stderr: &e, Getenv: func(k string) (string, bool) { v, ok := env[k]; return v, ok }})
	return result{code, o.String(), e.String()}
}

func TestVersion(t *testing.T) {
	if r := run(t, t.TempDir(), "--version"); r.code != 0 || r.stdout != "1.5.30\n" {
		t.Fatalf("%+v", r)
	}
	var o bytes.Buffer
	Main(Proc{Args: []string{"--version"}, Stdout: &o, Stderr: &o, Getenv: func(k string) (string, bool) {
		return map[string]string{"FAKE_AGY_VERSION": "1.6.2"}[k], k == "FAKE_AGY_VERSION"
	}})
	if o.String() != "1.6.2\n" {
		t.Fatalf("%q", o.String())
	}
}

func demoHome(t *testing.T) (home, demo string) {
	t.Helper()
	home = t.TempDir()
	demo = filepath.Join(home, "git", "demo")
	if err := Demo(filepath.Join(home, ".gemini"), demo); err != nil {
		t.Fatal(err)
	}
	return home, demo
}

func TestResume(t *testing.T) {
	home, _ := demoHome(t)
	if r := run(t, home, "-r", DemoMain); r.code != 0 || !strings.Contains(r.stdout, DemoMain+" (7 steps)") {
		t.Fatalf("%+v", r)
	}
	if r := run(t, home, "--conversation="+DemoMain, "-p", "hello", "--output-format", "json"); r.code != 0 || !strings.Contains(r.stdout, `"conversation_id":"`+DemoMain+`"`) {
		t.Fatalf("%+v", r)
	}
	// Missing, and the app's (which agy's store does not hold).
	for _, sid := range []string{"00000000-0000-4000-8000-000000000000", DemoAppConv, "../x"} {
		if r := run(t, home, "--resume", sid, "-p", "hi"); r.code != 1 || r.stderr != `conversation "`+sid+`" not found`+"\n" {
			t.Fatalf("%s: %+v", sid, r)
		}
	}
	// --gemini_dir moves the folder.
	other := t.TempDir()
	if err := os.Rename(filepath.Join(home, ".gemini"), filepath.Join(other, "g")); err != nil {
		t.Fatal(err)
	}
	if r := run(t, home, "--gemini_dir="+filepath.Join(other, "g"), "-r", DemoMain); r.code != 0 {
		t.Fatalf("%+v", r)
	}
	if r := run(t, home, "--gemini-dir", filepath.Join(other, "g"), "-r", DemoRenamed); r.code != 0 {
		t.Fatalf("%+v", r)
	}
}

// A conversation in a format hopsesh does not read is refused as unreadable.
func TestResumeChecksTheFormat(t *testing.T) {
	home := t.TempDir()
	c := Conversation{ID: "77777777-7777-4777-8777-777777777777", Dir: home, StepFormat: 1, Turns: []Turn{{Prompt: "p", Reply: "r"}}}
	if err := Write(filepath.Join(home, ".gemini"), c); err != nil {
		t.Fatal(err)
	}
	if r := run(t, home, "-r", c.ID); r.code != 1 || !strings.Contains(r.stderr, "unsupported step format 1") {
		t.Fatalf("%+v", r)
	}
}

func TestList(t *testing.T) {
	home := t.TempDir()
	if r := run(t, home, "conversations", "list"); r.code != 0 || r.stdout != "No saved conversations found.\n" {
		t.Fatalf("%+v", r)
	}
	home, _ = demoHome(t)
	r := run(t, home, "conversations", "list")
	if r.code != 0 {
		t.Fatalf("%+v", r)
	}
	lines := strings.Split(strings.TrimRight(r.stdout, "\n"), "\n")
	if !regexp.MustCompile(`^Saved conversations: 3 \(total [0-9.]+ KB\)$`).MatchString(lines[0]) || lines[1] != "" ||
		!regexp.MustCompile(`^ID +SIZE +MODIFIED +STATUS +TITLE$`).MatchString(lines[2]) || len(lines) != 6 {
		t.Fatalf("%q", r.stdout)
	}
	// agy's own store only (not the app's); the subagent's too; the cache's title, else none.
	for _, want := range []string{DemoMain + ` .* idle +Speed up the search index$`, DemoChild + ` .* idle +Time the search handler\.$`, DemoRenamed + ` .* idle +\(untitled\)$`} {
		if !regexp.MustCompile(`(?m)^` + want).MatchString(r.stdout) {
			t.Errorf("no line %q in\n%s", want, r.stdout)
		}
	}
	// By age, oldest first (agy 1.6.1: the subagent, whose last step is the earliest), and a note when --limit cuts the table short.
	if r := run(t, home, "conversations", "list", "--sort", "age", "--limit", "1"); r.code != 0 || !strings.Contains(r.stdout, "Saved conversations: 3") ||
		!strings.Contains(r.stdout, DemoChild) || strings.Contains(r.stdout, DemoRenamed) ||
		!strings.HasSuffix(r.stdout, "\nShowing 1 of 3 conversations (use --limit 0 to show all).\n") {
		t.Fatalf("%+v", r)
	}
	if r := run(t, home, "conversations", "list", "--sort", "name"); r.code != 1 || r.stderr != `Error: invalid --sort "name" (want size or age)`+"\n" {
		t.Fatalf("%+v", r)
	}
	if r := run(t, home, "conversations", "list", "--limit", "-1"); r.code != 1 || r.stderr != "Error: --limit must be non-negative\n" {
		t.Fatalf("%+v", r)
	}
	if r := run(t, home, "conversations", "list", "--limit", "x"); r.code != 1 || !strings.HasPrefix(r.stderr, "Usage: agy conversations list [flags]\n") ||
		!strings.HasSuffix(r.stderr, `Error: invalid value "x" for flag -limit: strconv.ParseInt: parsing "x": invalid syntax`+"\n") {
		t.Fatalf("%+v", r)
	}
}

// Whatever else agy does is not played: exit 2, saying so.
func TestRefusesTheRest(t *testing.T) {
	home := t.TempDir()
	for _, args := range [][]string{nil, {"-p", "hello"}, {"conversations", "clean"}, {"usage"}, {"login"}, {"--model", "x", "-r", "y"}, {"-c"}} {
		if r := run(t, home, args...); r.code != 2 || !strings.Contains(r.stderr, "stand-in agy does not implement") {
			t.Errorf("%q: %+v", args, r)
		}
	}
	if entries, _ := os.ReadDir(home); len(entries) != 0 {
		t.Errorf("the stand-in wrote %v", entries)
	}
}

// hopsesh reads what Write makes as it reads agy's: the module lists and previews the
// demo conversations through this machine's host.
func TestTheModuleReadsTheDemo(t *testing.T) {
	home, demo := demoHome(t)
	m := antigravity.New()
	ctx := context.Background()
	mach := &host.Machine{Name: "here", Local: true, Facts: host.Facts{Home: home, OS: runtime.GOOS, Env: map[string]string{}}}
	h, err := mach.For(ctx, m.Spec(), agent.Install{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	in, err := m.Detect(ctx, h)
	if err != nil || !in.Present {
		t.Fatalf("%+v %v", in, err)
	}
	ch, err := mach.For(ctx, m.Spec(), in, nil)
	if err != nil {
		t.Fatal(err)
	}
	l, err := m.List(ctx, ch, in)
	if err != nil || len(l.Errors) > 0 {
		t.Fatalf("%v %+v", err, l.Errors)
	}
	got := map[agent.SessionID]agent.Summary{}
	for _, s := range l.Sessions {
		got[s.Key.Session] = s
	}
	if len(got) != 3 || got[DemoChild].Key.Session != "" {
		t.Fatalf("%+v", l.Sessions)
	}
	main := got[DemoMain]
	if main.Title != "Speed up the search index" || main.Subagents != 1 || main.Size != 4 || main.CWD != demo || main.GitBranch != "main" {
		t.Fatalf("%+v", main)
	}
	if r := got[DemoRenamed]; r.Title != "Parser notes" || r.TitleSource != "custom" {
		t.Fatalf("%+v", r)
	}
	if a := got[DemoAppConv]; len(a.Kinds) != 1 || a.Kinds[0] != "app" {
		t.Fatalf("%+v", a)
	}
	p, err := m.Preview(ctx, ch, in, main, 4)
	if err != nil {
		t.Fatal(err)
	}
	var texts []string
	for _, it := range p.Items {
		texts = append(texts, string(it.Role)+": "+it.Text)
	}
	if !strings.Contains(strings.Join(texts, "\n"), "Done: the index is built once and kept.") {
		t.Fatalf("%q", texts)
	}
}
