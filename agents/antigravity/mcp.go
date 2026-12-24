package antigravity

import "github.com/roeehrl/hopsesh/sdk/agent"

var _ agent.MCPIntegrator = (*Module)(nil)

// MCP says Antigravity keeps MCP servers under mcpServers in {gemini}/config/mcp_config.json,
// a file that holds the other servers' tokens: hopsesh never opens it (Secrets), so the
// server is added with agy's own command, which the person runs.
func (m *Module) MCP(h agent.Host, in agent.Install, srv agent.MCPServer) agent.MCPIntegration {
	return agent.MCPIntegration{
		Reason:   "Antigravity's MCP settings hold other servers' tokens, so hopsesh does not edit them",
		Manual:   append([]string{"agy", "mcp", "add", srv.Name, srv.Command}, srv.Args...),
		Evidence: "agy mcp add (Antigravity CLI 1.5)",
	}
}
