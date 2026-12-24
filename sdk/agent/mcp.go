package agent

import (
	"errors"
	"fmt"
)

// MCPServer is a stdio MCP server as an agent is told to start it: hopsesh's own
// ("hopsesh", the hopsesh program, "mcp").
type MCPServer struct {
	Name    string   `json:"name"`    // the entry's name in the agent's list of servers
	Command string   `json:"command"` // absolute path of the program
	Args    []string `json:"args"`
}

// MCPIntegrator says where this agent keeps its list of MCP servers for one install (one
// account folder), so the core can add, check and remove the entry for srv there. The
// module only describes the file; the core does every read and write.
type MCPIntegrator interface {
	MCP(h Host, in Install, srv MCPServer) MCPIntegration
}

// MCPIntegration is an agent's list of MCP servers. File is nil when hopsesh does not
// edit the list itself: Reason then says why, and Manual is the agent's own command that
// adds the server, for the person to run.
type MCPIntegration struct {
	File     *MCPFile
	Reason   string
	Manual   []string // argv, the program first
	Evidence string   // how the format was established (a command, a document)
}

// MCPFormat is the syntax of a file that lists MCP servers.
type MCPFormat string

const (
	MCPJSON MCPFormat = "json"
	MCPTOML MCPFormat = "toml"
)

// MCPShape is how an entry spells the program to start.
type MCPShape string

const (
	// MCPCommandArgs: "command" is the program and "args" a list of its arguments.
	MCPCommandArgs MCPShape = "command-args"
	// MCPArgv: "command" is one list, the program first.
	MCPArgv MCPShape = "argv"
)

// MCPFile is a shared settings file of the agent that holds a table of MCP servers by
// name. hopsesh edits only its own entry in it; every other key is the agent's and the
// user's.
type MCPFile struct {
	Path   string // absolute, on the install's machine
	Format MCPFormat
	// Servers is the key path of the table of servers from the top of the file
	// ({"mcpServers"}, {"mcp", "servers"}).
	Servers []string
	Shape   MCPShape
	// Fields are constant string members the agent writes beside the program
	// ("type": "stdio"). They are written with a new entry and expected in a current one.
	Fields map[string]string
}

// Valid reports what is wrong with the description, nil when the core can use it.
func (f *MCPFile) Valid() error {
	switch {
	case f == nil:
		return errors.New("no MCP settings file")
	case f.Path == "":
		return errors.New("the MCP settings file has no path")
	case f.Format != MCPJSON && f.Format != MCPTOML:
		return fmt.Errorf("unknown MCP settings format %q", f.Format)
	case f.Shape != MCPCommandArgs && f.Shape != MCPArgv:
		return fmt.Errorf("unknown MCP entry shape %q", f.Shape)
	case len(f.Servers) == 0:
		return errors.New("the MCP settings file names no table of servers")
	}
	for _, k := range f.Servers {
		if k == "" {
			return errors.New("the table of MCP servers has an empty key")
		}
	}
	for k := range f.Fields {
		if k == "" || k == "command" || k == "args" {
			return fmt.Errorf("MCP entry field %q is not a constant field", k)
		}
	}
	return nil
}
