package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/audit"
	"github.com/roeehrl/hopsesh/internal/core/integrate"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// MCPServerName is the name hopsesh's MCP server has in every agent's list of servers.
const MCPServerName = integrate.SkillName

// MCPServerArgs are the arguments that make the hopsesh program serve MCP over stdio.
var MCPServerArgs = []string{"mcp"}

// MCPCopy is hopsesh's MCP server in one agent folder's list of MCP servers.
type MCPCopy struct {
	Agent string `json:"agent"` // as people read it: "Claude Code (Work)"
	// AgentID and Profile name the agent folder (Profile "" the default one).
	AgentID agent.ID `json:"agentId"`
	Profile string   `json:"profile,omitempty"`
	Path    string   `json:"path,omitempty"` // the settings file ("" when unmanaged)
	// State is absent, current, stale, foreign or broken (integrate), or unmanaged: a list
	// hopsesh does not edit, with Reason and the agent's own command (Manual) to run.
	State   string   `json:"state"`
	Command string   `json:"command,omitempty"` // what the entry starts now
	Args    []string `json:"args,omitempty"`
	Detail  string   `json:"detail,omitempty"`
	Reason  string   `json:"reason,omitempty"`
	Manual  []string `json:"manual,omitempty"`
	Changed bool     `json:"changed,omitempty"` // this call wrote the file
	Error   string   `json:"error,omitempty"`   // why this call left it as it is
}

// MCPOptions say which copies an MCP call is about and how.
type MCPOptions struct {
	// Bin is the hopsesh program the entry starts ("" for this machine's own:
	// CLIExecutable).
	Bin string
	// Force replaces (or removes) an entry called hopsesh that does not start hopsesh.
	Force bool
	// Agent and Profile narrow the call to one agent, and one of its folders ("" every
	// one; Profile needs Agent).
	Agent   agent.ID
	Profile string
}

type mcpTarget struct {
	copy MCPCopy
	file *agent.MCPFile
}

// agentFolders calls each for every folder of every agent that is used on this machine
// and that want accepts: the default folder, then each added account folder.
func (a *App) agentFolders(ctx context.Context, want func(agent.Module) bool, each func(mod agent.Module, name, profile string, h agent.Host, in agent.Install)) {
	m := a.localMachine(ctx)
	for _, mod := range a.Modules() {
		if !want(mod) {
			continue
		}
		h, err := m.For(ctx, mod.Spec(), agent.Install{}, nil)
		if err != nil {
			continue
		}
		in, err := mod.Detect(ctx, h)
		if err != nil || !in.Present && in.Binary == "" {
			continue // not used on this machine
		}
		each(mod, mod.Spec().Name, "", h, in)
		if mod.Spec().Accounts == nil {
			continue
		}
		installs, err := a.profileInstalls(ctx, m, mod, in, false, true)
		if err != nil {
			continue
		}
		for _, p := range installs {
			if !p.Present || p.Profile == nil || p.Profile.Default {
				continue
			}
			ph, err := m.For(ctx, mod.Spec(), p, nil)
			if err != nil {
				continue
			}
			each(mod, mod.Spec().Name+" ("+p.Profile.Name+")", p.ProfileID(), ph, p)
		}
	}
}

func (o MCPOptions) server() (agent.MCPServer, error) {
	srv := agent.MCPServer{Name: MCPServerName, Command: o.Bin, Args: append([]string{}, MCPServerArgs...)}
	if srv.Command != "" {
		return srv, nil
	}
	bin, err := CLIExecutable()
	if err != nil {
		return srv, errors.New("install the hopsesh command before adding its MCP server to agents")
	}
	srv.Command = bin
	return srv, nil
}

// mcpTargets are the lists of MCP servers of the agents installed here, one per settings
// file (two folders that share a file are one copy).
func (a *App) mcpTargets(ctx context.Context, o MCPOptions, srv agent.MCPServer) []mcpTarget {
	var out []mcpTarget
	seen := map[string]bool{}
	a.agentFolders(ctx, func(mod agent.Module) bool {
		_, ok := mod.(agent.MCPIntegrator)
		return ok && (o.Agent == "" || mod.Spec().ID == o.Agent)
	}, func(mod agent.Module, name, profile string, h agent.Host, in agent.Install) {
		if o.Agent != "" && o.Profile != "" && profile != o.Profile {
			return
		}
		ig := mod.(agent.MCPIntegrator).MCP(h, in, srv)
		t := mcpTarget{copy: MCPCopy{Agent: name, AgentID: mod.Spec().ID, Profile: profile, State: integrate.Unmanaged, Reason: ig.Reason, Manual: ig.Manual}}
		if ig.File != nil {
			if seen[ig.File.Path] {
				return
			}
			seen[ig.File.Path] = true
			t.file, t.copy.Path, t.copy.Manual = ig.File, ig.File.Path, nil
		}
		out = append(out, t)
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].copy.Agent < out[j].copy.Agent })
	return out
}

func (c *MCPCopy) status(st integrate.MCPStatus) {
	c.State, c.Command, c.Args, c.Detail = st.State, st.Command, st.Args, st.Detail
}

// MCPStatus reports hopsesh's MCP server in every installed agent, and every account
// folder, on this machine. Nothing is written.
func (a *App) MCPStatus(ctx context.Context, o MCPOptions) []MCPCopy {
	// Without a hopsesh program to compare with, an entry that starts hopsesh is stale.
	srv, _ := o.server()
	var out []MCPCopy
	for _, t := range a.mcpTargets(ctx, o, srv) {
		if t.file != nil {
			t.copy.status(integrate.CheckMCP(t.file, srv))
		}
		out = append(out, t.copy)
	}
	return out
}

// MCPState is the worst state among the copies hopsesh manages ("absent" when there is
// none), as the skill's report has it.
func MCPState(copies []MCPCopy) string {
	state, any := integrate.Current, false
	for _, c := range copies {
		if c.State == integrate.Unmanaged {
			continue
		}
		any = true
		if severity[c.State] > severity[state] {
			state = c.State
		}
	}
	if !any {
		return integrate.Absent
	}
	return state
}

// MCPInstall adds hopsesh's MCP server to every installed agent's list of servers, or
// updates the entry that is there. Each copy is on its own: an entry of that name that
// does not start hopsesh (without Force) or a settings file that does not parse is left
// as it is and named in the error, and the others are still installed.
func (a *App) MCPInstall(ctx context.Context, o MCPOptions) ([]MCPCopy, error) {
	return a.mcpApply(ctx, o, "mcp.install", integrate.InstallMCP)
}

// MCPRemove takes hopsesh's MCP server out of every installed agent's list of servers,
// leaving every other server as it is.
func (a *App) MCPRemove(ctx context.Context, o MCPOptions) ([]MCPCopy, error) {
	return a.mcpApply(ctx, o, "mcp.remove", integrate.RemoveMCP)
}

func (a *App) mcpApply(ctx context.Context, o MCPOptions, action string, apply func(*agent.MCPFile, agent.MCPServer, bool) (integrate.MCPStatus, bool, error)) ([]MCPCopy, error) {
	srv, err := o.server()
	if err != nil && action == "mcp.install" {
		return a.MCPStatus(ctx, o), err
	}
	targets := a.mcpTargets(ctx, o, srv)
	if len(targets) == 0 {
		return nil, errors.New("no supported agent is installed on this machine")
	}
	var out []MCPCopy
	var errs []error
	changed := 0
	for _, t := range targets {
		if t.file != nil {
			st, did, err := apply(t.file, srv, o.Force)
			t.copy.status(st)
			t.copy.Changed = did
			if did {
				changed++
			}
			if err != nil {
				t.copy.Error = err.Error()
				errs = append(errs, fmt.Errorf("%s: %w", t.copy.Agent, err))
			}
		}
		out = append(out, t.copy)
	}
	a.Audit.Write(audit.Entry{Action: action, Detail: map[string]any{"copies": len(out), "changed": changed, "force": o.Force, "ok": len(errs) == 0}})
	return out, errors.Join(errs...)
}

// ownCommandWait bounds an agent's own "mcp add".
const ownCommandWait = 45 * time.Second

// MCPAddWithOwnCommands adds the server to the agents hopsesh does not edit, by running
// each agent's own command (MCPCopy.Manual) when the agent's program is on the PATH. The
// copy then says what happened; one that could not be run keeps its command for the
// person. An account folder is left to the person: the agent's command writes its default
// folder.
func (a *App) MCPAddWithOwnCommands(ctx context.Context, copies []MCPCopy) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var errs []error
	ran := 0
	for i := range copies {
		c := &copies[i]
		if c.State != integrate.Unmanaged || len(c.Manual) == 0 || c.Profile != "" {
			continue
		}
		prog, err := exec.LookPath(c.Manual[0])
		if err != nil {
			c.Error = c.Manual[0] + " is not on the PATH"
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, ownCommandWait)
		out, err := exec.CommandContext(cctx, prog, c.Manual[1:]...).CombinedOutput()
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
		ran++
		c.Detail, c.Changed = "added with "+c.Manual[0]+"'s own command", true
	}
	if ran > 0 || len(errs) > 0 {
		a.Audit.Write(audit.Entry{Action: "mcp.install.own", Detail: map[string]any{"added": ran, "ok": len(errs) == 0}})
	}
	return errors.Join(errs...)
}
