package integrate

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

const mcpBin = "/opt/hopsesh/bin/hopsesh"

var mcpWant = agent.MCPServer{Name: "hopsesh", Command: mcpBin, Args: []string{"mcp"}}

// The formats the agents use: Claude Code, Grok Build, Codex, and a list of servers
// nested one level down with the program as one list.
var mcpFormats = map[string]agent.MCPFile{
	"claude": {Format: agent.MCPJSON, Servers: []string{"mcpServers"}, Shape: agent.MCPCommandArgs, Fields: map[string]string{"type": "stdio"}},
	"cursor": {Format: agent.MCPJSON, Servers: []string{"mcpServers"}, Shape: agent.MCPCommandArgs},
	"nested": {Format: agent.MCPJSON, Servers: []string{"mcp", "servers"}, Shape: agent.MCPArgv, Fields: map[string]string{"type": "local"}},
	"codex":  {Format: agent.MCPTOML, Servers: []string{"mcp_servers"}, Shape: agent.MCPCommandArgs},
}

func mcpFile(t *testing.T, format, content string) *agent.MCPFile {
	t.Helper()
	f := mcpFormats[format]
	f.Path = filepath.Join(t.TempDir(), "settings")
	if content != "<none>" {
		if err := os.WriteFile(f.Path, []byte(content), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	return &f
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMCPState(t *testing.T) {
	for _, tc := range []struct {
		name, format, doc, state string
	}{
		{"no file", "claude", "<none>", Absent},
		{"empty file", "claude", "", Absent},
		{"no table", "claude", `{"numStartups": 3}`, Absent},
		{"others only", "claude", `{"mcpServers": {"other": {"type": "http", "url": "https://x"}}}`, Absent},
		{"current", "claude", `{"mcpServers": {"hopsesh": {"type": "stdio", "command": "/opt/hopsesh/bin/hopsesh", "args": ["mcp"], "env": {}}}}`, Current},
		{"another program path", "claude", `{"mcpServers": {"hopsesh": {"type": "stdio", "command": "/old/hopsesh", "args": ["mcp"]}}}`, Stale},
		{"bare command", "claude", `{"mcpServers": {"hopsesh": {"type": "stdio", "command": "hopsesh", "args": ["mcp"]}}}`, Stale},
		{"windows program", "claude", `{"mcpServers": {"hopsesh": {"type": "stdio", "command": "C:\\Tools\\Hopsesh.exe", "args": ["mcp"]}}}`, Stale},
		{"other args", "claude", `{"mcpServers": {"hopsesh": {"type": "stdio", "command": "/opt/hopsesh/bin/hopsesh", "args": ["mcp", "--x"]}}}`, Stale},
		{"no args", "claude", `{"mcpServers": {"hopsesh": {"type": "stdio", "command": "/opt/hopsesh/bin/hopsesh"}}}`, Stale},
		{"other constant field", "claude", `{"mcpServers": {"hopsesh": {"command": "/opt/hopsesh/bin/hopsesh", "args": ["mcp"]}}}`, Stale},
		{"another program", "claude", `{"mcpServers": {"hopsesh": {"type": "stdio", "command": "node", "args": ["hopsesh.js"]}}}`, Foreign},
		{"a remote server", "claude", `{"mcpServers": {"hopsesh": {"type": "http", "url": "https://hopsesh.example/mcp"}}}`, Foreign},
		{"not an entry", "claude", `{"mcpServers": {"hopsesh": "x"}}`, Foreign},
		{"args not strings", "claude", `{"mcpServers": {"hopsesh": {"command": "/opt/hopsesh/bin/hopsesh", "args": [1]}}}`, Foreign},
		{"not JSON", "claude", `{"mcpServers": {`, Broken},
		{"JSON with comments", "claude", "{\n  // mine\n  \"a\": 1\n}", Broken},
		{"not an object", "claude", `[1]`, Broken},
		{"table is a list", "claude", `{"mcpServers": []}`, Broken},
		{"null table", "claude", `{"mcpServers": null}`, Absent},

		{"argv current", "nested", `{"mcp": {"servers": {"hopsesh": {"type": "local", "command": ["/opt/hopsesh/bin/hopsesh", "mcp"]}}}}`, Current},
		{"argv stale", "nested", `{"mcp": {"servers": {"hopsesh": {"type": "local", "command": ["/old/hopsesh", "mcp"]}}}}`, Stale},
		{"argv foreign", "nested", `{"mcp": {"servers": {"hopsesh": {"type": "local", "command": "hopsesh mcp"}}}}`, Foreign},
		{"argv parent not a table", "nested", `{"mcp": 4}`, Broken},

		{"toml no file", "codex", "<none>", Absent},
		{"toml others only", "codex", "model = \"x\"\n\n[mcp_servers.other]\nurl = \"https://x\"\n", Absent},
		{"toml current", "codex", "[mcp_servers.hopsesh]\ncommand = \"/opt/hopsesh/bin/hopsesh\"\nargs = [\"mcp\"]\n", Current},
		{"toml current inline", "codex", "mcp_servers = { hopsesh = { command = \"/opt/hopsesh/bin/hopsesh\", args = [\"mcp\"] } }\n", Current},
		{"toml stale", "codex", "[mcp_servers.hopsesh]\ncommand = '/old/hopsesh'\nargs = [\"mcp\"]\n", Stale},
		{"toml foreign", "codex", "[mcp_servers.hopsesh]\nurl = \"https://x\"\n", Foreign},
		{"toml broken", "codex", "[mcp_servers.hopsesh\ncommand = 1\n", Broken},
		{"toml table is a value", "codex", "mcp_servers = 3\n", Broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := mcpFile(t, tc.format, tc.doc)
			st := CheckMCP(f, mcpWant)
			if st.State != tc.state {
				t.Fatalf("state %s (%s), want %s", st.State, st.Detail, tc.state)
			}
			if (st.State == Broken) != (st.Detail != "") {
				t.Fatalf("detail %q for %s", st.Detail, st.State)
			}
			if tc.doc != "<none>" && read(t, f.Path) != tc.doc {
				t.Fatal("a check wrote the file")
			}
		})
	}
}

func TestMCPInstall(t *testing.T) {
	for _, tc := range []struct {
		name, format, doc string
		force             bool
		want              string // the whole file after
	}{
		{"json: no file", "claude", "<none>", false,
			"{\n  \"mcpServers\": {\n    \"hopsesh\": {\n      \"type\": \"stdio\",\n      \"command\": \"/opt/hopsesh/bin/hopsesh\",\n      \"args\": [\n        \"mcp\"\n      ]\n    }\n  }\n}\n"},
		{"json: empty file", "cursor", "", false,
			"{\n  \"mcpServers\": {\n    \"hopsesh\": {\n      \"command\": \"/opt/hopsesh/bin/hopsesh\",\n      \"args\": [\n        \"mcp\"\n      ]\n    }\n  }\n}\n"},
		{"json: beside other servers, layout kept", "claude",
			"{\n    \"numStartups\": 12345678901234567890,\n    \"b\": 1.50,\n    \"mcpServers\": {\n        \"other\": {\"type\": \"http\", \"url\": \"https://x/?a=1&b=<2>\"}\n    },\n    \"z\": [1,2 ,3]\n}\n", false,
			"{\n    \"numStartups\": 12345678901234567890,\n    \"b\": 1.50,\n    \"mcpServers\": {\n        \"other\": {\"type\": \"http\", \"url\": \"https://x/?a=1&b=<2>\"},\n        \"hopsesh\": {\n            \"type\": \"stdio\",\n            \"command\": \"/opt/hopsesh/bin/hopsesh\",\n            \"args\": [\n                \"mcp\"\n            ]\n        }\n    },\n    \"z\": [1,2 ,3]\n}\n"},
		{"json: empty table", "claude", "{\n  \"a\": 1,\n  \"mcpServers\": {}\n}\n", false,
			"{\n  \"a\": 1,\n  \"mcpServers\": {\n    \"hopsesh\": {\n      \"type\": \"stdio\",\n      \"command\": \"/opt/hopsesh/bin/hopsesh\",\n      \"args\": [\n        \"mcp\"\n      ]\n    }\n  }\n}\n"},
		{"json: one line", "claude", `{"a":1,"mcpServers":{"o":{"url":"u"}}}`, false,
			`{"a":1,"mcpServers":{"o":{"url":"u"},"hopsesh":{"type":"stdio","command":"/opt/hopsesh/bin/hopsesh","args":["mcp"]}}}`},
		{"json: windows line ends", "cursor", "{\r\n  \"a\": 1\r\n}\r\n", false,
			"{\r\n  \"a\": 1,\r\n  \"mcpServers\": {\r\n    \"hopsesh\": {\r\n      \"command\": \"/opt/hopsesh/bin/hopsesh\",\r\n      \"args\": [\r\n        \"mcp\"\r\n      ]\r\n    }\r\n  }\r\n}\r\n"},
		{"json: stale keeps what was added to the entry", "claude",
			"{\n  \"mcpServers\": {\n    \"hopsesh\": {\n      \"type\": \"stdio\",\n      \"command\": \"/old/hopsesh\",\n      \"args\": [\"mcp\", \"--old\"],\n      \"env\": {\"HOPSESH_MACHINE\": \"studio\"}\n    },\n    \"other\": {\"url\": \"u\"}\n  }\n}\n", false,
			"{\n  \"mcpServers\": {\n    \"hopsesh\": {\n      \"type\": \"stdio\",\n      \"command\": \"/opt/hopsesh/bin/hopsesh\",\n      \"args\": [\n        \"mcp\"\n      ],\n      \"env\": {\"HOPSESH_MACHINE\": \"studio\"}\n    },\n    \"other\": {\"url\": \"u\"}\n  }\n}\n"},
		{"json: stale without the constant field", "claude",
			"{\n  \"mcpServers\": {\n    \"hopsesh\": {\n      \"command\": \"hopsesh\"\n    }\n  }\n}\n", false,
			"{\n  \"mcpServers\": {\n    \"hopsesh\": {\n      \"command\": \"/opt/hopsesh/bin/hopsesh\",\n      \"type\": \"stdio\",\n      \"args\": [\n        \"mcp\"\n      ]\n    }\n  }\n}\n"},
		{"json: foreign replaced with force", "claude",
			"{\n  \"mcpServers\": {\n    \"hopsesh\": {\"type\": \"http\", \"url\": \"https://x\"},\n    \"other\": {\"url\": \"u\"}\n  }\n}\n", true,
			"{\n  \"mcpServers\": {\n    \"hopsesh\": {\n      \"type\": \"stdio\",\n      \"command\": \"/opt/hopsesh/bin/hopsesh\",\n      \"args\": [\n        \"mcp\"\n      ]\n    },\n    \"other\": {\"url\": \"u\"}\n  }\n}\n"},
		{"json: nested table and program list", "nested", "{\n  \"theme\": \"x\"\n}\n", false,
			"{\n  \"theme\": \"x\",\n  \"mcp\": {\n    \"servers\": {\n      \"hopsesh\": {\n        \"type\": \"local\",\n        \"command\": [\n          \"/opt/hopsesh/bin/hopsesh\",\n          \"mcp\"\n        ]\n      }\n    }\n  }\n}\n"},
		{"json: nested stale", "nested", `{"mcp":{"servers":{"hopsesh":{"type":"local","command":["/old/hopsesh","mcp"],"enabled":true}}}}`, false,
			`{"mcp":{"servers":{"hopsesh":{"type":"local","command":["/opt/hopsesh/bin/hopsesh","mcp"],"enabled":true}}}}`},

		{"toml: no file", "codex", "<none>", false,
			"[mcp_servers.hopsesh]\ncommand = \"/opt/hopsesh/bin/hopsesh\"\nargs = [\"mcp\"]\n"},
		{"toml: beside other settings, comments kept", "codex",
			"# mine\nmodel = \"gpt\"   # keep\n\n[mcp_servers.other]\ncommand = \"x\"\nargs = []\n\n[desktop]\nmode = \"STEPS\"\n", false,
			"# mine\nmodel = \"gpt\"   # keep\n\n[mcp_servers.other]\ncommand = \"x\"\nargs = []\n\n[desktop]\nmode = \"STEPS\"\n\n[mcp_servers.hopsesh]\ncommand = \"/opt/hopsesh/bin/hopsesh\"\nargs = [\"mcp\"]\n"},
		{"toml: no final line end", "codex", "model = \"gpt\"", false,
			"model = \"gpt\"\n\n[mcp_servers.hopsesh]\ncommand = \"/opt/hopsesh/bin/hopsesh\"\nargs = [\"mcp\"]\n"},
		{"toml: stale keeps the entry's other keys and tables", "codex",
			"[mcp_servers.hopsesh]\nargs = [\"mcp\", \"--old\"]\nstartup_timeout_sec = 20\ncommand = '/old/hopsesh'\n\n[mcp_servers.hopsesh.tools.ls]\napproval_mode = \"approve\"\n\n[other]\na = 1\n", false,
			"[mcp_servers.hopsesh]\nargs = [\"mcp\"]\nstartup_timeout_sec = 20\ncommand = \"/opt/hopsesh/bin/hopsesh\"\n\n[mcp_servers.hopsesh.tools.ls]\napproval_mode = \"approve\"\n\n[other]\na = 1\n"},
		{"toml: stale without args", "codex", "[mcp_servers.\"hopsesh\"]\ncommand = \"hopsesh\"\n", false,
			"[mcp_servers.\"hopsesh\"]\nargs = [\"mcp\"]\ncommand = \"/opt/hopsesh/bin/hopsesh\"\n"},
		{"toml: foreign replaced with force", "codex",
			"[mcp_servers.hopsesh]\nurl = \"https://x\"\n\n[mcp_servers.hopsesh.http_headers]\nA = \"b\"\n\n# about other\n[other]\na = 1\n", true,
			"# about other\n[other]\na = 1\n\n[mcp_servers.hopsesh]\ncommand = \"/opt/hopsesh/bin/hopsesh\"\nargs = [\"mcp\"]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := mcpFile(t, tc.format, tc.doc)
			st, changed, err := InstallMCP(f, mcpWant, tc.force)
			if err != nil || !changed || st.State != Current || st.Command != mcpBin {
				t.Fatalf("install: %+v changed=%v err=%v", st, changed, err)
			}
			if got := read(t, f.Path); got != tc.want {
				t.Fatalf("file:\n%s\nwant:\n%s", got, tc.want)
			}
			backup, err := os.ReadFile(f.Path + ".hopsesh-backup")
			if tc.doc == "<none>" {
				if err == nil {
					t.Fatal("a backup of no file")
				}
			} else if string(backup) != tc.doc {
				t.Fatalf("backup %q, %v", backup, err)
			}
			info, _ := os.Stat(f.Path)
			wantMode := os.FileMode(0o640) // the file's own
			if tc.doc == "<none>" {
				wantMode = 0o600
			}
			if runtime.GOOS != "windows" && info.Mode().Perm() != wantMode {
				t.Fatalf("mode %v, want %v", info.Mode().Perm(), wantMode)
			}

			// Again: nothing to do, nothing written.
			before, _ := os.Stat(f.Path)
			st, changed, err = InstallMCP(f, mcpWant, false)
			after, _ := os.Stat(f.Path)
			if err != nil || changed || st.State != Current || !before.ModTime().Equal(after.ModTime()) || read(t, f.Path) != tc.want {
				t.Fatalf("second install: %+v changed=%v err=%v", st, changed, err)
			}
			if left, _ := filepath.Glob(f.Path + ".hopsesh-*.tmp"); len(left) > 0 {
				t.Fatalf("temporary files left: %v", left)
			}
		})
	}
}

func TestMCPInstallLeavesAlone(t *testing.T) {
	for _, tc := range []struct {
		name, format, doc string
		is                error
	}{
		{"json foreign", "claude", `{"mcpServers": {"hopsesh": {"type": "stdio", "command": "node", "args": ["x.js"]}}}`, ErrMCPForeign},
		{"json broken", "claude", `{"mcpServers": {"hopsesh": `, ErrMCPBroken},
		{"json with comments", "nested", "{\n  // provider\n  \"mcp\": {}\n}\n", ErrMCPBroken},
		{"json table is a string", "claude", `{"mcpServers": "x"}`, ErrMCPBroken},
		{"toml foreign", "codex", "[mcp_servers.hopsesh]\ncommand = \"uvx\"\nargs = [\"hopsesh-mcp\"]\n", ErrMCPForeign},
		{"toml broken", "codex", "model = \n[mcp_servers.hopsesh]\n", ErrMCPBroken},
		// Read, but not in a form the line editor changes: left as it is.
		{"toml stale inline table", "codex", "[mcp_servers]\nhopsesh = { command = \"/old/hopsesh\", args = [\"mcp\"] }\n", errTOMLLayout},
		{"toml absent beside an inline table", "codex", "mcp_servers = { other = { url = \"u\" } }\n", errTOMLLayout},
		{"toml absent beside dotted keys", "codex", "mcp_servers.other.url = \"u\"\n", errTOMLLayout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := mcpFile(t, tc.format, tc.doc)
			for _, op := range []func(*agent.MCPFile, agent.MCPServer, bool) (MCPStatus, bool, error){InstallMCP, RemoveMCP} {
				was := CheckMCP(f, mcpWant).State
				st, changed, err := op(f, mcpWant, false)
				if was == Absent && err == nil && !changed {
					continue // nothing to remove
				}
				if err == nil || changed || (tc.is != nil && !errors.Is(err, tc.is)) {
					t.Fatalf("%+v changed=%v err=%v", st, changed, err)
				}
				if read(t, f.Path) != tc.doc {
					t.Fatal("the file was rewritten")
				}
				if _, err := os.Stat(f.Path + ".hopsesh-backup"); err == nil {
					t.Fatal("a backup of a file that did not change")
				}
				if left, _ := filepath.Glob(f.Path + ".hopsesh-*.tmp"); len(left) > 0 {
					t.Fatalf("temporary files left: %v", left)
				}
			}
		})
	}
}

func TestMCPRemove(t *testing.T) {
	for _, tc := range []struct {
		name, format, doc string
		force             bool
		want              string
	}{
		{"json: only server", "claude", "{\n  \"a\": 1,\n  \"mcpServers\": {\n    \"hopsesh\": {\"type\": \"stdio\", \"command\": \"/opt/hopsesh/bin/hopsesh\", \"args\": [\"mcp\"]}\n  }\n}\n", false,
			"{\n  \"a\": 1,\n  \"mcpServers\": {}\n}\n"},
		{"json: first of several", "claude", "{\n  \"mcpServers\": {\n    \"hopsesh\": {\"command\": \"/x/hopsesh\"},\n    \"other\": {\"url\": \"u\"}\n  }\n}\n", false,
			"{\n  \"mcpServers\": {\n    \"other\": {\"url\": \"u\"}\n  }\n}\n"},
		{"json: last of several", "claude", "{\n  \"mcpServers\": {\n    \"other\": {\"url\": \"u\"},\n    \"hopsesh\": {\"command\": \"/x/hopsesh\"}\n  },\n  \"z\": 1\n}\n", false,
			"{\n  \"mcpServers\": {\n    \"other\": {\"url\": \"u\"}\n  },\n  \"z\": 1\n}\n"},
		{"json: one line", "nested", `{"mcp":{"servers":{"a":{"url":"u"},"hopsesh":{"command":["hopsesh","mcp"]},"b":{"url":"v"}}}}`, false,
			`{"mcp":{"servers":{"a":{"url":"u"},"b":{"url":"v"}}}}`},
		{"json: foreign with force", "claude", `{"mcpServers":{"hopsesh":{"url":"u"}}}`, true, `{"mcpServers":{}}`},
		{"toml: in the middle", "codex", "model = \"x\"\n\n[mcp_servers.hopsesh]\ncommand = \"/x/hopsesh\"\nargs = [\"mcp\"]\n\n[mcp_servers.hopsesh.env]\nA = \"b\"\n\n# about other\n[mcp_servers.other]\nurl = \"u\"\n", false,
			"model = \"x\"\n\n# about other\n[mcp_servers.other]\nurl = \"u\"\n"},
		{"toml: at the end", "codex", "model = \"x\"\n\n[mcp_servers.other]\nurl = \"u\"\n\n[mcp_servers.hopsesh]\ncommand = \"/x/hopsesh\"\nargs = [\"mcp\"]\n", false,
			"model = \"x\"\n\n[mcp_servers.other]\nurl = \"u\"\n"},
		{"toml: the whole file", "codex", "[mcp_servers.hopsesh]\ncommand = \"/x/hopsesh\"\nargs = [\"mcp\"]\n", false, ""},
		{"toml: foreign with force", "codex", "[mcp_servers.hopsesh]\nurl = \"u\"\n\n[a]\nb = 1\n", true, "[a]\nb = 1\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := mcpFile(t, tc.format, tc.doc)
			st, changed, err := RemoveMCP(f, mcpWant, tc.force)
			if err != nil || !changed || st.State != Absent {
				t.Fatalf("remove: %+v changed=%v err=%v", st, changed, err)
			}
			if got := read(t, f.Path); got != tc.want {
				t.Fatalf("file:\n%q\nwant:\n%q", got, tc.want)
			}
			if b, _ := os.ReadFile(f.Path + ".hopsesh-backup"); string(b) != tc.doc {
				t.Fatalf("backup %q", b)
			}
			if _, changed, err := RemoveMCP(f, mcpWant, false); err != nil || changed {
				t.Fatalf("second remove: changed=%v err=%v", changed, err)
			}
		})
	}
	// Nothing there: no file is made.
	f := mcpFile(t, "claude", "<none>")
	if st, changed, err := RemoveMCP(f, mcpWant, false); err != nil || changed || st.State != Absent {
		t.Fatalf("%+v %v %v", st, changed, err)
	}
	if _, err := os.Stat(f.Path); err == nil {
		t.Fatal("removing from no file made one")
	}
}

// Installing and removing again gives back the file byte for byte.
func TestMCPInstallThenRemoveRestoresTheFile(t *testing.T) {
	for format, doc := range map[string]string{
		"claude": "{\n  \"numStartups\": 3,\n  \"mcpServers\": {\n    \"other\": {\n      \"type\": \"http\",\n      \"url\": \"https://x\"\n    }\n  },\n  \"projects\": {\"/p\": {\"n\": 1e3}}\n}\n",
		"cursor": `{"mcpServers":{"a":{"command":"x","args":[]}}}`,
		"nested": "{\n\t\"mcp\": {\n\t\t\"servers\": {\n\t\t\t\"browse\": {\"type\": \"local\", \"command\": [\"a\", \"b\"]}\n\t\t}\n\t}\n}\n",
		"codex":  "# settings\nmodel = \"x\"\n\n[mcp_servers.other]\nurl = \"u\"\n\n[desktop]\nk = '''\n[not.a.table]\n'''\n",
	} {
		t.Run(format, func(t *testing.T) {
			f := mcpFile(t, format, doc)
			if st, _, err := InstallMCP(f, mcpWant, false); err != nil || st.State != Current {
				t.Fatalf("install: %+v %v", st, err)
			}
			if read(t, f.Path) == doc {
				t.Fatal("install wrote nothing")
			}
			if st, _, err := RemoveMCP(f, mcpWant, false); err != nil || st.State != Absent {
				t.Fatalf("remove: %+v %v", st, err)
			}
			if got := read(t, f.Path); got != doc {
				t.Fatalf("file:\n%q\nwant:\n%q", got, doc)
			}
		})
	}
}

// A program path with characters the formats escape is written so that it reads back.
func TestMCPInstallEscapesTheProgram(t *testing.T) {
	want := agent.MCPServer{Name: "hopsesh", Command: `C:\Users\A "B" & <c>\bin\hopsesh.exe`, Args: []string{"mcp"}}
	for _, format := range []string{"claude", "nested", "codex"} {
		f := mcpFile(t, format, "<none>")
		st, _, err := InstallMCP(f, want, false)
		if err != nil || st.State != Current || st.Command != want.Command {
			t.Fatalf("%s: %+v %v", format, st, err)
		}
		if format != "codex" && !strings.Contains(read(t, f.Path), `& <c>`) {
			t.Fatalf("%s: the path was escaped for HTML: %s", format, read(t, f.Path))
		}
	}
}

// A settings file that is a link (kept in a dotfiles folder) stays a link.
func TestMCPInstallThroughALink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need a privilege on Windows")
	}
	dir := t.TempDir()
	real := filepath.Join(dir, "dotfiles", "config.toml")
	os.MkdirAll(filepath.Dir(real), 0o700)
	os.WriteFile(real, []byte("model = \"x\"\n"), 0o600)
	f := mcpFormats["codex"]
	f.Path = filepath.Join(dir, "config.toml")
	if err := os.Symlink(real, f.Path); err != nil {
		t.Fatal(err)
	}
	if st, _, err := InstallMCP(&f, mcpWant, false); err != nil || st.State != Current {
		t.Fatalf("%+v %v", st, err)
	}
	if info, _ := os.Lstat(f.Path); info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the link was replaced by a file")
	}
	if !strings.Contains(read(t, real), "[mcp_servers.hopsesh]") {
		t.Fatal("the linked file was not edited")
	}
}

// An agent that rewrites its settings while hopsesh edits them is not overwritten.
func TestMCPEditStartsAgainWhenTheFileChanges(t *testing.T) {
	f := mcpFile(t, "claude", "{\n  \"n\": 1\n}\n")
	calls := 0
	changed, err := mcpEdit(f, func(doc []byte, _ bool) ([]byte, error) {
		calls++
		if calls == 1 { // the agent saves its own change after hopsesh read the file
			os.WriteFile(f.Path, []byte("{\n  \"n\": 2\n}\n"), 0o600)
		}
		return mcpPut(f, doc, mcpWant, false, false)
	})
	if err != nil || !changed || calls != 2 {
		t.Fatalf("changed=%v calls=%d err=%v", changed, calls, err)
	}
	if got := read(t, f.Path); !strings.Contains(got, `"n": 2`) || !strings.Contains(got, `"hopsesh"`) {
		t.Fatalf("the agent's change was lost: %s", got)
	}
}

func TestMCPInstallNeedsAProgram(t *testing.T) {
	f := mcpFile(t, "claude", "<none>")
	if _, changed, err := InstallMCP(f, agent.MCPServer{Name: "hopsesh"}, false); err == nil || changed {
		t.Fatal("installed an entry with no program")
	}
	bad := *f
	bad.Format = "yaml"
	if st, _, err := InstallMCP(&bad, mcpWant, false); err == nil || st.State != Broken {
		t.Fatalf("%+v %v", st, err)
	}
}

// A member the line editor cannot replace in one line is caught before anything is
// written; the entry can still be removed.
func TestMCPInstallStopsWhenTheEditWouldNotParse(t *testing.T) {
	doc := "[mcp_servers.hopsesh]\ncommand = \"/old/hopsesh\"\nargs = [\n  \"mcp\",\n  \"--old\",\n]\n\n[a]\nb = 1\n"
	f := mcpFile(t, "codex", doc)
	if st, changed, err := InstallMCP(f, mcpWant, false); err == nil || changed || st.State != Stale || read(t, f.Path) != doc {
		t.Fatalf("%+v changed=%v err=%v", st, changed, err)
	}
	if st, changed, err := RemoveMCP(f, mcpWant, false); err != nil || !changed || st.State != Absent || read(t, f.Path) != "[a]\nb = 1\n" {
		t.Fatalf("%+v changed=%v err=%v %q", st, changed, err, read(t, f.Path))
	}
}
