package gui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/core/appview"
)

// The app's side of an agent showing its work: an intent reaches the window only when it
// is one the screen list declares and the window is there; the window acts only after its
// answer was accepted; and an intent that got no answer in time moves nothing afterwards.
func TestAgentIntents(t *testing.T) {
	home(t)
	a := NewApp(all.Registry())
	t.Cleanup(a.Shutdown)
	var events []AgentIntent
	got := make(chan AgentIntent, 8)
	a.Emitter = func(name string, data any) {
		if in, ok := data.(AgentIntent); ok && name == AgentIntentEvent {
			events = append(events, in)
			got <- in
		}
	}
	ch := a.viewChannel()
	ctx := context.Background()
	a.ServeView()
	ask := func(in appview.Intent) chan appview.Answer {
		out := make(chan appview.Answer, 1)
		go func() { out <- ch.Ask(ctx, in) }()
		return out
	}
	route := func(screen string, params map[string]string) *appview.Route {
		return &appview.Route{Screen: screen, Params: params}
	}

	// No window yet (the app started, its page did not report): nothing to ask.
	if ans := ch.Ask(ctx, appview.Intent{Intent: appview.Show, Route: route("activity", nil)}); ans.Answer != appview.NoView {
		t.Fatalf("before the window is ready: %+v", ans)
	}
	a.ReportView(ViewReport{Screen: "sessions"})
	for i := 0; i < 50; i++ {
		if _, ok := ch.View(); ok {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if s, ok := ch.View(); !ok || s.Screen != "sessions" || s.Route != "sessions" || s.Hash != appview.Hash() {
		t.Fatalf("the window's state: %+v %v", s, ok)
	}

	// Checked again in the app: not a declared screen or parameter, not a known intent.
	for _, in := range []appview.Intent{
		{Intent: appview.Show, Route: route("plan", nil)},
		{Intent: appview.Show, Route: route("settings", map[string]string{"tab": "nope"})},
		{Intent: appview.Show},
	} {
		if ans := <-ask(in); ans.Answer != appview.NotFound {
			t.Errorf("%+v: %+v", in, ans)
		}
	}
	if ans := <-ask(appview.Intent{Intent: "click"}); ans.Answer != appview.Unsupported {
		t.Errorf("an unknown intent: %+v", ans)
	}
	if len(events) != 0 {
		t.Fatalf("the window was handed %+v", events)
	}

	// Take first, act second.
	wait := ask(appview.Intent{Intent: appview.Show, Route: route("settings", map[string]string{"tab": "updates"}), Client: "Tester"})
	in := <-got
	if in.Screen != "settings" || in.Params["tab"] != "updates" || in.Client != "Tester" {
		t.Fatalf("handed over: %+v", in)
	}
	view := ViewReport{Screen: "settings", Params: map[string]string{"tab": "updates"}}
	if !a.TakeIntent(in.ID, appview.OK, "", ViewReport{Screen: "sessions"}) {
		t.Fatal("the window may not act on an intent that waits")
	}
	if a.TakeIntent(in.ID, appview.OK, "", view) {
		t.Error("an intent was taken twice")
	}
	a.IntentDone(in.ID, IntentResult{Answer: appview.OK, View: view})
	if ans := <-wait; ans.Answer != appview.OK || ans.State == nil || ans.State.Route != "settings?tab=updates" || ans.State.Link != "hopsesh://show/settings?tab=updates" {
		t.Errorf("done: %+v %+v", ans, ans.State)
	}
	st := a.AgentState()
	if st.Link == nil || st.Link.Client != "Tester" || st.Link.Doing != "Showed settings?tab=updates" || len(st.Log) != 5 {
		t.Errorf("the bar and the log: %+v, %d lines", st.Link, len(st.Log))
	}

	// Held: answered, and the window may not act.
	time.Sleep(appview.NavEvery)
	wait = ask(appview.Intent{Intent: appview.Show, Route: route("accounts", nil)})
	in = <-got
	if a.TakeIntent(in.ID, appview.Held, "a dialog is open", view) {
		t.Error("a held window may act")
	}
	if ans := <-wait; ans.Answer != appview.Held || ans.Detail != "a dialog is open" || ans.State.Screen != "settings" {
		t.Errorf("held: %+v", ans)
	}

	// At most one navigation a second.
	if ans := <-ask(appview.Intent{Intent: appview.Show, Route: route("activity", nil)}); ans.Answer != appview.Forbidden {
		t.Errorf("a second navigation at once: %+v", ans)
	}

	// The window never answers: timeout, and a late answer moves nothing.
	time.Sleep(appview.NavEvery)
	wait = ask(appview.Intent{Intent: appview.Show, Route: route("activity", nil), TTL: 1})
	in = <-got
	if ans := <-wait; ans.Answer != appview.Timeout {
		t.Errorf("no answer: %+v", ans)
	}
	if a.TakeIntent(in.ID, appview.OK, "", view) {
		t.Error("the window may act on an intent that timed out")
	}

	// Another version's screen list.
	a.view.mu.Lock()
	a.view.lastNav = time.Time{}
	a.view.mu.Unlock()
	a.handleIntent(ch, appview.Intent{ID: appview.NewID(), Intent: appview.Show, Route: route("activity", nil), TTL: 5, Hash: "0000"})
	if l := a.AgentState().Log; l[len(l)-1].Answer != appview.Unsupported {
		t.Errorf("another version: %+v", l[len(l)-1])
	}
}

// A link to a screen only navigates, and only to what the list declares.
func TestOpenLinkToAScreen(t *testing.T) {
	home(t)
	a := NewApp(all.Registry())
	t.Cleanup(a.Shutdown)
	a.Terms = nil
	if err := a.OpenLink("hopsesh://show/settings?tab=machines&machine=here"); err != nil {
		t.Fatal(err)
	}
	if r := a.AgentState().Route; r == nil || r.String() != "settings?machine=here&tab=machines" {
		t.Errorf("%+v", r)
	}
	if a.AgentState().Route != nil {
		t.Error("a link's route is opened once")
	}
	if err := a.OpenLink("hopsesh://show/settings?tab=machines&run=rm"); err == nil || a.AgentState().Route != nil {
		t.Errorf("an undeclared parameter was taken: %v", err)
	}
}

// attendance stands in for the desktop shell: whether the person looks at the app.
type attendance struct{ looking bool }

func (s *attendance) Attended() bool { return s.looking }

// Work the window did not start reaches it: the jobs of agents' tools are told to the
// window when they start and end, and a result that is ready while the app is not in
// front is a notification, never a raised window.
func TestAgentJobsReachTheWindow(t *testing.T) {
	home(t)
	a := NewApp(all.Registry())
	t.Cleanup(a.Shutdown)
	var told []AgentJobsDTO
	a.Emitter = func(name string, data any) {
		if d, ok := data.(AgentJobsDTO); ok && name == AgentJobsEvent {
			told = append(told, d)
		}
	}
	var notes []string
	old := jobNotify
	jobNotify = func(_ *App, _ appview.Job, body string) { notes = append(notes, body) }
	t.Cleanup(func() { jobNotify = old })
	ch := a.viewChannel()

	a.readJobs(ch)
	if len(told) != 0 {
		t.Fatalf("told about no work: %+v", told)
	}
	id := ch.StartJob("hopsesh pull mini claude/abc", "Claude Code")
	a.readJobs(ch)
	a.readJobs(ch) // nothing changed: not told again
	if len(told) != 1 || told[0].Running != 1 || told[0].Jobs[0].What != "hopsesh pull mini claude/abc" {
		t.Fatalf("a job started: %+v", told)
	}
	if got := a.AgentJobs(); got.Running != 1 {
		t.Errorf("AgentJobs: %+v", got)
	}
	// The person looks at the app: the window shows it, no notification.
	ch.EndJob(id, false, "", "sessions?session=claude%2Fabc")
	a.readJobs(ch)
	if len(told) != 2 || told[1].Running != 0 || told[1].Jobs[0].State != appview.JobDone || told[1].Jobs[0].Result != "sessions?session=claude%2Fabc" || len(notes) != 0 {
		t.Fatalf("a job ended in front: %+v, notes %v", told, notes)
	}
	// The app is in the background: a notification for the result, and for a failure.
	shell := &attendance{}
	a.Desktop = nil
	a.attendedBy = shell.Attended
	id = ch.StartJob("hopsesh handoff claude/abc", "Codex")
	a.readJobs(ch)
	ch.EndJob(id, true, "the cloud refused", "activity?job="+id)
	a.readJobs(ch)
	if len(notes) != 1 || notes[0] != "Codex could not finish: hopsesh handoff claude/abc" {
		t.Errorf("notes: %v", notes)
	}
}

func TestShowLevel(t *testing.T) {
	home(t)
	a := NewApp(all.Registry())
	t.Cleanup(a.Shutdown)
	if a.ShowLevel() != appview.LevelCheckpoints {
		t.Fatalf("default %q", a.ShowLevel())
	}
	if err := a.SetShowLevel("loud"); err == nil {
		t.Error("an unknown level was taken")
	}
	if err := a.SetShowLevel(appview.LevelOff); err != nil {
		t.Fatal(err)
	}
	if got := a.viewState(ViewReport{Screen: "sessions"}).Showing; got != appview.LevelOff {
		t.Errorf("the window's state says %q", got)
	}
	if b := NewApp(all.Registry()); b.ShowLevel() != appview.LevelOff {
		t.Error("the level was not saved")
	}
}

// The terminal page's answer to "what does this tab show" reaches only the ask that
// waits for it: an answer nobody asked for, or one too large, is dropped.
func TestTerminalScreenAnswers(t *testing.T) {
	terms := &Terminals{}
	ch := make(chan string, 1)
	screenMu.Lock()
	screenAsks["ask1"] = ch
	screenMu.Unlock()
	terms.request([]byte(`{"op":"screen","id":"other","text":"unasked"}`))
	terms.request([]byte(`{"op":"screen","id":"ask1","text":"` + strings.Repeat("x", screenMax) + `"}`))
	select {
	case got := <-ch:
		t.Fatalf("delivered %d bytes", len(got))
	default:
	}
	terms.request([]byte(`{"op":"screen","id":"ask1","text":"` + strings.Repeat("row\\n", 400) + `"}`))
	if got := <-ch; !strings.HasPrefix(got, "row\nrow") {
		t.Errorf("got %.20q", got)
	}
	terms.request([]byte(`{"op":"screen","id":"ask1","text":"again"}`)) // answered once
	if _, ok := terms.Screen(); ok {
		t.Error("a screen with no tab in front")
	}
}
