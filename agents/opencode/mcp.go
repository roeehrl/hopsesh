package opencode

import "github.com/roeehrl/hopsesh/sdk/agent"

var _ agent.MCPIntegrator = (*Module)(nil)

// MCP says OpenCode keeps MCP servers under mcp.servers in {config}/opencode.json (or
// opencode.jsonc), a file that may hold provider keys: hopsesh never opens it (Secrets),
// so the server is added with OpenCode's own command, which the person runs.
func (m *Module) MCP(h agent.Host, in agent.Install, srv agent.MCPServer) agent.MCPIntegration {
	return agent.MCPIntegration{
		Reason:   "OpenCode's config file may hold provider keys, so hopsesh does not edit it",
		Manual:   append([]string{"opencode", "mcp", "add", "--global", srv.Name, "--", srv.Command}, srv.Args...),
		Evidence: "opencode mcp add --global (OpenCode 2.5)",
	}
}
