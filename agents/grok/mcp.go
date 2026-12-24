package grok

import "github.com/roeehrl/hopsesh/sdk/agent"

var _ agent.MCPIntegrator = (*Module)(nil)

// MCP says Grok Build keeps the user's MCP servers under mcpServers in {cursor}/mcp.json,
// the file its "Add to this computer" writes ("Adds it to ~/.cursor/mcp.json"), beside
// the hooks.json hopsesh's hooks are in. It has no command that adds a server.
func (*Module) MCP(h agent.Host, in agent.Install, srv agent.MCPServer) agent.MCPIntegration {
	out := agent.MCPIntegration{Evidence: "Grok Build 3.35 desktop app: MCP settings"}
	root := in.Root(rootCursor)
	if root == "" {
		out.Reason = "Grok Build's settings folder is not known"
		return out
	}
	out.File = &agent.MCPFile{
		Path:    h.Path().Join(root, "mcp.json"),
		Format:  agent.MCPJSON,
		Servers: []string{"mcpServers"},
		Shape:   agent.MCPCommandArgs,
	}
	return out
}
