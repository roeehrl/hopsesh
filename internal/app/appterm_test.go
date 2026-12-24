package app

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestAppTerminalRequests(t *testing.T) {
	a := &App{StateDir: t.TempDir()}
	ctx := context.Background()
	const id = "0123456789abcdef"

	// No app: no request is left behind, and the answer is at once.
	start := time.Now()
	if a.AskAppTerminal(ctx, "terminal-cli", id) || time.Since(start) > time.Second {
		t.Fatal("asked an app that is not running")
	}
	if err := a.AppTerminalBeat(); err != nil {
		t.Fatal(err)
	}
	// Only hopsesh's own verbs and ids are requests.
	for _, bad := range [][2]string{{"ls", id}, {"terminal-cli", "../x"}, {"terminal-cli", "short"}, {"", id}} {
		if a.AskAppTerminal(ctx, bad[0], bad[1]) {
			t.Errorf("asked for %v", bad)
		}
	}
	if err := os.WriteFile(a.appTermDir("requests", "rm.-rf"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := a.AppTerminalRequests(); len(got) != 0 {
		t.Errorf("a stray file is a request: %v", got)
	}
	if _, err := os.Stat(a.appTermDir("requests", "rm.-rf")); err == nil {
		t.Error("the stray file stayed")
	}

	// The app answers: opened, then refused.
	serve := func(opened bool) chan AppTermRequest {
		got := make(chan AppTermRequest, 1)
		go func() {
			for i := 0; i < 100; i++ {
				if rs := a.AppTerminalRequests(); len(rs) > 0 {
					a.AnswerAppTerminal(rs[0], opened)
					got <- rs[0]
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			close(got)
		}()
		return got
	}
	got := serve(true)
	if !a.AskAppTerminal(ctx, "terminal-step", id) {
		t.Fatal("the app opened it and the caller was told no")
	}
	if r := <-got; r.Verb != "terminal-step" || r.ID != id {
		t.Errorf("the app saw %+v", r)
	}
	got = serve(false)
	start = time.Now()
	if a.AskAppTerminal(ctx, "terminal-open", id) || time.Since(start) > 2*time.Second {
		t.Fatal("a refusal was not told at once")
	}
	<-got
	for _, d := range []string{"requests", "claimed"} {
		if left, _ := os.ReadDir(a.appTermDir(d)); len(left) != 0 {
			t.Errorf("%s is not empty: %v", d, left)
		}
	}

	// An app that went away: the old sign of life does not count.
	old := time.Now().Add(-time.Minute)
	_ = os.Chtimes(a.appTermDir("alive"), old, old)
	if a.AskAppTerminal(ctx, "terminal-cli", id) {
		t.Error("asked an app whose sign of life is old")
	}
	_ = a.AppTerminalBeat()
	a.AppTerminalGone()
	if a.AskAppTerminal(ctx, "terminal-cli", id) {
		t.Error("asked an app that said it is gone")
	}
}
