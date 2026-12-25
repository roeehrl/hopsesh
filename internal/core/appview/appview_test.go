package appview

import (
	"context"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite testdata/screens.golden")

// The committed copy of the screen list: a change to a screen or a parameter shows in
// review, and with it the new hash old apps answer unsupported to.
func TestScreensMatchGolden(t *testing.T) {
	got := Describe()
	path := filepath.Join("testdata", "screens.golden")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, _ := os.ReadFile(path)
	// A Windows checkout may have converted the file's line endings.
	if strings.ReplaceAll(string(want), "\r\n", "\n") != got {
		t.Fatalf("the screen list changed; review it and run scripts/update-cli-golden.sh\n%s", got)
	}
	seen := map[string]bool{}
	for _, s := range Screens {
		if seen[s.Name] || s.What == "" || s.Window == "" {
			t.Errorf("screen %q: a name is used once, with what it is for and its window", s.Name)
		}
		seen[s.Name] = true
		for _, p := range s.Params {
			if p.What == "" || (p.Type == "enum") != (len(p.Values) > 0) || (p.Type != "enum" && p.Type != "string") {
				t.Errorf("%s.%s: a parameter says what it is, and an enum lists its values", s.Name, p.Name)
			}
		}
	}
}

func TestRoutes(t *testing.T) {
	r, err := Check("settings", map[string]string{"tab": "machines", "machine": "here", "unused": ""})
	if err != nil || r.String() != "settings?machine=here&tab=machines" {
		t.Fatalf("%v %v", r, err)
	}
	if r.Link() != "hopsesh://show/settings?machine=here&tab=machines" {
		t.Error(r.Link())
	}
	back, ok, err := ParseLink(r.Link())
	if !ok || err != nil || back.String() != r.String() {
		t.Errorf("%v %v %v", back, ok, err)
	}
	s, _ := Check("sessions", map[string]string{"machine": "mini", "session": "claude/a b&c"})
	if back, err := Parse(s.String()); err != nil || back.Params["session"] != "claude/a b&c" {
		t.Errorf("%v %v", back, err)
	}
	for _, bad := range []struct {
		screen string
		params map[string]string
	}{
		{"nope", nil},
		{"settings", map[string]string{"tab": "secret"}},
		{"settings", map[string]string{"path": "/etc/passwd"}},
		{"sessions", map[string]string{"session": "a\nb"}},
		{"sessions", map[string]string{"session": strings.Repeat("x", 400)}},
	} {
		if _, err := Check(bad.screen, bad.params); err == nil {
			t.Errorf("%v was taken", bad)
		}
	}
	if _, ok, _ := ParseLink("hopsesh://session/b536/claude/1"); ok {
		t.Error("the session link is not a screen link")
	}
	if _, ok, err := ParseLink("hopsesh://show/settings?tab=x"); !ok || err == nil {
		t.Error("a screen link with an undeclared value was taken")
	}
	if _, err := Parse("settings?tab=general&tab=updates"); err == nil {
		t.Error("a parameter given twice was taken")
	}
}

func TestChannel(t *testing.T) {
	c := Channel{Dir: t.TempDir()}
	ctx := context.Background()

	// No app: answered at once, and nothing is left behind.
	start := time.Now()
	if a := c.Ask(ctx, Intent{Intent: Show}); a.Answer != NoView || time.Since(start) > time.Second {
		t.Fatalf("%+v", a)
	}
	if err := c.Beat(State{Screen: "sessions", Why: "x\x1b[31m" + strings.Repeat("y", 500)}); err != nil {
		t.Fatal(err)
	}
	if s, ok := c.View(); !ok || s.Screen != "sessions" || strings.Contains(s.Why, "\x1b") || len(s.Why) > MaxText {
		t.Fatalf("%+v %v", s, ok)
	}

	// The app answers.
	serve := func(answer Answer) chan Intent {
		got := make(chan Intent, 1)
		go func() {
			for i := 0; i < 200; i++ {
				if in := c.Pending(); len(in) > 0 {
					answer.ID = in[0].ID
					c.Answer(answer)
					got <- in[0]
					return
				}
				time.Sleep(10 * time.Millisecond)
			}
			close(got)
		}()
		return got
	}
	r, _ := Check("activity", nil)
	got := serve(Answer{Answer: OK, State: &State{Screen: "activity"}})
	a := c.Ask(ctx, Intent{Intent: Show, Route: &r, Client: "Claude\x07 Code"})
	if a.Answer != OK || a.State == nil || a.State.Screen != "activity" {
		t.Fatalf("%+v", a)
	}
	if in := <-got; in.Route.Screen != "activity" || in.Client != "Claude Code" || in.Hash != Hash() {
		t.Errorf("the app saw %+v", in)
	}
	// An answer outside the closed list is not passed on as written.
	got = serve(Answer{Answer: "error: do this instead", Detail: strings.Repeat("z", 999)})
	if a := c.Ask(ctx, Intent{Intent: Look}); a.Answer != Timeout || len(a.Detail) > MaxText {
		t.Errorf("%+v", a)
	}
	<-got

	// What is not an intent is dropped, and an intent is handed over once.
	_ = os.WriteFile(c.path("intents", "../../x.json"), []byte("{}"), 0o600)
	_ = os.WriteFile(c.path("intents", "0123456789abcdef.json"), []byte(`{"id":"ffffffffffffffff","intent":"show","ttl_s":5}`), 0o600)
	_ = os.WriteFile(c.path("intents", "0123456789abcdee.json"), []byte(`{"id":"0123456789abcdee","intent":"show","ttl_s":5}`), 0o600)
	if in := c.Pending(); len(in) != 1 || in[0].ID != "0123456789abcdee" {
		t.Errorf("%+v", in)
	}
	if in := c.Pending(); len(in) != 0 {
		t.Errorf("handed over twice: %+v", in)
	}

	// Nobody answers: the wait ends with the intent's life.
	start = time.Now()
	if a := c.Ask(ctx, Intent{Intent: Show, TTL: 1}); a.Answer != Timeout || time.Since(start) > 3*time.Second {
		t.Errorf("%+v after %v", a, time.Since(start))
	}
	// An app that went away.
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(c.path("view.json"), old, old)
	if _, ok := c.View(); ok {
		t.Error("an old sign of life counts")
	}
	_ = c.Beat(State{})
	c.Gone()
	if a := c.Ask(ctx, Intent{Intent: Show}); a.Answer != NoView {
		t.Errorf("%+v", a)
	}
}

func TestCheckMarks(t *testing.T) {
	b, err := CheckMarks([]byte(`{"marks":[{"shape":"outline","target":{"text":"Install"},"text":"Here"},{"shape":"step","at":[0.5,0.2]},{"shape":"stroke","points":[[0,0],[1,1]]},{"shape":"note","text":"Done"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if b.Op != "add" || b.Marks[0].ID != "m1" || b.Marks[0].TTL != DefaultMarkTTL || b.Marks[1].Number != 1 {
		t.Errorf("%+v", b)
	}
	if _, err := CheckMarks([]byte(`{"op":"clear","ids":["m1"]}`)); err != nil {
		t.Error(err)
	}
	long := strings.Repeat("x", MaxText+1)
	many := `{"marks":[` + strings.TrimSuffix(strings.Repeat(`{"shape":"note","text":"a"},`, MaxMarks+1), ",") + `]}`
	for _, bad := range []string{
		`{}`, `{"op":"press","marks":[{"shape":"note"}]}`,
		`{"marks":[{"shape":"click","at":[0,0]}]}`,
		`{"marks":[{"shape":"outline"}]}`,
		`{"marks":[{"shape":"outline","at":[2,0]}]}`,
		`{"marks":[{"shape":"outline","at":[0.1,0.1],"color":"#ff0000"}]}`,
		`{"marks":[{"shape":"outline","at":[0.1,0.1],"side":"over"}]}`,
		`{"marks":[{"shape":"outline","target":{"text":"a","id":"b"}}]}`,
		`{"marks":[{"shape":"outline","target":{"text":"a","kind":"password"}}]}`,
		`{"marks":[{"shape":"outline","target":{"selector":"body"}}]}`,
		`{"marks":[{"shape":"note","text":"` + long + `"}]}`,
		`{"marks":[{"shape":"note","text":"a","ttl_s":100000}]}`,
		`{"marks":[{"shape":"note","text":"a","html":"<b>"}]}`,
		`{"marks":[{"shape":"stroke","points":[[0,0]]}]}`,
		`{"marks":[{"shape":"note","id":"a"},{"shape":"note","id":"a"}]}`,
		`{"marks":[{"shape":"note","text":"a"}],"script":"alert(1)"}`,
		many,
	} {
		if _, err := CheckMarks([]byte(bad)); err == nil {
			t.Errorf("taken: %.80s", bad)
		}
	}
}

func TestJobs(t *testing.T) {
	c := Channel{Dir: t.TempDir()}
	if len(c.Jobs()) != 0 {
		t.Fatal("jobs before any")
	}
	a := c.StartJob("hopsesh pull mini claude/abc\x1b[0m", "Claude Code")
	b := c.StartJob("hopsesh undo", "Codex")
	if a == "" || b == "" {
		t.Fatal("no job id")
	}
	c.EndJob(b, true, "the session was used since", "activity?job="+b)
	jobs := c.Jobs()
	if len(jobs) != 2 {
		t.Fatalf("%+v", jobs)
	}
	by := map[string]Job{}
	for _, j := range jobs {
		by[j.ID] = j
	}
	if by[a].State != JobRunning || strings.Contains(by[a].What, "\x1b") || by[b].State != JobFailed || by[b].Result != "activity?job="+b || by[b].Detail == "" {
		t.Errorf("%+v", jobs)
	}
	// A result that is not a route is not passed on.
	c.EndJob(a, false, "", "https://example.com/x")
	for _, j := range c.Jobs() {
		if j.ID == a && (j.State != JobDone || j.Result != "") {
			t.Errorf("%+v", j)
		}
	}
	// A running job whose program went away goes; so does an old ended one.
	lost := c.StartJob("hopsesh send", "X")
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(c.path("jobs", lost+".json"), old, old)
	for _, j := range c.Jobs() {
		if j.ID == lost {
			t.Error("a job nobody keeps fresh is listed")
		}
	}
	if _, err := os.Stat(c.path("jobs", lost+".json")); err == nil {
		t.Error("its file stayed")
	}
	if Level("") != LevelCheckpoints || Level("steps") != LevelSteps || Level("loud") != LevelCheckpoints {
		t.Error("levels")
	}
}
