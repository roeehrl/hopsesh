package cli

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/core/integrate"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// hopsesh mcp install, remove and status: hopsesh's MCP server in each agent's list of
// MCP servers, as hopsesh skill does for the skill. Agents whose list is in a settings
// file hopsesh may edit get the entry written there; an agent that keeps its list in a
// file of secrets (OpenCode, Antigravity) is asked to add it itself, with its own
// command, which hopsesh runs.

// mcpReport is what the three commands print with --json.
type mcpReport struct {
	// State is the worst state among the agents hopsesh edits: absent, current, stale,
	// foreign or broken.
	State  string        `json:"state"`
	Copies []app.MCPCopy `json:"copies"`
	Error  string        `json:"error,omitempty"`
}

func mcpOptions(cmd *cobra.Command) (app.MCPOptions, error) {
	o := app.MCPOptions{}
	if f := cmd.Flags().Lookup("force"); f != nil {
		o.Force, _ = cmd.Flags().GetBool("force")
	}
	name, _ := cmd.Flags().GetString("agent")
	o.Agent = agent.ID(agentArg(name))
	o.Profile, _ = cmd.Flags().GetString("profile")
	if o.Profile != "" && o.Agent == "" {
		return o, errors.New("--profile needs --agent")
	}
	return o, nil
}

func addMCPTargetFlags(cmd *cobra.Command) {
	cmd.Flags().String("agent", "", "only this agent (claude, codex, opencode, antigravity, grok)")
	cmd.Flags().String("profile", "", "only this account folder of --agent (its profile id, from hopsesh accounts list)")
	cmd.Flags().Bool("json", false, "output JSON")
}

func addMCPInstallCommands(cmd *cobra.Command) {
	status := &cobra.Command{
		Use:   "status",
		Short: "Show whether hopsesh's MCP server is in each agent's MCP settings",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := newRun(cmd)
			if err != nil {
				return err
			}
			defer r.app.Catalog.Close()
			o, err := mcpOptions(cmd)
			if err != nil {
				return err
			}
			copies := r.app.MCPStatus(cmd.Context(), o)
			if r.jsonOut {
				return r.emitJSON(mcpReport{State: app.MCPState(copies), Copies: copies})
			}
			r.printMCP(copies, "")
			return nil
		},
	}
	addMCPTargetFlags(status)

	install := &cobra.Command{
		Use:     "install",
		Aliases: []string{"update"},
		Short:   "Add hopsesh's MCP server to every agent's MCP settings, or update it",
		Long: `Adds an MCP server named hopsesh, which starts "hopsesh mcp", to each installed agent
(and each account folder): Claude Code, Codex and Grok Build in their settings file, where
only that one entry is written and everything else stays byte for byte (a backup is kept
beside the file); OpenCode and Antigravity through their own "mcp add" command, because
their settings file may hold keys hopsesh never reads.

An entry named hopsesh that starts something else is left alone unless you pass --force.
Start a new session in the agent afterwards: agents read their MCP servers at start.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := newRun(cmd)
			if err != nil {
				return err
			}
			defer r.app.Catalog.Close()
			o, err := mcpOptions(cmd)
			if err != nil {
				return err
			}
			copies, err := r.app.MCPInstall(cmd.Context(), o)
			if err == nil || len(copies) > 0 {
				err = errors.Join(err, r.runOwnCommands(cmd.Context(), copies))
			}
			if r.jsonOut {
				rep := mcpReport{State: app.MCPState(copies), Copies: copies}
				if err != nil {
					rep.Error = err.Error()
				}
				_ = r.emitJSON(rep)
				return err
			}
			r.printMCP(copies, "install")
			switch {
			case errors.Is(err, integrate.ErrMCPForeign):
				return fmt.Errorf("%w; replace it with: hopsesh mcp install --force (the settings file is kept as a backup)", err)
			case err != nil:
				return err
			}
			r.printf("Start a new session in your agent to use it: agents read their MCP servers at start.\n")
			return nil
		},
	}
	addMCPTargetFlags(install)
	install.Flags().Bool("force", false, "replace an entry named hopsesh that starts something else (the file is kept as a backup)")

	remove := &cobra.Command{
		Use:   "remove",
		Short: "Take hopsesh's MCP server out of every agent's MCP settings",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := newRun(cmd)
			if err != nil {
				return err
			}
			defer r.app.Catalog.Close()
			o, err := mcpOptions(cmd)
			if err != nil {
				return err
			}
			copies, err := r.app.MCPRemove(cmd.Context(), o)
			if r.jsonOut {
				rep := mcpReport{State: app.MCPState(copies), Copies: copies}
				if err != nil {
					rep.Error = err.Error()
				}
				_ = r.emitJSON(rep)
				return err
			}
			r.printMCP(copies, "remove")
			return err
		},
	}
	addMCPTargetFlags(remove)
	remove.Flags().Bool("force", false, "remove an entry named hopsesh even if it starts something else")
	cmd.AddCommand(status, install, remove)
}

// ownCommandWait bounds an agent's own "mcp add".
const ownCommandWait = 45 * time.Second

// runOwnCommands adds the server to the agents hopsesh does not edit, by running each
// agent's own command (copy.Manual) when the agent's program is on the PATH. The copy
// then says what happened; one that could not be run keeps its command for the person.
func (r *run) runOwnCommands(ctx context.Context, copies []app.MCPCopy) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var errs []error
	for i := range copies {
		c := &copies[i]
		if c.State != integrate.Unmanaged || len(c.Manual) == 0 {
			continue
		}
		if c.Profile != "" {
			continue // the agent's command writes its default folder; an account folder is the person's to add
		}
		prog, err := exec.LookPath(c.Manual[0])
		if err != nil {
			c.Error = c.Manual[0] + " is not on the PATH"
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, ownCommandWait)
		command := exec.CommandContext(cctx, prog, c.Manual[1:]...)
		command.Stdin = nil
		out, err := command.CombinedOutput()
		cancel()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if r := []rune(msg); len(r) > 300 {
				msg = string(r[:300]) + "…"
			}
			c.Error = strings.TrimSpace(fmt.Sprintf("%s failed: %v %s", c.Manual[0], err, msg))
			errs = append(errs, fmt.Errorf("%s: %s", c.Agent, c.Error))
			continue
		}
		c.Detail, c.Changed = "added with "+c.Manual[0]+"'s own command", true
	}
	return errors.Join(errs...)
}

func (r *run) printMCP(copies []app.MCPCopy, did string) {
	if len(copies) == 0 {
		r.printf("No supported agent is installed on this machine.\n")
		return
	}
	switch state := app.MCPState(copies); {
	case did == "remove":
		r.printf("hopsesh's MCP server:\n")
	case state == integrate.Current:
		r.printf("hopsesh's MCP server is in your agents' MCP settings.\n")
	case state == integrate.Absent:
		r.printf("hopsesh's MCP server is not installed. Add it with: hopsesh mcp install\n")
	case state == integrate.Stale:
		r.printf("hopsesh's MCP server points at another hopsesh. Update it with: hopsesh mcp install\n")
	default:
		r.printf("hopsesh's MCP server needs attention:\n")
	}
	for _, c := range copies {
		state, where := c.State, c.Path
		switch {
		case c.State == integrate.Unmanaged && c.Changed:
			state, where = "added", c.Detail
		case c.State == integrate.Unmanaged:
			state, where = "yours", "run: "+strings.Join(c.Manual, " ")
			if did == "remove" {
				where = "remove it with " + firstOr(c.Manual, "the agent") + "'s own mcp command"
			}
		case did == "remove" && c.Changed:
			state = "removed"
		}
		r.printf("  %-9s %s: %s\n", state, c.Agent, where)
		switch {
		case c.Error != "":
			r.printf("            ! %s\n", c.Error)
		case c.State == integrate.Broken && c.Detail != "":
			r.printf("            ! %s\n", c.Detail)
		case c.State == integrate.Foreign || c.State == integrate.Stale:
			r.printf("            it starts: %s\n", strings.TrimSpace(c.Command+" "+strings.Join(c.Args, " ")))
		case c.State == integrate.Unmanaged && !c.Changed && c.Reason != "":
			r.printf("            %s\n", c.Reason)
		}
	}
}

func firstOr(s []string, or string) string {
	if len(s) == 0 {
		return or
	}
	return s[0]
}
