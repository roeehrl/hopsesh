package cli

import (
	"context"
	"errors"
	"fmt"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/appview"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/core/termapp"
	"github.com/roeehrl/hopsesh/internal/ui/mcp"
	"github.com/roeehrl/hopsesh/internal/version"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// The MCP server: `hopsesh mcp` serves every command as a tool to a coding agent, on
// standard input and output (internal/ui/mcp). A tool call runs the command in this
// process. Nobody is at a terminal here, so what needs one (a password, a sign-in, a
// cloud's own program, a session to work in) opens in a window of the person's terminal
// app, through the hidden terminal-cli and terminal-step verbs.

func mcpCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "Serve hopsesh's commands to a coding agent as MCP tools, on standard input and output",
		Long: `Runs an MCP (Model Context Protocol) server on standard input and output, for a coding
agent to start: every hopsesh command is a tool (a command with sub-commands takes an
action), with the command's flags as its parameters and its JSON output as the answer.

Reading runs at once. A call that changes something asks you first: through the agent's
own question (an MCP elicitation) where the agent can show one, else the agent must pass
yes after you agreed in the conversation. --confirm yes never asks through the agent (for
one nobody watches): such a call then needs yes.

A command that needs you at a terminal (a password, a sign-in, a session to work in) opens
in a tab of the hopsesh app's Terminal when the app is running, else in a window of your
terminal app (hopsesh terminals), and the tool says how it ended. A password is never a
parameter.

It needs neither the hopsesh app nor hopsesh serve; what it does shows in the app's
Activity like anything done at the command line.

  hopsesh mcp install    add it to every installed agent's MCP settings (or update it)
  hopsesh mcp status     show where it is installed
  hopsesh mcp remove     take it out again`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			confirm, _ := cmd.Flags().GetString("confirm")
			if confirm != string(mcp.ConfirmAsk) && confirm != string(mcp.ConfirmYes) {
				return fmt.Errorf("--confirm is ask or yes, not %q", confirm)
			}
			e, err := newEngine()
			if err != nil {
				return err
			}
			e.Confirm = mcp.Confirm(confirm)
			// The protocol owns standard input and output from here: anything else a command
			// or a program it starts would print there goes to standard error, and nothing
			// reads the client's stream but the server.
			in, out := os.Stdin, os.Stdout
			os.Stdout = os.Stderr
			if null, err := os.Open(os.DevNull); err == nil {
				os.Stdin = null
			}
			return mcp.Serve(cmd.Context(), e, version.Version, &sdk.IOTransport{Reader: in, Writer: out})
		},
	}
	cmd.Flags().String("confirm", string(mcp.ConfirmAsk), "how a call that changes something is confirmed: ask (the agent asks you, else it passes yes) or yes (it passes yes)")
	addMCPInstallCommands(cmd)
	return cmd
}

// newEngine is the tools over this program's own command line.
func newEngine() (*mcp.Engine, error) {
	reg := modules
	e, err := mcp.NewEngine(func(out io.Writer) *cobra.Command { return NewRoot(out, reg) })
	if err != nil {
		return nil, err
	}
	e.Window = openCommandWindow
	e.View = appview.Channel{Dir: filepath.Join(config.StateDir(), "app-view")}
	e.Level = func() string {
		if cfg, err := config.Load(); err == nil {
			return cfg.AgentShowing
		}
		return ""
	}
	return e, nil
}

// windowWait is how long a tool call waits for a command in a terminal window: after it
// the window stays, and the tool says it is still open.
const windowWait = 20 * time.Minute

// openCommandWindow opens one of hopsesh's commands in the person's terminal app and waits
// for it to end.
func openCommandWindow(ctx context.Context, argv []string) (mcp.Opened, error) {
	r, err := newRun(&cobra.Command{})
	if err != nil {
		return mcp.Opened{}, err
	}
	defer r.app.Catalog.Close()
	prog, err := os.Executable()
	if err != nil {
		return mcp.Opened{}, err
	}
	o, err := r.openVerb(ctx, "terminal-cli", func() (string, error) { return r.app.SaveCommand(argv) },
		func(octx context.Context) (termapp.Opened, error) {
			return r.app.OpenCommandInTerminal(octx, prog, nil, argv)
		})
	if err != nil {
		return mcp.Opened{}, err
	}
	res := mcp.Opened{Terminal: o.Terminal}
	wctx, cancel := context.WithTimeout(ctx, windowWait)
	defer cancel()
	// Where the terminal can say so, a window closed before the command ended ends the wait.
	closed, _ := r.app.WatchLaunch(wctx, o.Handle)
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	for {
		if code, ok := r.app.LaunchExit(o.Handle); ok {
			res.Ended, res.Code = true, code
			return res, nil
		}
		select {
		case <-wctx.Done():
			return res, nil
		case code, ok := <-closed:
			closed = nil
			if ok {
				res.Ended, res.Code = true, code
				return res, nil
			}
		case <-tick.C:
		}
	}
}

// appTerminal is what a tool's answer calls the hopsesh app's own Terminal.
const appTerminal = "the hopsesh app's Terminal"

// openVerb opens one of hopsesh's verbs on an id where the person is: in a tab of the
// hopsesh app's Terminal when the app is running and set to open things there, else in
// their terminal app (inTerminalApp). save writes the ticket the app's tab would run; it
// is dropped when the terminal app opens its own.
func (r *run) openVerb(ctx context.Context, verb string, save func() (string, error), inTerminalApp func(context.Context) (termapp.Opened, error)) (termapp.Opened, error) {
	id, err := save()
	if err != nil {
		return termapp.Opened{}, err
	}
	if r.app.AskAppTerminal(ctx, verb, id) {
		return termapp.Opened{Terminal: appTerminal, Handle: termapp.Handle{Terminal: appTerminal, Verb: verb, Ticket: id}}, nil
	}
	if verb != "terminal-step" {
		r.app.DropTicket(id) // the terminal app's launch writes its own
	}
	octx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	o, err := inTerminalApp(octx)
	if err != nil && octx.Err() != nil {
		// The usual reason: macOS is asking whether hopsesh may control the terminal app.
		return o, fmt.Errorf("the terminal app did not answer in time; if the system asked whether hopsesh may control it, allow that and try again: %w", err)
	}
	return o, err
}

// openLaunch opens an agent's program (a session, a sign-in, a driver's step) the same
// way, through the terminal-open verb.
func (r *run) openLaunch(ctx context.Context, prog string, l app.Launch) (termapp.Opened, error) {
	return r.openVerb(ctx, "terminal-open", func() (string, error) { return r.app.NewTicket(l) },
		func(octx context.Context) (termapp.Opened, error) { return r.app.OpenInTerminal(octx, prog, nil, l) })
}

// terminalCLICmd is the hidden command a terminal app runs for a command the MCP server
// handed to a window (a ticket): it runs that command here, where the person is, and
// leaves its exit code for the server.
func terminalCLICmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:    "terminal-cli <ticket>",
		Short:  "Run a hopsesh command the MCP server handed to this terminal (used by hopsesh)",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			useDirFlags(cmd)
			r, err := newRun(cmd)
			if err != nil {
				return err
			}
			defer r.app.Catalog.Close()
			tio := r.terminalIO(cmd)
			argv, err := r.app.TakeCommand(args[0])
			if err == nil {
				err = checkTerminalCommand(argv)
			}
			if err != nil {
				if termapp.IsTicket(args[0]) {
					_ = r.app.CommandExit(args[0], -1)
				}
				return holdUntilReturn(tio, fmt.Errorf("could not run this: %w", err))
			}
			fmt.Fprintf(tio.Out, "hopsesh: an agent asked to run this for you, through hopsesh's MCP server:\n\n  hopsesh %s\n\n", strings.Join(argv, " "))
			root := NewRoot(os.Stdout, modules)
			root.SetArgs(argv)
			root.SetIn(os.Stdin)
			runErr := root.Execute()
			code := 0
			if runErr != nil {
				code = 1
				if c, ok := ExitStatus(runErr); ok {
					code = c
				}
			}
			_ = r.app.CommandExit(args[0], code)
			if runErr == nil {
				fmt.Fprintln(tio.Out, "\n✓ Done. The agent was told it finished.")
			}
			return holdUntilReturn(tio, runErr)
		},
	}
	addDirFlags(cmd)
	return cmd
}

// checkTerminalCommand refuses a ticket that would run anything but a command the MCP
// server may open a window for (a ticket is hopsesh's own, in its private state folder;
// this is a second check).
func checkTerminalCommand(argv []string) error {
	root := NewRoot(io.Discard, modules)
	c, _, err := root.Find(argv)
	if err != nil {
		return err
	}
	key := strings.TrimSpace(strings.TrimPrefix(c.CommandPath(), root.Name()))
	if !c.Runnable() || c.Hidden || !mcp.TerminalCommand(key) {
		return fmt.Errorf("hopsesh %s is not a command that opens in a terminal window", key)
	}
	return nil
}

// stepWait is how long a hand-off waits for its step in a terminal window, as the app.
const stepWait = 25 * time.Minute

// windowSteps runs a terminal step (a cloud's own program that starts a session only in a
// terminal the person answers) in a window of the person's terminal app, for a run nobody
// is at a terminal for: the window's verb runs the step and leaves its outcome.
func (r *run) windowSteps() move.StepRunner {
	return func(ctx context.Context, s move.TermStep) (move.StepResult, error) {
		id, err := r.app.SaveStep(s)
		if err != nil {
			return move.StepResult{}, err
		}
		defer r.app.DropStep(id)
		prog, err := os.Executable()
		if err != nil {
			return move.StepResult{}, err
		}
		o, err := r.openVerb(ctx, "terminal-step", func() (string, error) { return id, nil },
			func(octx context.Context) (termapp.Opened, error) {
				return r.app.OpenStepInTerminal(octx, prog, nil, id, s.Run.Dir)
			})
		if err != nil {
			return move.StepResult{}, fmt.Errorf("%w: hopsesh could not open a terminal for %s (%v); run the hand-off in your own terminal instead", agent.ErrNoSession, s.CloudTitle, err)
		}
		ctx, cancel := context.WithTimeout(ctx, stepWait)
		defer cancel()
		closed, _ := r.app.WatchLaunch(ctx, o.Handle)
		tick := time.NewTicker(400 * time.Millisecond)
		defer tick.Stop()
		for {
			out, err := r.app.StepOutcomeOf(id)
			switch {
			case err != nil:
				return move.StepResult{}, err
			case out == nil:
			case out.Session != nil:
				return move.StepResult{Session: *out.Session}, nil
			case out.NoSession:
				return move.StepResult{}, fmt.Errorf("%w: %s", agent.ErrNoSession, out.Error)
			default:
				return move.StepResult{}, errors.New(out.Error)
			}
			select {
			case <-ctx.Done():
				return move.StepResult{}, fmt.Errorf("%w: hopsesh stopped waiting for the terminal window", agent.ErrNoSession)
			case _, ok := <-closed:
				closed = nil
				if ok {
					if out, _ := r.app.StepOutcomeOf(id); out == nil {
						return move.StepResult{}, fmt.Errorf("%w: the terminal window was closed before %s finished", agent.ErrNoSession, s.CloudTitle)
					}
				}
			case <-tick.C:
			}
		}
	}
}

// openInWindow opens a launch (a session to work in) in the person's terminal app and
// does not wait for it, for a run nobody is at a terminal for.
func (r *run) openInWindow(ctx context.Context, l app.Launch) error {
	prog, err := os.Executable()
	if err != nil {
		return err
	}
	o, err := r.openLaunch(ctx, prog, l)
	if err != nil {
		return err
	}
	r.printf("Opened in %s.\n", o.Terminal)
	return nil
}

// windowRunHere runs a driver's command (a hop's teleport) in a window of the person's
// terminal app and waits for it, for a run nobody is at a terminal for.
func (r *run) windowRunHere(ctx context.Context, c agent.Command) error {
	if len(c.Argv) == 0 {
		return errors.New("no command to run")
	}
	prog, err := os.Executable()
	if err != nil {
		return err
	}
	o, err := r.openLaunch(ctx, prog, app.Launch{Kind: termapp.KindStep, Run: c})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, stepWait)
	defer cancel()
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	for {
		if code, ok := r.app.LaunchExit(o.Handle); ok {
			if code != 0 {
				return fmt.Errorf("%s exited with code %d in %s", c.Argv[0], code, o.Terminal)
			}
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.New("hopsesh stopped waiting for the terminal window")
		case <-tick.C:
		}
	}
}
