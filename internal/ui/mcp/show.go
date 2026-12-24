package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/appview"
)

// Show your work: every tool call that changes something is a job the app shows while it
// runs and when it ends (the app need not be there), and its result says where the work
// is seen: a "show" hint the agent hands to hopsesh_gui_show and hopsesh_gui_mark. The
// work never depends on any of it: nothing here is awaited, and nothing here can fail a
// call.

type clientKey struct{}

// WithClient names the agent a call is from, for the app's bar and its list of jobs.
func WithClient(ctx context.Context, name string) context.Context {
	return context.WithValue(ctx, clientKey{}, name)
}

func clientOf(ctx context.Context) string {
	if s, _ := ctx.Value(clientKey{}).(string); s != "" {
		return s
	}
	return "An agent"
}

// seenAt is where the result of a command without a session or a journal of its own is
// seen in the app, by the command's words (the longest match wins). A command not here
// is seen as its job in Activity.
var seenAt = map[string]string{
	"mcp":          "settings?machine=here&tab=machines",
	"skill":        "settings?machine=here&tab=machines",
	"notices":      "settings?machine=here&tab=machines",
	"hosts":        "settings?tab=machines",
	"receive":      "settings?tab=machines",
	"clouds allow": "settings?tab=clouds",
	"clouds deny":  "settings?tab=clouds",
	"clouds env":   "settings?tab=clouds",
	"accounts":     "accounts",
	"history":      "settings?tab=history",
	"update":       "settings?tab=updates",
	"terminals":    "settings?tab=terminal",
	"cleanup":      "sessions",
	"unblock":      "sessions",
	"undo":         "activity",
}

// level is how much the person wants shown: the running app's setting, else the saved one.
func (e *Engine) level() string {
	if s, ok := e.View.View(); ok {
		return appview.Level(s.Showing)
	}
	if e.Level != nil {
		return appview.Level(e.Level())
	}
	return appview.LevelCheckpoints
}

// keyOf reads a session key as a command's JSON gives it.
func keyOf(v any) string {
	switch k := v.(type) {
	case string:
		return k
	case map[string]any:
		agentID, _ := k["agent"].(string)
		session, _ := k["session"].(string)
		if agentID == "" || session == "" {
			return ""
		}
		if p, _ := k["profile"].(string); p != "" {
			agentID += "@" + p
		}
		return agentID + "/" + session
	}
	return ""
}

func at(out map[string]any, path ...string) any {
	var v any = out
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[p]
	}
	return v
}

// hint is a call's "show": where its result is seen, the mark that points at it, and the
// link for the conversation.
func hint(a Action, out map[string]any, failed bool, detail, job string) map[string]any {
	var route appview.Route
	var mark map[string]any
	text := func(s string) string { return appview.Plain(s, appview.MaxText) }
	switch {
	case failed:
		route, _ = appview.Check("activity", map[string]string{"job": job})
		mark = map[string]any{"shape": "outline", "color": "red", "target": map[string]any{"id": "job-" + job}, "text": text("Failed: " + detail)}
	default:
		key := keyOf(at(out, "result", "key"))
		if key == "" {
			key = keyOf(at(out, "session"))
		}
		journal, _ := at(out, "result", "journal").(string)
		if journal == "" {
			journal, _ = at(out, "journal").(string)
		}
		static := seenAt[a.Key()]
		if static == "" && len(a.Path) > 0 {
			static = seenAt[a.Path[0]]
		}
		switch {
		case key != "":
			route, _ = appview.Check("sessions", map[string]string{"session": key})
			mark = map[string]any{"shape": "outline", "target": map[string]any{"id": "session:" + key}, "text": "Done: this is the session"}
		case journal != "":
			route, _ = appview.Check("activity", map[string]string{"entry": journal})
			mark = map[string]any{"shape": "outline", "target": map[string]any{"id": "activity-" + journal}, "text": "Done: this is the change, with its undo"}
		case static != "":
			route, _ = appview.Parse(static)
		default:
			route, _ = appview.Check("activity", map[string]string{"job": job})
			mark = map[string]any{"shape": "outline", "target": map[string]any{"id": "job-" + job}, "text": "Done"}
		}
	}
	if route.Screen == "" {
		return nil
	}
	result := map[string]any{"screen": route.Screen}
	if len(route.Params) > 0 {
		result["params"] = route.Params
	}
	if mark != nil {
		result["mark"] = mark
	}
	return map[string]any{
		"result": result,
		"link":   route.Link(),
		"how":    "Show it: hopsesh_gui_show with result.screen and result.params, then hopsesh_gui_mark with marks [result.mark], your own words as its text. If it is not shown, give the link in your reply.",
	}
}

// shownRun runs a call that changes something as a job: recorded for the app, shown as
// running when the person wants checkpoints, and answered with its show hint.
func (e *Engine) shownRun(ctx context.Context, a Action, line string, run func() Result) Result {
	lvl := e.level()
	client := clientOf(ctx)
	job := e.View.StartJob(line, client)
	if job == "" { // no state folder to write to: the work goes on as it is
		return run()
	}
	done := make(chan struct{})
	go func() { // the app drops a running job nobody keeps fresh
		t := time.NewTicker(5 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				e.View.TouchJob(job)
			}
		}
	}()
	if lvl == appview.LevelCheckpoints || lvl == appview.LevelSteps {
		// The agent cannot show while its own call runs, so the running state is shown
		// from here: after the work has started, never waited for.
		go func() {
			r, _ := appview.Check("activity", map[string]string{"job": job})
			ans := e.View.Ask(context.Background(), appview.Intent{Intent: appview.Show, Route: &r, Client: client})
			if ans.Answer != appview.OK && ans.Answer != appview.Hidden {
				return
			}
			body, _ := json.Marshal(appview.MarkBody{Op: "replace", Marks: []appview.MarkSpec{{ID: "running", Shape: "pointer", Target: &appview.Target{ID: "job-" + job}, Text: appview.Plain("Running: "+line, appview.MaxText), TTL: 600}}})
			e.View.Ask(context.Background(), appview.Intent{Intent: appview.Mark, Body: body, Client: client})
		}()
	}
	res := run()
	close(done)
	detail := ""
	if res.Failed {
		detail = firstLine(res.Text)
	}
	h := hint(a, res.JSON, res.Failed, detail, job)
	result := ""
	if h != nil {
		r := h["result"].(map[string]any)
		params, _ := r["params"].(map[string]string)
		if route, err := appview.Check(r["screen"].(string), params); err == nil {
			result = route.String()
		}
	}
	e.View.EndJob(job, res.Failed, detail, result)
	if h == nil || lvl == appview.LevelOff {
		return res
	}
	if res.JSON != nil && !res.Failed {
		res.JSON["show"], res.JSON["showing"] = h, lvl
		if b, err := json.Marshal(res.JSON); err == nil {
			res.Text = string(b)
		}
		return res
	}
	b, _ := json.Marshal(map[string]any{"show": h, "showing": lvl})
	res.Text += "\n\n" + string(b)
	return res
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "error: "); i >= 0 {
		s = s[i+len("error: "):]
	}
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return appview.Plain(s, 160)
}

// CheckShows reports what is wrong with the table of where results are seen: an entry
// that is not a route, or that names no command.
func CheckShows(tools []Tool) []string {
	var out []string
	keys := map[string]bool{}
	for _, t := range tools {
		for _, a := range t.Actions {
			keys[a.Key()] = true
			if len(a.Path) > 0 {
				keys[a.Path[0]] = true
			}
		}
	}
	for k, r := range seenAt {
		if _, err := appview.Parse(r); err != nil {
			out = append(out, fmt.Sprintf("seenAt[%q]: %v", k, err))
		}
		if !keys[k] {
			out = append(out, fmt.Sprintf("seenAt[%q] names no command", k))
		}
	}
	return out
}
