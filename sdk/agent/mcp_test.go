package agent

import "testing"

func TestMCPFileValid(t *testing.T) {
	ok := MCPFile{Path: "/h/.claude.json", Format: MCPJSON, Servers: []string{"mcpServers"}, Shape: MCPCommandArgs, Fields: map[string]string{"type": "stdio"}}
	if err := ok.Valid(); err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func(*MCPFile){
		"no path":        func(f *MCPFile) { f.Path = "" },
		"unknown format": func(f *MCPFile) { f.Format = "yaml" },
		"unknown shape":  func(f *MCPFile) { f.Shape = "" },
		"no table":       func(f *MCPFile) { f.Servers = nil },
		"empty key":      func(f *MCPFile) { f.Servers = []string{"mcp", ""} },
		"program field":  func(f *MCPFile) { f.Fields = map[string]string{"command": "x"} },
	} {
		f := ok
		edit(&f)
		if f.Valid() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if (*MCPFile)(nil).Valid() == nil {
		t.Error("nil accepted")
	}
}
