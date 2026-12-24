package app

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// The hopsesh app's own Terminal, for hopsesh programs that are not the app. The MCP
// server (hopsesh mcp) has no terminal, so what needs a person at one opens in a window.
// When the app is running and set to open things in its own Terminal, that window is a
// tab there; otherwise it is the person's terminal app (terminal.go).
//
// The two programs meet in the state folder, which only the user can read or write. The
// app keeps a file fresh while it serves requests. The other program writes an empty file
// named for one of hopsesh's own verbs and a ticket or step id, and the app opens a tab
// that runs exactly `<hopsesh> <verb> <id>`: the request names nothing else, so it can
// start nothing a ticket or step file of hopsesh's could not. The app answers by moving
// the file to claimed, or by removing it (refused: the caller uses the terminal app).

// AppTermRequest asks the app for a tab running one of hopsesh's verbs on an id.
type AppTermRequest struct {
	Verb string
	ID   string
}

func (r AppTermRequest) name() string { return r.Verb + "." + r.ID }

// appTermVerbs are the verbs a request may name.
var appTermVerbs = map[string]bool{"terminal-cli": true, "terminal-open": true, "terminal-step": true}

var appTermID = regexp.MustCompile(`^[0-9a-f]{16}$`)

func (r AppTermRequest) valid() bool { return appTermVerbs[r.Verb] && appTermID.MatchString(r.ID) }

const (
	// appTermFresh is how old the app's sign of life may be.
	appTermFresh = 6 * time.Second
	// appTermWait is how long a request waits for the app.
	appTermWait = 4 * time.Second
	// appTermStale is when the app drops a request nobody waits for any more.
	appTermStale = 30 * time.Second
)

func (a *App) appTermDir(sub ...string) string {
	return filepath.Join(append([]string{a.StateDir, "app-terminal"}, sub...)...)
}

// AppTerminalBeat says the app is running and opens requests in its Terminal. The app
// calls it every second or two.
func (a *App) AppTerminalBeat() error {
	for _, d := range []string{"requests", "claimed"} {
		if err := os.MkdirAll(a.appTermDir(d), 0o700); err != nil {
			return err
		}
	}
	p := a.appTermDir("alive")
	now := time.Now()
	if err := os.Chtimes(p, now, now); err == nil {
		return nil
	}
	return os.WriteFile(p, nil, 0o600)
}

// AppTerminalGone says the app stopped serving requests (it quits, or its Terminal is
// set to the terminal app).
func (a *App) AppTerminalGone() { _ = os.Remove(a.appTermDir("alive")) }

func (a *App) appTerminalAlive() bool {
	fi, err := os.Stat(a.appTermDir("alive"))
	return err == nil && time.Since(fi.ModTime()) < appTermFresh
}

// AskAppTerminal asks the running app to open `hopsesh <verb> <id>` in a tab of its
// Terminal, and reports whether it did. false (at once when no app serves requests): the
// caller opens it in the terminal app instead.
func (a *App) AskAppTerminal(ctx context.Context, verb, id string) bool {
	r := AppTermRequest{Verb: verb, ID: id}
	if !r.valid() || !a.appTerminalAlive() {
		return false
	}
	req, claim := a.appTermDir("requests", r.name()), a.appTermDir("claimed", r.name())
	if err := os.WriteFile(req, nil, 0o600); err != nil {
		return false
	}
	claimed := func() bool {
		if _, err := os.Stat(claim); err != nil {
			return false
		}
		_ = os.Remove(claim)
		return true
	}
	deadline := time.NewTimer(appTermWait)
	defer deadline.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if claimed() {
			return true
		}
		if _, err := os.Stat(req); err != nil {
			return claimed() // taken: opened, or refused
		}
		select {
		case <-ctx.Done():
		case <-deadline.C:
		case <-tick.C:
			continue
		}
		// Nobody answered. Taking the request back decides it: if the app took it first,
		// its answer stands.
		if os.Remove(req) != nil {
			time.Sleep(300 * time.Millisecond)
			return claimed()
		}
		return false
	}
}

// AppTerminalRequests are the requests waiting for the app, oldest first. Anything in the
// folder that is not a request, or that waited too long, is removed.
func (a *App) AppTerminalRequests() []AppTermRequest {
	entries, err := os.ReadDir(a.appTermDir("requests"))
	if err != nil {
		return nil
	}
	var out []AppTermRequest
	for _, e := range entries {
		verb, id, _ := strings.Cut(e.Name(), ".")
		r := AppTermRequest{Verb: verb, ID: id}
		fi, err := e.Info()
		if !r.valid() || err != nil || !fi.Mode().IsRegular() || time.Since(fi.ModTime()) > appTermStale {
			_ = os.Remove(a.appTermDir("requests", e.Name()))
			continue
		}
		out = append(out, r)
	}
	// Answers nobody read.
	if old, err := os.ReadDir(a.appTermDir("claimed")); err == nil {
		for _, e := range old {
			if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > appTermStale {
				_ = os.Remove(a.appTermDir("claimed", e.Name()))
			}
		}
	}
	return out
}

// AnswerAppTerminal answers a request: opened (the tab runs) or not (the caller uses the
// terminal app).
func (a *App) AnswerAppTerminal(r AppTermRequest, opened bool) {
	if !r.valid() {
		return
	}
	req := a.appTermDir("requests", r.name())
	if opened {
		if os.Rename(req, a.appTermDir("claimed", r.name())) == nil {
			return
		}
	}
	_ = os.Remove(req)
}

// VerbArgv is the command a tab runs for one of hopsesh's verbs: the program, the verb,
// the id and this process's settings and state folders.
func VerbArgv(prog, verb, id string) []string {
	return append([]string{prog, verb, id}, dirArgs()...)
}
