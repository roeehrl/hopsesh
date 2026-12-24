package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/roeehrl/hopsesh/internal/core/appview"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Confirm is how a call that writes gets the person's agreement.
type Confirm string

const (
	// ConfirmAsk asks the person through the client (an MCP elicitation) where the client
	// can show one, and takes the tool's yes parameter where it cannot.
	ConfirmAsk Confirm = "ask"
	// ConfirmYes never asks through the client: a call that writes needs yes, as --yes on
	// the command line (for a client nobody watches).
	ConfirmYes Confirm = "yes"
)

// Consent is what the client can say for the person about one call.
type Consent struct {
	// CanAsk: the client can show the person a question (an MCP elicitation).
	CanAsk bool
	// Answered: the person was asked about this call; Yes is their answer.
	Answered bool
	Yes      bool
}

// Opened is how a command that ran in a terminal window went.
type Opened struct {
	// Terminal is the terminal app that opened it.
	Terminal string `json:"terminal"`
	// Ended says the command ended while the tool waited; Code is then its exit code
	// (-1: the window was closed first).
	Ended bool `json:"ended"`
	Code  int  `json:"exitCode"`
}

// Engine runs tool calls as commands.
type Engine struct {
	// NewRoot builds the command line.
	NewRoot Factory
	// Confirm is how writes are confirmed (ConfirmAsk when empty).
	Confirm Confirm
	// Window opens a command (its arguments after the program's name) in a terminal
	// window and waits for it. nil: such commands answer with the line to run.
	Window func(ctx context.Context, argv []string) (Opened, error)
	// View is where the hopsesh app's window is asked to show something (the show tools).
	// With no folder, the app is never there.
	View appview.Channel
	// Level is the saved setting of how much to show, read when the app is not running.
	Level func() string

	tools  []Tool
	writes sync.Mutex // one write at a time, as one person at a command line
}

// NewEngine reads the tools from the command line.
func NewEngine(newRoot Factory) (*Engine, error) {
	tools, err := Tools(newRoot(new(bytes.Buffer)))
	if err != nil {
		return nil, err
	}
	return &Engine{NewRoot: newRoot, tools: tools}, nil
}

// Tools are the engine's tools.
func (e *Engine) Tools() []Tool { return e.tools }

// Result is a call's answer.
type Result struct {
	Text string
	// JSON is Text as a JSON object, when it is one.
	JSON map[string]any
	// Failed says the command did not do what was asked: it failed, or it was not
	// confirmed.
	Failed bool
	// Ask is set, and nothing else, when the client has to ask the person this question
	// and call again with their answer.
	Ask string
}

func failed(format string, args ...any) Result {
	return Result{Text: fmt.Sprintf(format, args...), Failed: true}
}

// Call runs one tool call.
func (e *Engine) Call(ctx context.Context, tool string, raw json.RawMessage, consent Consent) Result {
	var t *Tool
	for i := range e.tools {
		if e.tools[i].Name == tool {
			t = &e.tools[i]
		}
	}
	if t == nil {
		return failed("unknown tool %s", tool)
	}
	in := map[string]any{}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return failed("the arguments are not a JSON object: %v", err)
		}
	}
	a, err := t.pick(in)
	if err != nil {
		return failed("%v", err)
	}
	call, yes, err := a.read(in, t.Grouped())
	if err != nil {
		return failed("%v", err)
	}
	argv := a.argv(call)
	kind := a.Policy.Kind(call)
	line := "hopsesh " + strings.Join(shown(argv), " ")
	if !flagLike(call.Args) {
		line = strings.Replace(line, " -- ", " ", 1)
	}

	if kind == Read {
		return e.run(ctx, a, call, argv, false)
	}
	if kind == Window && !a.Policy.Terminal {
		return failed("hopsesh %s cannot open in a terminal window", a.Key())
	}
	if res, ok := e.agreed(ctx, a, call, argv, line, kind, yes, consent); !ok {
		return res
	}
	if kind == Window {
		return e.shownRun(ctx, a, line, func() Result { return e.window(ctx, argv, line) })
	}
	e.writes.Lock()
	defer e.writes.Unlock()
	return e.shownRun(ctx, a, line, func() Result { return e.run(ctx, a, call, argv, true) })
}

// agreed gets the person's yes for a call that is not a Read. ok false: res says why it
// did not run, or is the question to ask them.
func (e *Engine) agreed(ctx context.Context, a Action, call Call, argv []string, line string, kind Kind, yes bool, consent Consent) (res Result, ok bool) {
	asks := e.Confirm != ConfirmYes && consent.CanAsk
	switch {
	case asks && consent.Answered && consent.Yes:
		return Result{}, true
	case asks && consent.Answered:
		return failed("Not run: the person declined.\n\n  %s", line), false
	case !asks && yes:
		return Result{}, true
	}
	plan := ""
	if kind == Write {
		var err error
		if plan, err = e.preview(ctx, a, call, argv); err != nil {
			return failed("%v", err), false
		}
		if plan != "" {
			plan = "\n\n" + plan
		}
	}
	if asks {
		what := "hopsesh wants to run:"
		if kind == Window {
			what = "hopsesh wants to open a terminal window for you and run:"
		}
		return Result{Ask: what + "\n\n  " + line + plan + "\n\nRun it?"}, false
	}
	what := "This changes things, so the person has to agree first."
	if kind == Window {
		what = "This opens a terminal window on the person's screen, so they have to agree first."
	}
	return failed("Not run. %s\n\n  %s%s\n\nShow the person this, and only after they say yes call the tool again with the same arguments and yes set to true.", what, line, plan), false
}

// previewLimit bounds the plan shown with a question.
const previewLimit = 4000

// preview is what a writing command would do, as its own words: its --dry-run where it
// has one, else, for a command whose policy says it asks before any write, what it prints
// before its question (without --yes, and with nobody at a terminal to answer, it stops
// there). "" when it has neither: the person is shown the command line alone. A plan that fails is the
// call's error: there is nothing to agree to.
func (e *Engine) preview(ctx context.Context, a Action, call Call, argv []string) (string, error) {
	var out string
	switch {
	case a.Has("dry-run"):
		var err error
		if out, err = e.exec(ctx, withFlag(argv, "--dry-run")); err != nil {
			return "", fmt.Errorf("%s", strings.TrimSpace(strings.TrimSpace(out)+"\nerror: "+err.Error()))
		}
	case a.Policy.Asks != nil && a.Policy.Asks(call):
		// It stops at its question, which may be its error ("pass --yes").
		out, _ = e.exec(ctx, argv)
	default:
		return "", nil
	}
	out = strings.TrimSpace(out)
	if r := []rune(out); len(r) > previewLimit {
		out = string(r[:previewLimit]) + "\n… (cut here; plan it with dry_run for the whole)"
	}
	return out, nil
}

// run runs the command and reads its output. agreed: the person said yes, so --yes is
// passed where the command takes it.
func (e *Engine) run(ctx context.Context, a Action, call Call, argv []string, agreed bool) Result {
	if agreed && a.Has("yes") {
		argv = withFlag(argv, "--yes")
	}
	if a.Has("json") && (a.Policy.NoJSON == nil || !a.Policy.NoJSON(call)) {
		argv = withFlag(argv, "--json")
	}
	out, err := e.exec(ctx, argv)
	res := Result{Text: strings.TrimRight(out, "\n")}
	if err != nil {
		res.Failed = true
		if res.Text != "" {
			res.Text += "\n"
		}
		res.Text += "error: " + err.Error()
		return res
	}
	// JSON goes out compact: the indentation is for people.
	var compact bytes.Buffer
	if json.Compact(&compact, []byte(out)) == nil && compact.Len() > 0 {
		res.Text = compact.String()
		var obj map[string]any
		if json.Unmarshal(compact.Bytes(), &obj) == nil {
			res.JSON = obj
		}
	}
	if res.Text == "" {
		res.Text = "done"
	}
	return res
}

// window opens the command in a terminal window for the person and reports how it went.
// What the command printed stays in that window.
func (e *Engine) window(ctx context.Context, argv []string, line string) Result {
	if e.Window == nil {
		return failed("This needs a person at a terminal, and hopsesh cannot open one from here. Ask them to run it themselves:\n\n  %s", line)
	}
	o, err := e.Window(ctx, argv)
	if err != nil {
		return failed("hopsesh could not open a terminal window (%v). Ask the person to run it themselves:\n\n  %s", err, line)
	}
	b, _ := json.Marshal(o)
	res := Result{Text: string(b)}
	_ = json.Unmarshal(b, &res.JSON)
	switch {
	case !o.Ended:
		res.Text += "\nIt is still open in " + o.Terminal + ": the person works in it there. What it prints stays in that window."
	case o.Code != 0:
		res.Failed = true
		res.Text += "\nIt ended with an error; the person saw why in " + o.Terminal + "."
	}
	return res
}

// exec runs the command line in this process and returns what it printed.
func (e *Engine) exec(ctx context.Context, argv []string) (string, error) {
	var out bytes.Buffer
	root := e.NewRoot(&out)
	root.SetArgs(argv)
	root.SetIn(strings.NewReader("")) // nobody is at a terminal: questions answer no
	err := root.ExecuteContext(WithHeadless(ctx))
	return out.String(), err
}

// pick is the action a call names.
func (t Tool) pick(in map[string]any) (Action, error) {
	if !t.Grouped() {
		return t.Actions[0], nil
	}
	name, _ := in["action"].(string)
	if a, ok := t.Action(name); ok {
		return a, nil
	}
	var names []string
	for _, a := range t.Actions {
		names = append(names, a.Name)
	}
	if name == "" {
		return Action{}, fmt.Errorf("%s needs an action: one of %s", t.Name, strings.Join(names, ", "))
	}
	return Action{}, fmt.Errorf("%s has no action %q: it has %s", t.Name, name, strings.Join(names, ", "))
}

// read turns a call's arguments into the command's arguments and flags, refusing a
// parameter the command does not have.
func (a Action) read(in map[string]any, grouped bool) (Call, bool, error) {
	call := Call{Flags: map[string]any{}}
	yes := false
	byParam := map[string]Flag{}
	for _, f := range a.Flags {
		byParam[f.Param] = f
	}
	for k, v := range in {
		switch {
		case k == "action" && grouped:
		case k == "args":
			list, ok := v.([]any)
			if !ok {
				return call, false, errors.New("args is a list of strings")
			}
			for _, x := range list {
				s, ok := x.(string)
				if !ok {
					return call, false, errors.New("args is a list of strings")
				}
				call.Args = append(call.Args, s)
			}
		case k == "yes":
			b, ok := v.(bool)
			if !ok {
				return call, false, errors.New("yes is true or false")
			}
			yes = b
		default:
			f, ok := byParam[k]
			if !ok {
				return call, false, fmt.Errorf("hopsesh %s has no parameter %q: it takes %s", a.Key(), k, a.params())
			}
			val, err := f.value(v)
			if err != nil {
				return call, false, fmt.Errorf("%s: %w", k, err)
			}
			call.Flags[f.Name] = val
		}
	}
	return call, yes, nil
}

func (a Action) params() string {
	names := []string{"args"}
	for _, f := range a.Flags {
		names = append(names, f.Param)
	}
	return strings.Join(names, ", ")
}

// value checks a parameter's JSON value against the flag's type.
func (f Flag) value(v any) (any, error) {
	switch schemaType(f.Type) {
	case "boolean":
		if b, ok := v.(bool); ok {
			return b, nil
		}
		return nil, errors.New("is true or false")
	case "integer":
		switch n := v.(type) {
		case float64:
			if n == float64(int64(n)) {
				return strconv.FormatInt(int64(n), 10), nil
			}
		case string:
			if _, err := strconv.ParseInt(n, 10, 64); err == nil {
				return n, nil
			}
		}
		return nil, errors.New("is a whole number")
	case "number":
		if n, ok := v.(float64); ok {
			return strconv.FormatFloat(n, 'g', -1, 64), nil
		}
		return nil, errors.New("is a number")
	case "array":
		list, ok := v.([]any)
		if !ok {
			return nil, errors.New("is a list of strings")
		}
		out := []string{}
		for _, x := range list {
			s, ok := x.(string)
			if !ok {
				return nil, errors.New("is a list of strings")
			}
			out = append(out, s)
		}
		return out, nil
	}
	if s, ok := v.(string); ok {
		return s, nil
	}
	return nil, errors.New("is a string")
}

// argv is the command line of a call: the command's words, its flags as --name=value,
// then "--" and the positional arguments, so an argument that looks like a flag is never
// read as one (a caller cannot pass --yes or an excluded flag that way).
func (a Action) argv(c Call) []string {
	argv := append([]string{}, a.Path...)
	names := make([]string, 0, len(c.Flags))
	for n := range c.Flags {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		switch v := c.Flags[n].(type) {
		case bool:
			if v {
				argv = append(argv, "--"+n)
			} else {
				argv = append(argv, "--"+n+"=false")
			}
		case string:
			argv = append(argv, "--"+n+"="+v)
		case []string:
			for _, s := range v {
				argv = append(argv, "--"+n+"="+s)
			}
		}
	}
	if len(c.Args) > 0 {
		argv = append(append(argv, "--"), c.Args...)
	}
	return argv
}

// withFlag adds a flag before the "--" that ends the flags.
func withFlag(argv []string, flag string) []string {
	out := make([]string, 0, len(argv)+1)
	done := false
	for _, a := range argv {
		if a == "--" && !done {
			out = append(out, flag)
			done = true
		}
		out = append(out, a)
	}
	if !done {
		out = append(out, flag)
	}
	return out
}

// flagLike reports whether an argument could be read as a flag.
func flagLike(args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "-") {
			return true
		}
	}
	return false
}

// shown is a command line for a person to read: arguments with spaces quoted.
func shown(argv []string) []string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if a == "" || strings.ContainsAny(a, " \t\n\"'\\$`") {
			a = strconv.Quote(a)
		}
		out[i] = a
	}
	return out
}

type headlessKey struct{}

// WithHeadless marks a command run as one nobody is at a terminal for: steps that need a
// terminal open in a window of the person's terminal app instead.
func WithHeadless(ctx context.Context) context.Context {
	return context.WithValue(ctx, headlessKey{}, true)
}

// Headless reports whether the run was started by the server.
func Headless(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(headlessKey{}).(bool)
	return v
}
