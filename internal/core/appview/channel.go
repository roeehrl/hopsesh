package appview

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// The intents an agent may send. The list is closed: the app refuses anything else.
const (
	Show  = "show"  // bring the window to a route
	Look  = "look"  // report what the window shows
	Mark  = "mark"  // draw marks over the window
	Clear = "clear" // remove them
)

// The answers a window gives. Only OK means it was done; none of the others is a failure
// of the agent's task.
const (
	OK          = "ok"
	Held        = "held"        // the person is typing, mid-gesture or has a dialog open
	NotFound    = "not_found"   // the screen, session or control is not there
	Forbidden   = "forbidden"   // not allowed (too many intents, a screen that is off limits)
	Unsupported = "unsupported" // the app's screen list is another version's
	NoView      = "no_view"     // the app is not running or has no window
	Hidden      = "hidden"      // done in a window the person is not looking at
	Timeout     = "timeout"     // the window did not answer in time
)

// Limits (starting values; the app enforces them).
const (
	TTL          = 5 * time.Second
	NavEvery     = time.Second // navigations per link
	PerMinute    = 30          // intents per link
	MaxText      = 200
	MaxLabel     = 80
	MaxBody      = 256 << 10 // an intent's or answer's file
	fresh        = 6 * time.Second
	stale        = 30 * time.Second
	LinkIdle     = 5 * time.Minute // a link ends this long after its last intent
	TargetWait   = 2500 * time.Millisecond
	MaxMarks     = 12
	MaxOnScreen  = 40
	MaxPoints    = 300
	MaxControls  = 150
	MaxRows      = 100
	MaxValueText = 200
)

// Intent is one request to the window.
type Intent struct {
	ID     string `json:"id"`
	Intent string `json:"intent"`
	// Route is a show's destination.
	Route *Route `json:"route,omitempty"`
	// Body is a mark's or a look's own input, checked by the app.
	Body json.RawMessage `json:"body,omitempty"`
	TTL  int             `json:"ttl_s"`
	// Hash is the screen list the server built the intent from.
	Hash string `json:"hash"`
	// Client is the agent's name, for the bar and the log.
	Client string `json:"client"`
}

// State is what a window shows.
type State struct {
	Window string `json:"window"`
	Screen string `json:"screen"`
	// Route and Link address what is shown.
	Route string `json:"route"`
	Link  string `json:"link"`
	// Front: the person is looking at the window. Hidden: it is minimised, closed to the
	// Dock or tray, or behind other apps.
	Front  bool `json:"front"`
	Hidden bool `json:"hidden"`
	// Held: moving it now would cost the person something.
	Held bool   `json:"held"`
	Why  string `json:"held_because,omitempty"`
	// Showing is how much the person wants shown: off, result, checkpoints or steps.
	Showing string `json:"showing"`
	Hash    string `json:"hash"`
	Version string `json:"version"`
}

// Answer is the window's reply.
type Answer struct {
	ID     string `json:"id"`
	Answer string `json:"answer"`
	// Detail says what was missing or why, for people.
	Detail string `json:"detail,omitempty"`
	State  *State `json:"state,omitempty"`
	// Body is a look's or a mark's own result.
	Body json.RawMessage `json:"body,omitempty"`
}

// Channel is where the two programs meet: a folder in the state folder, which only the
// user can read or write. The app keeps view.json fresh while it has a window; the server
// writes intents/<id>.json and reads answers/<id>.json. Files, not a socket: no port a
// web page or another user could reach, and nothing to grant.
type Channel struct{ Dir string }

func (c Channel) path(parts ...string) string {
	return filepath.Join(append([]string{c.Dir}, parts...)...)
}

var idRE = regexp.MustCompile(`^[0-9a-f]{16}$`)

// NewID is an intent's id.
func NewID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readJSON(path string, v any) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() || fi.Size() > MaxBody {
		return os.ErrInvalid
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// Beat says the app has a window and what it shows. The app calls it every second or two
// and when the state changes.
func (c Channel) Beat(s State) error {
	for _, d := range []string{"intents", "answers"} {
		if err := os.MkdirAll(c.path(d), 0o700); err != nil {
			return err
		}
	}
	return writeJSON(c.path("view.json"), s)
}

// Gone says the app has no window any more (it quits).
func (c Channel) Gone() { _ = os.Remove(c.path("view.json")) }

// View is the window's last state, and whether an app is there to ask.
func (c Channel) View() (State, bool) {
	fi, err := os.Stat(c.path("view.json"))
	if err != nil || time.Since(fi.ModTime()) > fresh {
		return State{}, false
	}
	var s State
	if readJSON(c.path("view.json"), &s) != nil {
		return State{}, false
	}
	return clean(s), true
}

// Ask sends an intent and waits for the window's answer, no longer than the intent lives.
// With no app it answers NoView at once.
func (c Channel) Ask(ctx context.Context, in Intent) Answer {
	if in.ID == "" {
		in.ID = NewID()
	}
	if in.TTL <= 0 {
		in.TTL = int(TTL / time.Second)
	}
	in.Hash = Hash()
	if _, ok := c.View(); !ok {
		return Answer{ID: in.ID, Answer: NoView}
	}
	req, ans := c.path("intents", in.ID+".json"), c.path("answers", in.ID+".json")
	if err := writeJSON(req, in); err != nil {
		return Answer{ID: in.ID, Answer: NoView}
	}
	defer os.Remove(req)
	deadline := time.NewTimer(time.Duration(in.TTL)*time.Second + 500*time.Millisecond)
	defer deadline.Stop()
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for {
		var a Answer
		if readJSON(ans, &a) == nil && a.ID == in.ID {
			_ = os.Remove(ans)
			return cleanAnswer(a)
		}
		select {
		case <-ctx.Done():
			return Answer{ID: in.ID, Answer: Timeout}
		case <-deadline.C:
			return Answer{ID: in.ID, Answer: Timeout}
		case <-tick.C:
		}
	}
}

// Pending are the intents waiting for the app, oldest first; each is taken (its file is
// removed), so an intent is handed to the window once. What is not an intent, or waited
// longer than it lives, is dropped.
func (c Channel) Pending() []Intent {
	entries, err := os.ReadDir(c.path("intents"))
	if err != nil {
		return nil
	}
	var out []Intent
	for _, e := range entries {
		p := c.path("intents", e.Name())
		id, isJSON := strings.CutSuffix(e.Name(), ".json")
		if !isJSON {
			if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > stale {
				_ = os.Remove(p)
			}
			continue
		}
		var in Intent
		fi, ierr := e.Info()
		err := readJSON(p, &in)
		_ = os.Remove(p)
		if ierr != nil || err != nil || !idRE.MatchString(id) || in.ID != id || in.TTL <= 0 || in.TTL > 30 ||
			time.Since(fi.ModTime()) > time.Duration(in.TTL)*time.Second {
			continue
		}
		in.Client = Plain(in.Client, 40)
		out = append(out, in)
	}
	if old, err := os.ReadDir(c.path("answers")); err == nil { // answers nobody read
		for _, e := range old {
			if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > stale {
				_ = os.Remove(c.path("answers", e.Name()))
			}
		}
	}
	return out
}

// Answer gives the window's reply to an intent.
func (c Channel) Answer(a Answer) {
	if idRE.MatchString(a.ID) {
		_ = writeJSON(c.path("answers", a.ID+".json"), a)
	}
}

// Plain is a string from the other program made safe to show or to hand to a model: no
// control characters, no longer than max.
func Plain(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > max {
		s = string(r[:max])
	}
	return s
}

var answers = map[string]bool{OK: true, Held: true, NotFound: true, Forbidden: true, Unsupported: true, NoView: true, Hidden: true, Timeout: true}

func clean(s State) State {
	s.Window, s.Screen = Plain(s.Window, 40), Plain(s.Screen, 40)
	s.Route, s.Link = Plain(s.Route, 2*maxValue), Plain(s.Link, 2*maxValue+20)
	s.Why, s.Showing = Plain(s.Why, MaxText), Plain(s.Showing, 20)
	s.Hash, s.Version = Plain(s.Hash, 32), Plain(s.Version, 40)
	return s
}

// cleanAnswer keeps only what an answer may hold (the app is another program, and what
// its window reports can hold text anyone wrote).
func cleanAnswer(a Answer) Answer {
	if !answers[a.Answer] {
		a.Answer = Timeout
	}
	a.Detail = Plain(a.Detail, MaxText)
	if a.State != nil {
		s := clean(*a.State)
		a.State = &s
	}
	return a
}
