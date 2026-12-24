package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/core/integrate"
)

func runMCP(t *testing.T, args ...string) (mcpReport, string, error) {
	t.Helper()
	var out bytes.Buffer
	root := NewRoot(&out, all.Registry())
	root.SetArgs(append([]string{"mcp"}, args...))
	err := root.Execute()
	var rep mcpReport
	_ = json.Unmarshal(out.Bytes(), &rep)
	return rep, out.String(), err
}

func copyOf(rep mcpReport, agentID string) *app.MCPCopy {
	for i := range rep.Copies {
		if string(rep.Copies[i].AgentID) == agentID && rep.Copies[i].Profile == "" {
			return &rep.Copies[i]
		}
	}
	return nil
}

// install writes the one entry into an agent's settings, status sees it, remove takes it
// out, and what else the file held stays.
func TestMCPInstallStatusRemove(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in programs are shell scripts")
	}
	mcpHome(t)
	home := os.Getenv("HOME")
	bin := filepath.Join(home, "bin")
	script := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Stand-ins: the hopsesh command the entry starts, Codex (so it counts as installed)
	// and Antigravity's agy, which records how it was called.
	script("hopsesh", "exit 0")
	script("codex", "echo codex-cli 0.179.0")
	script("agy", `echo "$@" >> "$HOME/agy.calls"; case "$1" in --version) echo 1.5.32;; esac`)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")
	codexHome := os.Getenv("CODEX_HOME")
	if err := os.MkdirAll(codexHome, 0o755); err != nil {
		t.Fatal(err)
	}
	const before = "model = \"gpt-5\"\n\n[mcp_servers.other]\ncommand = \"other\"\n"
	cfg := filepath.Join(codexHome, "config.toml")
	if err := os.WriteFile(cfg, []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}

	rep, text, err := runMCP(t, "status", "--json")
	c := copyOf(rep, "codex")
	if err != nil || c == nil || c.State != integrate.Absent || rep.State != integrate.Absent {
		t.Fatalf("status before: %v\n%s", err, text)
	}

	rep, text, err = runMCP(t, "install", "--json")
	c = copyOf(rep, "codex")
	if err != nil || c == nil || c.State != integrate.Current || !c.Changed {
		t.Fatalf("install: %v\n%s", err, text)
	}
	got, _ := os.ReadFile(cfg)
	if !strings.HasPrefix(string(got), before) || !strings.Contains(string(got), "[mcp_servers.hopsesh]") || !strings.Contains(string(got), `args = ["mcp"]`) {
		t.Errorf("config.toml after install:\n%s", got)
	}
	// Antigravity's list is not hopsesh's to edit: its own command added the server.
	if a := copyOf(rep, "antigravity"); a == nil {
		t.Log("antigravity is not detected here: its own command was not exercised")
	} else {
		calls, _ := os.ReadFile(filepath.Join(home, "agy.calls"))
		if !a.Changed || !strings.Contains(string(calls), "mcp add hopsesh ") || !strings.HasSuffix(strings.TrimSpace(string(calls)), " mcp") {
			t.Errorf("antigravity: %+v\nagy was called with:\n%s", a, calls)
		}
	}

	// Again: nothing to do, nothing written.
	rep, _, err = runMCP(t, "install", "--json")
	if c = copyOf(rep, "codex"); err != nil || c == nil || c.Changed || c.State != integrate.Current {
		t.Errorf("a second install: %v %+v", err, c)
	}
	if _, text, err = runMCP(t, "status"); err != nil || !strings.Contains(text, "current") {
		t.Errorf("status after install: %v\n%s", err, text)
	}

	rep, text, err = runMCP(t, "remove", "--json")
	if c = copyOf(rep, "codex"); err != nil || c == nil || c.State != integrate.Absent || !c.Changed {
		t.Fatalf("remove: %v\n%s", err, text)
	}
	if got, _ = os.ReadFile(cfg); string(got) != before {
		t.Errorf("config.toml after remove:\n%q\nwant\n%q", got, before)
	}

	if _, _, err = runMCP(t, "status", "--profile", "x"); err == nil {
		t.Error("--profile without --agent was accepted")
	}
}
