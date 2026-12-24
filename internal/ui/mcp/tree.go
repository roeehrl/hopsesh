// Package mcp serves hopsesh's commands to coding agents over the Model Context Protocol
// (`hopsesh mcp`, on standard input and output).
//
// The tools are made from the command line's own tree: one tool per top-level command,
// whose sub-commands are its actions and whose flags are its parameters. Nothing is
// written by hand per command except its policy (policy.go): whether it only reads,
// writes, or needs a person at a terminal. So every command and flag the command line has
// is reachable here, and a test fails when one is added without a policy. A call runs the
// same command, in this process, with its JSON output.
package mcp

import (
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Factory builds the command line afresh (flags keep their values between runs of one
// tree, so every call gets its own), writing to out.
type Factory func(out io.Writer) *cobra.Command

// skipped are cobra's own commands, as in internal/devtools/clitree.
var skipped = map[string]bool{"help": true, "completion": true}

// Flag is one flag of a command, as a tool parameter.
type Flag struct {
	Name  string // as the command line has it: dry-run
	Param string // as the tool has it: dry_run
	Type  string // pflag's type name: bool, string, int, stringSlice, …
	Usage string
}

// Action is one runnable command.
type Action struct {
	// Name is the action's name in its tool ("" for a tool with one command).
	Name string
	// Path is the command's words after the program's name: ["hosts", "add"].
	Path  []string
	Use   string
	Short string
	Flags []Flag
	// all is every flag the command has, the excluded ones included.
	all map[string]bool
	// Policy is the command's (policy.go).
	Policy Policy
}

// Key is the command's path as the policy table names it: "hosts add".
func (a Action) Key() string { return strings.Join(a.Path, " ") }

// Has reports whether the command has the flag (an excluded one too).
func (a Action) Has(flag string) bool { return a.all[flag] }

// Tool is one top-level command with the runnable commands under it.
type Tool struct {
	Name    string // hopsesh_hosts
	Command string // hosts
	Short   string
	Actions []Action
}

// Grouped reports whether the tool takes an action (it has sub-commands).
func (t Tool) Grouped() bool { return len(t.Actions) != 1 || t.Actions[0].Name != "" }

// Action finds an action by name.
func (t Tool) Action(name string) (Action, bool) {
	for _, a := range t.Actions {
		if a.Name == name {
			return a, true
		}
	}
	return Action{}, false
}

// ToolName is the tool a top-level command becomes.
func ToolName(command string) string { return "hopsesh_" + strings.ReplaceAll(command, "-", "_") }

// ParamName is the parameter a flag becomes.
func ParamName(flag string) string { return strings.ReplaceAll(flag, "-", "_") }

// Commands lists every visible runnable command of the tree by its policy key ("" for the
// program itself), with its flags (the excluded ones included: callers filter).
func Commands(root *cobra.Command) map[string][]string {
	out := map[string][]string{}
	var walk func(c *cobra.Command, path []string)
	walk = func(c *cobra.Command, path []string) {
		if c.Runnable() {
			var flags []string
			visit(c, func(f *pflag.Flag) { flags = append(flags, f.Name) })
			out[strings.Join(path, " ")] = flags
		}
		for _, sub := range c.Commands() {
			if sub.IsAvailableCommand() && !skipped[sub.Name()] {
				walk(sub, append(append([]string{}, path...), sub.Name()))
			}
		}
	}
	walk(root, nil)
	return out
}

// visit calls fn for each visible flag of c, its own and inherited, by name.
func visit(c *cobra.Command, fn func(*pflag.Flag)) {
	seen := map[string]bool{}
	var flags []*pflag.Flag
	add := func(f *pflag.Flag) {
		if !f.Hidden && !seen[f.Name] && f.Name != "help" {
			seen[f.Name] = true
			flags = append(flags, f)
		}
	}
	c.LocalFlags().VisitAll(add)
	c.InheritedFlags().VisitAll(add)
	sort.Slice(flags, func(i, j int) bool { return flags[i].Name < flags[j].Name })
	for _, f := range flags {
		fn(f)
	}
}

// Tools makes the tools from the tree: every visible runnable command whose policy serves
// it. A command without a policy is an error (the parity test's first line of defence).
func Tools(root *cobra.Command) ([]Tool, error) {
	var tools []Tool
	for _, top := range root.Commands() {
		if !top.IsAvailableCommand() || skipped[top.Name()] {
			continue
		}
		t := Tool{Name: ToolName(top.Name()), Command: top.Name(), Short: top.Short}
		subs := false
		for _, sub := range top.Commands() {
			subs = subs || (sub.IsAvailableCommand() && !skipped[sub.Name()])
		}
		var walk func(c *cobra.Command, path []string) error
		walk = func(c *cobra.Command, path []string) error {
			if c.Runnable() {
				key := strings.Join(path, " ")
				p, ok := policies[key]
				if !ok {
					return fmt.Errorf("hopsesh %s has no MCP policy: add it to policies in internal/ui/mcp/policy.go", key)
				}
				if p.Kind != nil {
					a := Action{Path: path, Use: c.Use, Short: c.Short, Policy: p, all: map[string]bool{}}
					switch {
					case len(path) > 1:
						a.Name = strings.Join(path[1:], " ")
					case subs:
						if p.Bare == "" {
							return fmt.Errorf("hopsesh %s runs by itself and has sub-commands: its policy needs Bare, the name of that action", key)
						}
						a.Name = p.Bare
					}
					visit(c, func(f *pflag.Flag) {
						a.all[f.Name] = true
						if _, out := excludedFlags[f.Name]; !out {
							a.Flags = append(a.Flags, Flag{Name: f.Name, Param: ParamName(f.Name), Type: f.Value.Type(), Usage: f.Usage})
						}
					})
					t.Actions = append(t.Actions, a)
				}
			}
			for _, sub := range c.Commands() {
				if sub.IsAvailableCommand() && !skipped[sub.Name()] {
					if err := walk(sub, append(append([]string{}, path...), sub.Name())); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if err := walk(top, []string{top.Name()}); err != nil {
			return nil, err
		}
		if len(t.Actions) > 0 {
			tools = append(tools, t)
		}
	}
	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })
	return tools, nil
}
