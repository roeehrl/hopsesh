package appctl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// fake is a Controller over made-up apps and processes: nothing real is quit or signalled.
type fake struct {
	running   map[string]bool
	alive     map[int]bool
	quitDelay int          // Running polls before a quit app reports gone (-1: never)
	stubborn  map[int]bool // processes that ignore Terminate
	polls     map[string]int
	quitErr   error
	launchErr error
	calls     []string
}

func newFake() *fake {
	return &fake{running: map[string]bool{}, alive: map[int]bool{}, stubborn: map[int]bool{}, polls: map[string]int{}}
}

func (f *fake) Running(_ context.Context, app string) (bool, error) {
	if f.running[app] && f.polls[app] > 0 {
		f.polls[app]--
		if f.polls[app] == 0 {
			f.running[app] = false
		}
	}
	return f.running[app], nil
}

func (f *fake) Quit(_ context.Context, app string) error {
	f.calls = append(f.calls, "quit "+app)
	if f.quitErr != nil {
		return f.quitErr
	}
	switch {
	case f.quitDelay < 0:
	case f.quitDelay == 0:
		f.running[app] = false
	default:
		f.polls[app] = f.quitDelay
	}
	return nil
}

func (f *fake) Launch(_ context.Context, app string) error {
	f.calls = append(f.calls, "launch "+app)
	if f.launchErr != nil {
		return f.launchErr
	}
	f.running[app] = true
	return nil
}

func (f *fake) Alive(_ context.Context, pid int) bool { return f.alive[pid] }

func (f *fake) Terminate(_ context.Context, pid int) error {
	f.calls = append(f.calls, fmt.Sprintf("term %d", pid))
	if !f.stubborn[pid] {
		f.alive[pid] = false
	}
	return nil
}

// clock is a fake clock: Sleep moves it on.
type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }
func (c *clock) sleep(_ context.Context, d time.Duration) error {
	c.t = c.t.Add(d)
	return nil
}

func restart(f *fake) Restart {
	c := &clock{t: time.Unix(0, 0)}
	return Restart{Ctl: f, Timeout: 5 * time.Second, Poll: time.Second, Now: c.now, Sleep: c.sleep}
}

func TestAroundQuitsWaitsMovesAndRelaunches(t *testing.T) {
	f := newFake()
	f.running["Antigravity"] = true
	f.quitDelay = 2
	f.alive[100] = true // the app's language server, left after the app quit
	f.alive[200] = true // agy remote-control serve
	var during []string
	err := restart(f).Around(context.Background(), []Target{{App: "Antigravity", AppPIDs: []int{100}, Companions: []int{200}}}, func(context.Context) error {
		during = append(during, fmt.Sprintf("running=%v lsp=%v serve=%v", f.running["Antigravity"], f.alive[100], f.alive[200]))
		f.calls = append(f.calls, "move")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"running=false lsp=false serve=false"}; strings.Join(during, ";") != want[0] {
		t.Fatalf("the move ran with %v", during)
	}
	got := strings.Join(f.calls, ", ")
	if got != "quit Antigravity, term 200, term 100, move, launch Antigravity" {
		t.Fatalf("calls: %s", got)
	}
	if !f.running["Antigravity"] {
		t.Fatal("Antigravity was not opened again")
	}
}

func TestAroundRelaunchesWhenTheMoveFails(t *testing.T) {
	f := newFake()
	f.running["Antigravity"] = true
	boom := errors.New("pull failed")
	err := restart(f).Around(context.Background(), []Target{{App: "Antigravity"}}, func(context.Context) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(f.calls, ", "); got != "quit Antigravity, launch Antigravity" {
		t.Fatalf("calls: %s", got)
	}
}

func TestAroundTimesOutWithoutMovingAndRelaunches(t *testing.T) {
	f := newFake()
	f.running["Antigravity"] = true
	f.quitDelay = -1 // never quits (a "save changes?" dialog)
	moved := false
	err := restart(f).Around(context.Background(), []Target{{App: "Antigravity"}}, func(context.Context) error {
		moved = true
		return nil
	})
	if !errors.Is(err, ErrStillRunning) || !strings.Contains(err.Error(), "nothing was transferred") {
		t.Fatalf("err = %v", err)
	}
	if moved {
		t.Fatal("moved although the app did not quit")
	}
	if got := strings.Join(f.calls, ", "); got != "quit Antigravity, launch Antigravity" {
		t.Fatalf("calls: %s", got)
	}
}

func TestAroundTimesOutOnAStubbornCompanion(t *testing.T) {
	f := newFake()
	f.alive[200], f.stubborn[200] = true, true
	moved := false
	err := restart(f).Around(context.Background(), []Target{{App: "Antigravity", Companions: []int{200}}}, func(context.Context) error {
		moved = true
		return nil
	})
	if !errors.Is(err, ErrStillRunning) || moved {
		t.Fatalf("err = %v, moved = %v", err, moved)
	}
	// The app was not running: it is not opened.
	if got := strings.Join(f.calls, ", "); got != "term 200" {
		t.Fatalf("calls: %s", got)
	}
}

func TestAroundLeavesAReusedPIDAlone(t *testing.T) {
	f := newFake()
	f.alive[300] = true
	tgt := Target{App: "Antigravity", AppPIDs: []int{300}, Same: func(context.Context, int) bool { return false }}
	if err := restart(f).Around(context.Background(), []Target{tgt}, func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls: %v", f.calls)
	}
}

func TestAroundQuitFailureStillRelaunches(t *testing.T) {
	f := newFake()
	f.running["Antigravity"] = true
	f.quitErr = errors.New("not allowed to send Apple events")
	err := restart(f).Around(context.Background(), []Target{{App: "Antigravity"}}, func(context.Context) error {
		t.Fatal("moved")
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "could not quit Antigravity") {
		t.Fatalf("err = %v", err)
	}
	if got := strings.Join(f.calls, ", "); got != "quit Antigravity, launch Antigravity" {
		t.Fatalf("calls: %s", got)
	}
}

func TestAroundReportsAFailedRelaunch(t *testing.T) {
	f := newFake()
	f.running["Antigravity"] = true
	f.launchErr = errors.New("no such app")
	err := restart(f).Around(context.Background(), []Target{{App: "Antigravity"}}, func(context.Context) error { return nil })
	if err == nil || !strings.Contains(err.Error(), "could not open Antigravity again") {
		t.Fatalf("err = %v", err)
	}
}

func TestMergeJoinsTargetsOfOneApp(t *testing.T) {
	got := merge([]Target{{App: "A", AppPIDs: []int{1}}, {App: "B"}, {App: "A", AppPIDs: []int{1, 2}, Companions: []int{3}}})
	if len(got) != 2 || len(got[0].AppPIDs) != 2 || len(got[0].Companions) != 1 {
		t.Fatalf("merge = %+v", got)
	}
}

func TestAppleString(t *testing.T) {
	if got := appleString(`A "b" \c`); got != `"A \"b\" \\c"` {
		t.Fatal(got)
	}
}
