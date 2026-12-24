package codex

import "github.com/roeehrl/hopsesh/sdk/agent"

var _ agent.MCPIntegrator = (*Module)(nil)

// MCP says Codex keeps MCP servers as [mcp_servers.<name>] tables in $CODEX_HOME/config.toml
// (the CLI and the desktop app read the same file). An entry is what `codex mcp add`
// writes; Codex adds its own tables under it for per-tool settings, which stay.
func (m *Module) MCP(h agent.Host, in agent.Install, srv agent.MCPServer) agent.MCPIntegration {
	out := agent.MCPIntegration{
		Evidence: "codex mcp add (Codex 0.179)",
		Manual:   append([]string{"codex", "mcp", "add", srv.Name, "--", srv.Command}, srv.Args...),
	}
	root := in.Root(home)
	if root == "" {
		out.Reason = "Codex's folder is not known"
		return out
	}
	out.File = &agent.MCPFile{
		Path:    h.Path().Join(root, "config.toml"),
		Format:  agent.MCPTOML,
		Servers: []string{"mcp_servers"},
		Shape:   agent.MCPCommandArgs,
	}
	return out
}
