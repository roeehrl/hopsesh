package gui

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/appview"
	"github.com/roeehrl/hopsesh/internal/core/audit"
	"github.com/roeehrl/hopsesh/internal/version"
)

// An agent shows its work in the window (docs/design.md, "Showing work in the app"). The
// MCP server sends an intent from a closed list through the state folder
// (internal/core/appview); this file hands it to the window, which does it through its
// own navigation and answers. Nothing here raises a window, takes focus or starts the app,
// and an agent never sends a click, a key or a script.
const (
	// AgentIntentEvent hands the window an intent (AgentIntent). The window answers with
	// TakeIntent, acts only once that returned true, and finishes with IntentDone.
	AgentIntentEvent = "hopsesh:agent-intent"
	// AgentLinkEvent tells the window which agent is connected to it (AgentLink; nil: none).
	AgentLinkEvent = "hopsesh:agent-link"
	// AgentJobsEvent tells the window the work agents' tools are doing and just did
	// (AgentJobsDTO): work the window did not start shows in it by itself.
	AgentJobsEvent = "hopsesh:agent-jobs"
)

// AgentIntent is an intent as the window gets it.
type AgentIntent struct {
	ID     string            `json:"id"`
	Intent string            `json:"intent"`
	Screen string            `json:"screen,omitempty"`
	Params map[string]string `json:"params,omitempty"`
	Body   json.RawMessage   `json:"body,omitempty"`
	Client string            `json:"client"`
}

// AgentLink is the agent connected to the window: what the bar shows.
type AgentLink struct {
	Client string `json:"client"`
	// Doing is its last intent, for people ("Showed Settings").
	Doing string    `json:"doing"`
	Since time.Time `json:"since"`
	Last  time.Time `json:"last"`
}

// AgentLogEntry is one line of what agents did in the window: every intent and refusal.
type AgentLogEntry struct {
	Time   time.Time `json:"time"`
	Client string    `json:"client"`
	Intent string    `json:"intent"`
	Route  string    `json:"route,omitempty"`
	Answer string    `json:"answer"`
	Detail string    `json:"detail,omitempty"`
}

// ViewReport is what the window says it shows.
type ViewReport struct {
	Screen string            `json:"screen"`
	Params map[string]string `json:"params"`
	Held   bool              `json:"held"`
	Why    string            `json:"why"`
}

// IntentResult is how an intent the window took ended.
type IntentResult struct {
	// Answer is ok or not_found.
	Answer string          `json:"answer"`
	Detail string          `json:"detail"`
	Body   json.RawMessage `json:"body"`
	View   ViewReport      `json:"view"`
}

type pendingIntent struct {
	in      appview.Intent
	expires time.Time
	taken   bool
}

type agentView struct {
	mu      sync.Mutex
	started bool
	ready   bool // the window reported what it shows
	dirty   bool
	report  ViewReport
	pending map[string]*pendingIntent
	link    *AgentLink
	log     []AgentLogEntry
	lastNav time.Time
	recent  []time.Time
	// linked is a route a link asked for before the window was ready.
	linked *appview.Route
	// jobs is the work last told to the window, and jobsSig what it was made from.
	jobs    []appview.Job
	jobsSig string
}

const agentLogMax = 200

func (a *App) viewChannel() appview.Channel {
	return appview.Channel{Dir: filepath.Join(a.snapshot().StateDir, "app-view")}
}

// viewState is the window's state as the channel carries it.
func (a *App) viewState(r ViewReport) appview.State {
	s := appview.State{Window: "main", Screen: appview.Plain(r.Screen, 40), Held: r.Held, Why: appview.Plain(r.Why, appview.MaxText),
		Showing: a.ShowLevel(), Hash: appview.Hash(), Version: version.Version}
	if route, err := appview.Check(r.Screen, r.Params); err == nil {
		s.Route, s.Link = route.String(), route.Link()
	}
	s.Front = a.attended()
	s.Hidden = !s.Front
	return s
}

// ServeView answers the intents of hopsesh programs without a window, until Shutdown. The
// window program calls it once.
func (a *App) ServeView() {
	a.view.mu.Lock()
	if a.view.started {
		a.view.mu.Unlock()
		return
	}
	a.view.started = true
	a.view.pending = map[string]*pendingIntent{}
	onJobClicked(func(job string) {
		if r, err := appview.Check("activity", map[string]string{"job": job}); err == nil {
			a.openRoute(r)
		}
	})
	a.view.mu.Unlock()
	go func() {
		ch := a.viewChannel()
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		var beat time.Time
		n := 0
		for range tick.C {
			a.mu.Lock()
			closing := a.closing
			a.mu.Unlock()
			if closing {
				ch.Gone()
				return
			}
			a.view.mu.Lock()
			ready, dirty, report := a.view.ready, a.view.dirty, a.view.report
			a.view.dirty = false
			a.view.mu.Unlock()
			if ready && (dirty || time.Since(beat) > 2*time.Second) {
				if ch.Beat(a.viewState(report)) == nil {
					beat = time.Now()
				}
			}
			for _, in := range ch.Pending() {
				a.handleIntent(ch, in)
			}
			a.expireIntents(ch)
			if n++; n%5 == 0 {
				a.readJobs(ch)
			}
		}
	}()
}

// handleIntent checks an intent and hands it to the window, or answers it here.
func (a *App) handleIntent(ch appview.Channel, in appview.Intent) {
	now := time.Now()
	refuse := func(answer, detail string) {
		a.view.mu.Lock()
		s := a.viewState(a.view.report)
		a.view.mu.Unlock()
		a.answerIntent(ch, in, appview.Answer{ID: in.ID, Answer: answer, Detail: detail, State: &s})
	}
	if in.Hash != appview.Hash() {
		refuse(appview.Unsupported, "this hopsesh app and the hopsesh that asked are different versions; update both")
		return
	}
	out := AgentIntent{ID: in.ID, Intent: in.Intent, Body: in.Body, Client: in.Client}
	switch in.Intent {
	case appview.Show:
		if in.Route == nil {
			refuse(appview.NotFound, "no screen named")
			return
		}
		// Checked again here: only screens and parameters the list declares.
		r, err := appview.Check(in.Route.Screen, in.Route.Params)
		if err != nil {
			refuse(appview.NotFound, err.Error())
			return
		}
		in.Route = &r
		out.Screen, out.Params = r.Screen, r.Params
	case appview.Mark:
		// Checked again here: shapes, colours, sides, sizes and texts are closed lists.
		b, err := appview.CheckMarks(in.Body)
		if err != nil {
			refuse(appview.Forbidden, err.Error())
			return
		}
		out.Body, _ = json.Marshal(b)
	case appview.Look:
		var b appview.LookBody
		if len(in.Body) > 0 && json.Unmarshal(in.Body, &b) != nil {
			refuse(appview.Forbidden, "not a look")
			return
		}
		out.Body, _ = json.Marshal(b)
	case appview.Clear:
		out.Body = nil
	default:
		refuse(appview.Unsupported, "this hopsesh app does not know that request; update it")
		return
	}
	a.view.mu.Lock()
	keep := a.view.recent[:0]
	for _, t := range a.view.recent {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	a.view.recent = keep
	tooMany := len(keep) >= appview.PerMinute
	tooSoon := in.Intent == appview.Show && now.Sub(a.view.lastNav) < appview.NavEvery
	ready := a.view.ready
	if !tooMany && !tooSoon && ready {
		a.view.recent = append(a.view.recent, now)
		if in.Intent == appview.Show {
			a.view.lastNav = now
		}
		a.view.pending[in.ID] = &pendingIntent{in: in, expires: now.Add(time.Duration(in.TTL) * time.Second)}
	}
	a.view.mu.Unlock()
	switch {
	case !ready:
		refuse(appview.NoView, "")
	case tooMany:
		refuse(appview.Forbidden, "too many requests to the window in a minute; show less often")
	case tooSoon:
		refuse(appview.Forbidden, "the window moves at most once a second")
	default:
		a.emit(AgentIntentEvent, out)
	}
}

// expireIntents answers the intents the window did not, and ends a link nobody uses.
func (a *App) expireIntents(ch appview.Channel) {
	now := time.Now()
	var late []appview.Intent
	a.view.mu.Lock()
	for id, p := range a.view.pending {
		if now.After(p.expires) {
			late = append(late, p.in)
			delete(a.view.pending, id)
		}
	}
	ended := a.view.link != nil && now.Sub(a.view.link.Last) > appview.LinkIdle
	if ended {
		a.view.link = nil
	}
	a.view.mu.Unlock()
	for _, in := range late {
		a.answerIntent(ch, in, appview.Answer{ID: in.ID, Answer: appview.Timeout})
	}
	if ended {
		a.emit(AgentLinkEvent, nil)
	}
}

// answerIntent writes an answer, the log line and the audit entry, and keeps the bar.
func (a *App) answerIntent(ch appview.Channel, in appview.Intent, ans appview.Answer) {
	ch.Answer(ans)
	e := AgentLogEntry{Time: time.Now(), Client: in.Client, Intent: in.Intent, Answer: ans.Answer, Detail: ans.Detail}
	if in.Route != nil {
		e.Route = in.Route.String()
	}
	done := ans.Answer == appview.OK || ans.Answer == appview.Hidden
	a.view.mu.Lock()
	a.view.log = append(a.view.log, e)
	if len(a.view.log) > agentLogMax {
		a.view.log = a.view.log[len(a.view.log)-agentLogMax:]
	}
	var link *AgentLink
	if done || a.view.link != nil {
		if a.view.link == nil || a.view.link.Client != in.Client {
			a.view.link = &AgentLink{Client: in.Client, Since: e.Time}
		}
		a.view.link.Last = e.Time
		if done {
			a.view.link.Doing = doing(in)
		}
		l := *a.view.link
		link = &l
	}
	a.view.mu.Unlock()
	if core := a.snapshot(); core.Audit != nil {
		core.Audit.Write(audit.Entry{Action: "window." + in.Intent, Detail: map[string]any{"agent": in.Client, "route": e.Route, "answer": ans.Answer, "detail": ans.Detail}})
	}
	if link != nil {
		a.emit(AgentLinkEvent, link)
	}
}

// doing says an intent for the bar.
func doing(in appview.Intent) string {
	switch in.Intent {
	case appview.Show:
		return "Showed " + in.Route.String()
	case appview.Mark:
		return "Marked the window"
	case appview.Clear:
		return "Cleared its marks"
	}
	return "Read the window"
}

// TakeIntent is the window's first answer to an intent: verdict ok (it will do it), held
// or not_found. It reports whether the window may act: only on ok, and only while the
// intent still waits. An intent that timed out moves and draws nothing.
func (a *App) TakeIntent(id, verdict, detail string, view ViewReport) bool {
	a.ReportView(view)
	a.view.mu.Lock()
	p := a.view.pending[id]
	if p == nil || p.taken || time.Now().After(p.expires) {
		a.view.mu.Unlock()
		return false
	}
	if verdict == appview.OK {
		p.taken = true
		// The window has until the intent ends, and a little more for a screen that loads.
		p.expires = p.expires.Add(appview.TargetWait)
		a.view.mu.Unlock()
		return true
	}
	delete(a.view.pending, id)
	a.view.mu.Unlock()
	if verdict != appview.Held {
		verdict = appview.NotFound
	}
	s := a.viewState(view)
	a.answerIntent(a.viewChannel(), p.in, appview.Answer{ID: id, Answer: verdict, Detail: appview.Plain(detail, appview.MaxText), State: &s})
	return false
}

// IntentDone ends an intent the window took.
func (a *App) IntentDone(id string, r IntentResult) {
	a.ReportView(r.View)
	a.view.mu.Lock()
	p := a.view.pending[id]
	if p == nil || !p.taken {
		a.view.mu.Unlock()
		return
	}
	delete(a.view.pending, id)
	a.view.mu.Unlock()
	s := a.viewState(r.View)
	ans := appview.Answer{ID: id, Answer: appview.OK, Detail: appview.Plain(r.Detail, appview.MaxText), State: &s}
	switch {
	case r.Answer == appview.NotFound:
		ans.Answer = appview.NotFound
	case s.Hidden:
		ans.Answer = appview.Hidden // done in a window the person is not looking at
	}
	if len(r.Body) > 0 && len(r.Body) <= appview.MaxBody {
		ans.Body = r.Body
	}
	a.answerIntent(a.viewChannel(), p.in, ans)
}

// ReportView is the window saying what it shows (when it changes, and with each answer).
func (a *App) ReportView(r ViewReport) {
	a.view.mu.Lock()
	a.view.ready, a.view.dirty, a.view.report = true, true, r
	a.view.mu.Unlock()
}

// AgentStateDTO is the agent connected to the window (nil: none) and what agents did here.
type AgentStateDTO struct {
	Link *AgentLink      `json:"link"`
	Log  []AgentLogEntry `json:"log"`
	// Route is a link's destination the window has not opened yet.
	Route *appview.Route `json:"route"`
}

// AgentState is read by the window when it starts and when it opens the log. It takes the
// route a link asked for.
func (a *App) AgentState() AgentStateDTO {
	a.view.mu.Lock()
	defer a.view.mu.Unlock()
	d := AgentStateDTO{Log: append([]AgentLogEntry{}, a.view.log...), Route: a.view.linked}
	a.view.linked = nil
	if a.view.link != nil {
		l := *a.view.link
		d.Link = &l
	}
	return d
}

// openRoute brings the window forward on a route: a link the person clicked.
func (a *App) openRoute(r appview.Route) {
	a.view.mu.Lock()
	a.view.linked = &r
	a.view.mu.Unlock()
	if a.Desktop != nil {
		a.Desktop.OpenMain()
	} else if a.Terms != nil {
		a.Terms.ShowMain()
	}
	a.emit(AgentIntentEvent, AgentIntent{Intent: "link"})
}

// ScreensDTO is the screen list as the window and its tests read it.
type ScreensDTO struct {
	Hash    string           `json:"hash"`
	Screens []appview.Screen `json:"screens"`
}

// Screens is every screen an agent or a link can open.
func (a *App) Screens() ScreensDTO {
	return ScreensDTO{Hash: appview.Hash(), Screens: appview.Screens}
}

// AgentJobsDTO is the work agents' tools are doing and just did.
type AgentJobsDTO struct {
	Jobs    []appview.Job `json:"jobs"`
	Running int           `json:"running"`
}

func jobsDTO(jobs []appview.Job) AgentJobsDTO {
	d := AgentJobsDTO{Jobs: jobs}
	if d.Jobs == nil {
		d.Jobs = []appview.Job{}
	}
	for _, j := range jobs {
		if j.State == appview.JobRunning {
			d.Running++
		}
	}
	return d
}

// AgentJobs is read by the window when it opens Activity.
func (a *App) AgentJobs() AgentJobsDTO {
	a.view.mu.Lock()
	defer a.view.mu.Unlock()
	return jobsDTO(append([]appview.Job{}, a.view.jobs...))
}

// jobNotify tells the person, outside the window, that work ended (the system's
// notification; tests replace it).
var jobNotify = func(a *App, j appview.Job, body string) {
	if a.Terms != nil && a.Terms.notifyOn() {
		go osNotify(a.Terms, "job:"+j.ID, "hopsesh", body)
	}
}

// readJobs tells the window when the work of agents' tools changed. Work that ended shows
// its result by itself: the sessions and Activity are read again. With the app not in
// front, the Dock icon says work is running and a notification says a result is ready,
// following the person's notification setting; nothing is raised.
func (a *App) readJobs(ch appview.Channel) {
	jobs := ch.Jobs()
	var sig strings.Builder
	for _, j := range jobs {
		sig.WriteString(j.ID + j.State + "|")
	}
	a.view.mu.Lock()
	if sig.String() == a.view.jobsSig {
		a.view.mu.Unlock()
		return
	}
	was := map[string]string{}
	for _, j := range a.view.jobs {
		was[j.ID] = j.State
	}
	first := a.view.jobsSig == "" && len(a.view.jobs) == 0 && !a.view.ready
	a.view.jobs, a.view.jobsSig = jobs, sig.String()
	a.view.mu.Unlock()
	d := jobsDTO(jobs)
	a.emit(AgentJobsEvent, d)
	setWorking(a, d.Running > 0)
	for _, j := range jobs {
		if j.State == appview.JobRunning || was[j.ID] != appview.JobRunning {
			continue
		}
		if first || a.attended() {
			continue
		}
		body := j.Client + " finished: " + j.What
		if j.State == appview.JobFailed {
			body = j.Client + " could not finish: " + j.What
		}
		jobNotify(a, j, body)
	}
}

// ShowLevel is how much an agent shows of its work in the window: off, result,
// checkpoints or steps.
func (a *App) ShowLevel() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return appview.Level(a.core.Cfg.AgentShowing)
}

// SetShowLevel changes it.
func (a *App) SetShowLevel(level string) error {
	if appview.Level(level) != level {
		return errors.New("the level is off, result, checkpoints or steps")
	}
	a.mu.Lock()
	old := a.core.Cfg.AgentShowing
	a.core.Cfg.AgentShowing = level
	if level == appview.LevelCheckpoints {
		a.core.Cfg.AgentShowing = ""
	}
	if err := a.save(); err != nil {
		a.core.Cfg.AgentShowing = old
		a.mu.Unlock()
		return err
	}
	a.mu.Unlock()
	a.view.mu.Lock()
	a.view.dirty = true // programs that ask see the new level at once
	a.view.mu.Unlock()
	return nil
}
