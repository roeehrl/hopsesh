package gui

import (
	"os"
	"time"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/core/pty"
	"github.com/roeehrl/hopsesh/internal/core/termapp"
)

// TabCommand is a hopsesh command another hopsesh program asked the app to run where the
// person can see and answer it (the MCP server: a password, a sign-in, a hand-off's step).
const TabCommand = "command"

// ServeTerminalRequests opens, in a tab of the hopsesh Terminal, what hopsesh programs
// without a terminal ask for (app.AskAppTerminal): until Shutdown, and only while the app
// is set to open things in its own Terminal (otherwise they use the terminal app, as they
// do when the app is not running). The window program calls it once.
func (a *App) ServeTerminalRequests() {
	if a.Terms == nil {
		return
	}
	go func() {
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		serving, beat := false, time.Time{}
		for range tick.C {
			a.mu.Lock()
			closing := a.closing
			here := route("", a.core.Cfg.AppResume()) == WhereHere
			a.mu.Unlock()
			core := a.snapshot()
			if closing || !here {
				if serving {
					core.AppTerminalGone()
					serving = false
				}
				if closing {
					return
				}
				continue
			}
			if time.Since(beat) > 2*time.Second {
				if core.AppTerminalBeat() != nil {
					continue
				}
				serving, beat = true, time.Now()
			}
			for _, r := range core.AppTerminalRequests() {
				core.AnswerAppTerminal(r, a.commandTab(r) == nil)
			}
		}
	}()
}

// commandTab opens the tab for a request: hopsesh's own command-line program running the
// request's verb on its id, and nothing else.
func (a *App) commandTab(r app.AppTermRequest) error {
	prog, err := app.CLIExecutable()
	if err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	a.mu.Lock()
	sys := a.core.Cfg.Terminal.SystemConsole
	a.mu.Unlock()
	what := map[string]string{
		"terminal-cli":  "a hopsesh command",
		"terminal-step": "a hand-off's step",
		"terminal-open": "an agent's program",
	}[r.Verb]
	spec := pty.Spec{Argv: app.VerbArgv(prog, r.Verb, r.ID), Dir: home, Title: tabTitle("hopsesh", "asked by an agent"), Private: true, SystemConsole: sys}
	core := a.snapshot()
	_, err = a.Terms.Open(spec, TabSetup{Meta: TabMeta{Kind: TabCommand, Command: what + ", asked for by an agent through hopsesh's MCP server"},
		Exited: func(pty.Info) {
			// A tab closed before its command ended: tell the program that waits for it.
			if r.Verb == "terminal-step" {
				return // a step's waiter reads its own outcome and gives up by itself
			}
			if _, ok := core.LaunchExit(termapp.Handle{Verb: r.Verb, Ticket: r.ID}); !ok {
				_ = core.CommandExit(r.ID, -1)
			}
		}})
	return err
}
