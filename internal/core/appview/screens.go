// Package appview is what hopsesh programs without a window (the MCP server) and the
// hopsesh app agree on so that an agent can show its work in the app's window: the list
// of screens, the routes that address them, the closed list of intents and answers, and
// the channel in the state folder they travel through. The app does what an intent asks
// through its own navigation; nothing here names a click, a key or a script.
package appview

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
)

// Param is one parameter of a screen.
type Param struct {
	Name string `json:"name"`
	// Type is "string" or "enum" (Values).
	Type   string   `json:"type"`
	Values []string `json:"values,omitempty"`
	What   string   `json:"what"`
}

// Screen is a place in the app a person can be.
type Screen struct {
	// Name is stable and never reused for another screen.
	Name string `json:"name"`
	What string `json:"what"`
	// Window is the window it lives in: "main".
	Window string  `json:"window"`
	Params []Param `json:"params,omitempty"`
}

// Screens is every screen of the app, declared once. The window's navigation, the links,
// the agent's list of screens and the check of every intent come from it. A new screen or
// parameter is declared here in the same change (TestScreensMatchGolden, and the window's
// own test that it can open each of them).
var Screens = []Screen{
	{Name: "sessions", Window: "main", What: "The sessions on this and the other machines and clouds, with the selected session's details beside the list. Where a moved, continued, pulled or brought-back session is seen.", Params: []Param{
		{Name: "machine", Type: "string", What: "The machine or cloud of the session to select, as hopsesh ls names it. With session."},
		{Name: "session", Type: "string", What: "The session to select: its key, <agent>/<id>, as hopsesh ls gives it."},
		{Name: "scope", Type: "enum", Values: []string{"all", "needs", "here", "machine", "cloud"}, What: "Which place's sessions are listed: all, the ones that need the person, this machine, one machine or one cloud (place)."},
		{Name: "place", Type: "string", What: "The machine or cloud of scope machine or cloud."},
	}},
	{Name: "activity", Window: "main", What: "What hopsesh changed, newest first, each with its undo: moves, continuations, hand-offs, hops and sessions brought back. At the top, the work an agent's tools are doing now and what they just finished.", Params: []Param{
		{Name: "entry", Type: "string", What: "The change to point at: its id (the journal a tool's result names)."},
		{Name: "job", Type: "string", What: "The running or just finished work to point at: its id, from a tool's show hint."},
	}},
	{Name: "settings", Window: "main", What: "The app's settings.", Params: []Param{
		{Name: "tab", Type: "enum", Values: []string{"general", "machines", "clouds", "desktop", "agents", "history", "terminal", "updates"}, What: "The settings page. machines also holds this machine's command, skill, MCP server and protection."},
		{Name: "machine", Type: "string", What: "On machines or clouds: the machine or cloud whose page is open; \"here\" is this machine."},
	}},
	{Name: "accounts", Window: "main", What: "The agents' accounts on this machine and which sessions belong to which."},
}

// ByName finds a screen.
func ByName(name string) (Screen, bool) {
	for _, s := range Screens {
		if s.Name == name {
			return s, true
		}
	}
	return Screen{}, false
}

// Hash names this list. The app and the server compare theirs: an app with another list
// answers unsupported.
func Hash() string {
	var b strings.Builder
	for _, s := range Screens {
		fmt.Fprintf(&b, "%s|%s\n", s.Name, s.Window)
		for _, p := range s.Params {
			fmt.Fprintf(&b, "  %s|%s|%s\n", p.Name, p.Type, strings.Join(p.Values, ","))
		}
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:8])
}

// Describe is the list as text, for the golden file.
func Describe() string {
	var b strings.Builder
	fmt.Fprintf(&b, "hash %s\n", Hash())
	for _, s := range Screens {
		fmt.Fprintf(&b, "\n%s (%s)\n  %s\n", s.Name, s.Window, s.What)
		for _, p := range s.Params {
			t := p.Type
			if len(p.Values) > 0 {
				t = strings.Join(p.Values, "|")
			}
			fmt.Fprintf(&b, "  %s: %s\n    %s\n", p.Name, t, p.What)
		}
	}
	return b.String()
}

// Route addresses a screen with its parameters.
type Route struct {
	Screen string            `json:"screen"`
	Params map[string]string `json:"params,omitempty"`
}

// maxValue bounds one parameter's value.
const maxValue = 300

// Check makes the route of a screen and parameters, or says what the screen list does not
// declare. Empty values are left out.
func Check(screen string, params map[string]string) (Route, error) {
	s, ok := ByName(screen)
	if !ok {
		return Route{}, fmt.Errorf("no screen %q; the screens are %s", screen, strings.Join(names(), ", "))
	}
	r := Route{Screen: screen}
	for k, v := range params {
		if v == "" {
			continue
		}
		var p *Param
		for i := range s.Params {
			if s.Params[i].Name == k {
				p = &s.Params[i]
			}
		}
		switch {
		case p == nil:
			return Route{}, fmt.Errorf("screen %s has no parameter %q", screen, k)
		case len(v) > maxValue || strings.ContainsAny(v, "\x00\r\n"):
			return Route{}, fmt.Errorf("parameter %s is not a value hopsesh takes", k)
		case p.Type == "enum" && !contains(p.Values, v):
			return Route{}, fmt.Errorf("parameter %s of %s is one of %s", k, screen, strings.Join(p.Values, ", "))
		}
		if r.Params == nil {
			r.Params = map[string]string{}
		}
		r.Params[k] = v
	}
	return r, nil
}

func names() []string {
	var out []string
	for _, s := range Screens {
		out = append(out, s.Name)
	}
	return out
}

func contains(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// String is the route as text: settings?machine=here&tab=machines.
func (r Route) String() string {
	if len(r.Params) == 0 {
		return r.Screen
	}
	keys := make([]string, 0, len(r.Params))
	for k := range r.Params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	q := make([]string, 0, len(keys))
	for _, k := range keys {
		q = append(q, url.QueryEscape(k)+"="+url.QueryEscape(r.Params[k]))
	}
	return r.Screen + "?" + strings.Join(q, "&")
}

// Parse reads a route's text and checks it.
func Parse(s string) (Route, error) {
	screen, query, _ := strings.Cut(s, "?")
	vals, err := url.ParseQuery(query)
	if err != nil {
		return Route{}, errors.New("not a route")
	}
	params := map[string]string{}
	for k, v := range vals {
		if len(v) != 1 {
			return Route{}, fmt.Errorf("parameter %s is given more than once", k)
		}
		params[k] = v[0]
	}
	return Check(screen, params)
}

// linkPrefix starts hopsesh's links to a screen. (hopsesh://session/… is the older link to
// one session, which other apps hold.)
const linkPrefix = "hopsesh://show/"

// Link is the route as a link the person can click: it opens the app there. A link only
// navigates; it never does or confirms anything.
func (r Route) Link() string { return linkPrefix + r.String() }

// ParseLink reads a link to a screen. ok is false for any other link; err says what is
// wrong with one that is.
func ParseLink(raw string) (r Route, ok bool, err error) {
	if !strings.HasPrefix(raw, linkPrefix) {
		return Route{}, false, nil
	}
	r, err = Parse(strings.TrimPrefix(raw, linkPrefix))
	return r, true, err
}
