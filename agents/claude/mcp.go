package claude

import "github.com/roeehrl/hopsesh/sdk/agent"

var _ agent.MCPIntegrator = (*Module)(nil)

// MCP says Claude Code keeps the user's MCP servers under mcpServers in its state file:
// ~/.claude.json for the default folder, <folder>/.claude.json for a folder
// CLAUDE_CONFIG_DIR names, and <folder>/.config.json where that older file is still
// there (Claude Code keeps using it). An entry is what `claude mcp add -s user` writes.
func (m *Module) MCP(h agent.Host, in agent.Install, srv agent.MCPServer) agent.MCPIntegration {
	out := agent.MCPIntegration{
		Evidence: "claude mcp add -s user (Claude Code 2.1)",
		Manual:   append([]string{"claude", "mcp", "add", "-s", "user", srv.Name, "--", srv.Command}, srv.Args...),
	}
	root := in.Root(home)
	if root == "" {
		out.Reason = "Claude Code's folder is not known"
		return out
	}
	pa := h.Path()
	file := pa.Join(root, ".claude.json")
	if in.NativeDefaultRoot != "" && root == in.NativeDefaultRoot {
		file = pa.Join(h.Facts().Home, ".claude.json")
	}
	if legacy := pa.Join(root, ".config.json"); h.FS() != nil {
		if _, err := h.FS().Stat(legacy); err == nil {
			file = legacy
		}
	}
	out.File = &agent.MCPFile{
		Path:    file,
		Format:  agent.MCPJSON,
		Servers: []string{"mcpServers"},
		Shape:   agent.MCPCommandArgs,
		Fields:  map[string]string{"type": "stdio"},
	}
	return out
}
