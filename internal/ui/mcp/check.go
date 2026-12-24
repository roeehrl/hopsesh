package mcp

import (
	"fmt"
	"sort"
	"strings"

	"github.com/spf13/cobra"
)

// Check compares the command line with the policy table and returns what is out of step:
// a command without a policy, a policy for a command that is gone, an excluded flag no
// command has, a policy that cannot be served. The command line's tests run it, so a new
// command or flag cannot ship without its tool, action or parameter (or a reasoned
// exclusion here).
func Check(root *cobra.Command) []string {
	var out []string
	cmds := Commands(root)
	flags := map[string]bool{}
	for key, fs := range cmds {
		p, ok := policies[key]
		name := strings.TrimSpace("hopsesh " + key)
		if !ok {
			out = append(out, fmt.Sprintf("%s has no MCP policy: add it to policies in internal/ui/mcp/policy.go (read, write, a terminal window, or not served with why)", name))
			continue
		}
		has := map[string]bool{}
		for _, f := range fs {
			flags[f], has[f] = true, true
		}
		switch {
		case p.Kind == nil && p.Why == "":
			out = append(out, name+" is not served and its policy does not say why")
		case p.Kind != nil && p.Why != "":
			out = append(out, name+" is served and its policy says why it is not")
		}
		if p.Asks != nil && (!has["yes"] || has["dry-run"]) {
			out = append(out, name+": Asks is for a command with --yes and no --dry-run")
		}
		if p.NoJSON != nil && !has["json"] {
			out = append(out, name+": NoJSON is for a command with --json")
		}
		if _, known := readsWithYes[key]; p.Kind != nil && !p.Mutates && !known && (has["yes"] || has["dry-run"]) {
			out = append(out, name+" has --yes or --dry-run and its policy says it only reads")
		}
	}
	for key := range policies {
		if _, ok := cmds[key]; !ok {
			out = append(out, fmt.Sprintf("the MCP policy %q is for a command the command line does not have: remove it from internal/ui/mcp/policy.go", key))
		}
	}
	for f, why := range excludedFlags {
		if !flags[f] {
			out = append(out, fmt.Sprintf("the excluded flag --%s is on no command: remove it from excludedFlags", f))
		}
		if why == "" {
			out = append(out, fmt.Sprintf("the excluded flag --%s does not say why", f))
		}
	}
	tools, err := Tools(root)
	if err != nil {
		return append(out, err.Error())
	}
	// Every served command is an action of a tool, under a name of its own, and every flag
	// it has is a parameter or excluded.
	served := map[string]bool{}
	for _, t := range tools {
		names := map[string]bool{}
		for _, a := range t.Actions {
			served[a.Key()] = true
			if names[a.Name] {
				out = append(out, fmt.Sprintf("%s has two actions named %q", t.Name, a.Name))
			}
			names[a.Name] = true
			params := map[string]string{"action": "", "args": "", "yes": ""}
			for _, f := range a.Flags {
				if other, ok := params[f.Param]; ok {
					out = append(out, fmt.Sprintf("hopsesh %s: the parameter %s is both --%s and %s", a.Key(), f.Param, f.Name, nonEmpty(other, "the tool's own")))
				}
				params[f.Param] = "--" + f.Name
			}
			for _, f := range cmds[a.Key()] {
				if _, ok := excludedFlags[f]; !ok && params[ParamName(f)] != "--"+f {
					out = append(out, fmt.Sprintf("hopsesh %s --%s is not a parameter of %s", a.Key(), f, t.Name))
				}
			}
		}
		// One parameter of a tool is one type, whichever action has it.
		types := map[string]string{}
		for _, a := range t.Actions {
			for _, f := range a.Flags {
				if was, ok := types[f.Param]; ok && was != schemaType(f.Type) {
					out = append(out, fmt.Sprintf("%s: the parameter %s is a %s in one action and a %s in another", t.Name, f.Param, was, schemaType(f.Type)))
				}
				types[f.Param] = schemaType(f.Type)
			}
		}
	}
	for key := range cmds {
		if p, ok := policies[key]; ok && p.Kind != nil && !served[key] {
			out = append(out, "hopsesh "+key+" is served by no tool")
		}
	}
	sort.Strings(out)
	return out
}

// readsWithYes are commands that have --yes or --dry-run and still only read, with why.
var readsWithYes = map[string]string{
	"plan": "it is pull --dry-run with pull's flags: it turns --yes and --run off itself",
}

func nonEmpty(s, or string) string {
	if s == "" {
		return or
	}
	return s
}

// Describe is the tools as text, one line per tool, action and parameter, for the golden
// file the command line's tests keep (a changed tool is a reviewed change).
func Describe(tools []Tool) string {
	var b strings.Builder
	for _, t := range tools {
		kind := "reads"
		if t.Mutates() {
			kind = "changes"
		}
		fmt.Fprintf(&b, "%s (%s)\n", t.Name, kind)
		for _, a := range t.Actions {
			var params []string
			for _, f := range a.Flags {
				params = append(params, f.Param+":"+schemaType(f.Type))
			}
			kind := "reads"
			switch {
			case a.Policy.Terminal:
				kind = "terminal"
			case a.Policy.Mutates:
				kind = "changes"
			}
			fmt.Fprintf(&b, "  %s = %s [%s] %s\n", nonEmpty(a.Name, "-"), a.usage(), kind, strings.Join(params, " "))
		}
	}
	return b.String()
}
