package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/integrate"
	"github.com/roeehrl/hopsesh/internal/testkit"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

const mcpTestBin = "/opt/hopsesh/bin/hopsesh"

// mcpApp is an app over a home of its own in which every agent has its folders, and
// Claude Code a second account folder ("Work").
func mcpApp(t *testing.T) (a *App, home, work string) {
	t.Helper()
	home, _ = filepath.EvalSymlinks(t.TempDir())
	testkit.Setenv(t, testkit.Env(home))
	for _, d := range []string{".claude", ".codex", ".config/opencode", ".local/share/opencode", ".gemini/config", ".gemini/antigravity-cli", ".grok/agent-host-daemon", ".cursor"} {
		if err := os.MkdirAll(filepath.Join(home, filepath.FromSlash(d)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	a = New(cfg, all.Registry(), config.StateDir(), nil)
	t.Cleanup(func() { _ = a.Catalog.Close() })
	p, err := a.AddAccount(context.Background(), "", "claude", "Work", nil, AddAccountOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return a, home, p.Root
}

func mcpCopy(t *testing.T, copies []MCPCopy, id agent.ID, profile bool) MCPCopy {
	t.Helper()
	for _, c := range copies {
		if c.AgentID == id && (c.Profile != "") == profile {
			return c
		}
	}
	t.Fatalf("no copy for %s (profile %v) in %+v", id, profile, copies)
	return MCPCopy{}
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMCPAcrossAgentsAndAccountFolders(t *testing.T) {
	a, home, work := mcpApp(t)
	ctx := context.Background()
	o := MCPOptions{Bin: mcpTestBin}
	claudeFile := filepath.Join(home, ".claude.json")
	workFile := filepath.Join(work, ".claude.json")
	codexFile := filepath.Join(home, ".codex", "config.toml")
	grokFile := filepath.Join(home, ".cursor", "mcp.json")

	// What the user has already: other servers, and state of the agent's own.
	claudeBefore := "{\n  \"numStartups\": 7,\n  \"mcpServers\": {\n    \"metrics\": {\n      \"type\": \"http\",\n      \"url\": \"https://metrics.example/mcp\"\n    }\n  },\n  \"oauthAccount\": {\"emailAddress\": \"u@example.com\"}\n}\n"
	codexBefore := "model = \"gpt\" # mine\n\n[mcp_servers.repl]\ncommand = \"node_repl\"\nargs = []\n\n[mcp_servers.repl.env]\nTOKEN = \"t\"\n"
	os.WriteFile(claudeFile, []byte(claudeBefore), 0o600)
	os.WriteFile(codexFile, []byte(codexBefore), 0o644)

	copies := a.MCPStatus(ctx, o)
	for _, want := range []struct {
		id      agent.ID
		profile bool
		path    string
	}{{"claude", false, claudeFile}, {"claude", true, workFile}, {"codex", false, codexFile}, {"grok", false, grokFile}} {
		if c := mcpCopy(t, copies, want.id, want.profile); c.Path != want.path || c.State != integrate.Absent || c.Manual != nil {
			t.Fatalf("before install: %+v, want %s absent", c, want.path)
		}
	}
	if c := mcpCopy(t, copies, "claude", true); c.Agent != "Claude Code (Work)" {
		t.Fatalf("account folder named %q", c.Agent)
	}
	if MCPState(copies) != integrate.Absent {
		t.Fatalf("state %s", MCPState(copies))
	}
	// Nothing was written by looking.
	if mustRead(t, claudeFile) != claudeBefore || mustRead(t, codexFile) != codexBefore {
		t.Fatal("status wrote a file")
	}
	for _, p := range []string{workFile, grokFile} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("status made %s", p)
		}
	}

	copies, err := a.MCPInstall(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if MCPState(copies) != integrate.Current {
		t.Fatalf("after install: %+v", copies)
	}
	for _, c := range copies {
		if c.State == integrate.Unmanaged {
			continue
		}
		if !c.Changed || c.Command != mcpTestBin || !slices.Equal(c.Args, []string{"mcp"}) || c.Error != "" {
			t.Fatalf("installed copy: %+v", c)
		}
	}

	// Claude Code: the entry `claude mcp add -s user` writes, beside the other server;
	// everything else byte for byte.
	wantClaude := strings.Replace(claudeBefore, "    }\n  },\n  \"oauthAccount\"",
		"    },\n    \"hopsesh\": {\n      \"type\": \"stdio\",\n      \"command\": \"/opt/hopsesh/bin/hopsesh\",\n      \"args\": [\n        \"mcp\"\n      ]\n    }\n  },\n  \"oauthAccount\"", 1)
	if got := mustRead(t, claudeFile); got != wantClaude {
		t.Fatalf("claude:\n%s\nwant:\n%s", got, wantClaude)
	}
	if mustRead(t, claudeFile+".hopsesh-backup") != claudeBefore {
		t.Fatal("no backup of .claude.json as it was")
	}
	// The other account folder has its own file, made with the same entry.
	var doc struct {
		Servers map[string]struct {
			Type    string   `json:"type"`
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(mustRead(t, workFile)), &doc); err != nil || doc.Servers["hopsesh"].Type != "stdio" || doc.Servers["hopsesh"].Command != mcpTestBin || !slices.Equal(doc.Servers["hopsesh"].Args, []string{"mcp"}) {
		t.Fatalf("work folder: %s %v", mustRead(t, workFile), err)
	}
	// Codex: its table at the end, the rest untouched, the file's mode kept.
	if got, want := mustRead(t, codexFile), codexBefore+"\n[mcp_servers.hopsesh]\ncommand = \"/opt/hopsesh/bin/hopsesh\"\nargs = [\"mcp\"]\n"; got != want {
		t.Fatalf("codex:\n%s\nwant:\n%s", got, want)
	}
	if info, _ := os.Stat(codexFile); filepath.Separator == '/' && info.Mode().Perm() != 0o644 {
		t.Fatalf("codex mode %v", info.Mode().Perm())
	}
	// Grok Build: mcp.json beside its hooks.
	if got, want := mustRead(t, grokFile), "{\n  \"mcpServers\": {\n    \"hopsesh\": {\n      \"command\": \"/opt/hopsesh/bin/hopsesh\",\n      \"args\": [\n        \"mcp\"\n      ]\n    }\n  }\n}\n"; got != want {
		t.Fatalf("grok:\n%s\nwant:\n%s", got, want)
	}

	// Again: every copy current, nothing written.
	copies, err = a.MCPInstall(ctx, o)
	if err != nil || MCPState(copies) != integrate.Current {
		t.Fatalf("second install: %+v %v", copies, err)
	}
	for _, c := range copies {
		if c.Changed {
			t.Fatalf("second install wrote %s", c.Path)
		}
	}

	// hopsesh moved (an update, another install): every copy is stale, and updated in one go.
	moved := MCPOptions{Bin: "/usr/local/bin/hopsesh"}
	if copies = a.MCPStatus(ctx, moved); MCPState(copies) != integrate.Stale || mcpCopy(t, copies, "codex", false).Command != mcpTestBin {
		t.Fatalf("moved: %+v", copies)
	}
	if copies, err = a.MCPInstall(ctx, moved); err != nil || MCPState(copies) != integrate.Current || mcpCopy(t, copies, "claude", true).Command != moved.Bin {
		t.Fatalf("update: %+v %v", copies, err)
	}
	if got := mustRead(t, claudeFile); got != strings.Replace(wantClaude, mcpTestBin, moved.Bin, 1) {
		t.Fatalf("claude after update:\n%s", got)
	}

	// Remove: the other servers and settings are as they were before hopsesh came.
	copies, err = a.MCPRemove(ctx, MCPOptions{})
	if err != nil || MCPState(copies) != integrate.Absent {
		t.Fatalf("remove: %+v %v", copies, err)
	}
	if mustRead(t, claudeFile) != claudeBefore || mustRead(t, codexFile) != codexBefore {
		t.Fatalf("after remove:\n%s\n%s", mustRead(t, claudeFile), mustRead(t, codexFile))
	}
	if strings.Contains(mustRead(t, workFile), "hopsesh") || strings.Contains(mustRead(t, grokFile), "hopsesh") {
		t.Fatal("an entry was left")
	}
}

// One agent's foreign entry or broken file is left as it is and named; the others are
// still installed. Force replaces the foreign entry, never the broken file.
func TestMCPInstallLeavesForeignAndBrokenAlone(t *testing.T) {
	a, home, work := mcpApp(t)
	ctx := context.Background()
	o := MCPOptions{Bin: mcpTestBin}
	claudeFile := filepath.Join(home, ".claude.json")
	codexFile := filepath.Join(home, ".codex", "config.toml")
	foreign := "{\n  \"mcpServers\": {\n    \"hopsesh\": {\n      \"type\": \"stdio\",\n      \"command\": \"npx\",\n      \"args\": [\"some-hopsesh\"]\n    }\n  }\n}\n"
	broken := "model = \"gpt\"\n[mcp_servers.hopsesh\n"
	os.WriteFile(claudeFile, []byte(foreign), 0o600)
	os.WriteFile(codexFile, []byte(broken), 0o600)

	copies := a.MCPStatus(ctx, o)
	if mcpCopy(t, copies, "claude", false).State != integrate.Foreign || mcpCopy(t, copies, "codex", false).State != integrate.Broken || MCPState(copies) != integrate.Foreign {
		t.Fatalf("status: %+v", copies)
	}
	if c := mcpCopy(t, copies, "claude", false); c.Command != "npx" {
		t.Fatalf("the foreign entry's program is not reported: %+v", c)
	}

	copies, err := a.MCPInstall(ctx, o)
	if !errors.Is(err, integrate.ErrMCPForeign) || !errors.Is(err, integrate.ErrMCPBroken) {
		t.Fatalf("install: %v", err)
	}
	if c := mcpCopy(t, copies, "claude", false); c.State != integrate.Foreign || c.Changed || c.Error == "" {
		t.Fatalf("foreign: %+v", c)
	}
	if c := mcpCopy(t, copies, "codex", false); c.State != integrate.Broken || c.Changed || c.Error == "" || c.Detail == "" {
		t.Fatalf("broken: %+v", c)
	}
	if mustRead(t, claudeFile) != foreign || mustRead(t, codexFile) != broken {
		t.Fatal("a file that must be left alone was rewritten")
	}
	for _, p := range []string{claudeFile, codexFile} {
		if _, err := os.Stat(p + ".hopsesh-backup"); err == nil {
			t.Fatalf("a backup of %s, which did not change", p)
		}
	}
	// The other copies went in.
	if c := mcpCopy(t, copies, "claude", true); c.State != integrate.Current || !c.Changed || c.Path != filepath.Join(work, ".claude.json") {
		t.Fatalf("work folder: %+v", c)
	}
	if c := mcpCopy(t, copies, "grok", false); c.State != integrate.Current {
		t.Fatalf("grok: %+v", c)
	}

	// Remove leaves them alone too.
	if _, err := a.MCPRemove(ctx, MCPOptions{Agent: "claude"}); !errors.Is(err, integrate.ErrMCPForeign) || mustRead(t, claudeFile) != foreign {
		t.Fatalf("remove of a foreign entry: %v", err)
	}

	// Force: the foreign entry is replaced (what was there is kept), the broken file is not.
	o.Force = true
	copies, err = a.MCPInstall(ctx, o)
	if errors.Is(err, integrate.ErrMCPForeign) || !errors.Is(err, integrate.ErrMCPBroken) {
		t.Fatalf("forced install: %v", err)
	}
	if c := mcpCopy(t, copies, "claude", false); c.State != integrate.Current || c.Command != mcpTestBin {
		t.Fatalf("forced: %+v", c)
	}
	if mustRead(t, claudeFile+".hopsesh-backup") != foreign || mustRead(t, codexFile) != broken {
		t.Fatal("force: no backup of the foreign entry, or the broken file was rewritten")
	}
}

// One agent, or one of its account folders, can be done alone.
func TestMCPForOneAgentFolder(t *testing.T) {
	a, home, work := mcpApp(t)
	ctx := context.Background()
	profile := mcpCopy(t, a.MCPStatus(ctx, MCPOptions{Bin: mcpTestBin}), "claude", true).Profile

	copies, err := a.MCPInstall(ctx, MCPOptions{Bin: mcpTestBin, Agent: "claude", Profile: profile})
	if err != nil || len(copies) != 1 || copies[0].Path != filepath.Join(work, ".claude.json") || copies[0].State != integrate.Current {
		t.Fatalf("%+v %v", copies, err)
	}
	for _, p := range []string{filepath.Join(home, ".claude.json"), filepath.Join(home, ".codex", "config.toml"), filepath.Join(home, ".cursor", "mcp.json")} {
		if _, err := os.Stat(p); err == nil {
			t.Fatalf("%s was written", p)
		}
	}
	copies, err = a.MCPInstall(ctx, MCPOptions{Bin: mcpTestBin, Agent: "codex"})
	if err != nil || len(copies) != 1 || copies[0].AgentID != "codex" || copies[0].State != integrate.Current {
		t.Fatalf("%+v %v", copies, err)
	}
	if _, err := a.MCPInstall(ctx, MCPOptions{Bin: mcpTestBin, Agent: "nope"}); err == nil {
		t.Fatal("an unknown agent installed something")
	}
}

// A folder that still has Claude Code's older state file keeps its servers there.
func TestMCPClaudeLegacyStateFile(t *testing.T) {
	a, home, _ := mcpApp(t)
	legacy := filepath.Join(home, ".claude", ".config.json")
	os.WriteFile(legacy, []byte("{}\n"), 0o600)
	copies, err := a.MCPInstall(context.Background(), MCPOptions{Bin: mcpTestBin, Agent: "claude"})
	if err != nil || mcpCopy(t, copies, "claude", false).Path != legacy || !strings.Contains(mustRead(t, legacy), `"hopsesh"`) {
		t.Fatalf("%+v %v", copies, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude.json")); err == nil {
		t.Fatal(".claude.json was made beside the older file")
	}
}

// Agents whose list of MCP servers is a file of secrets are not edited: the copy says
// why and gives the agent's own command. No module's MCP file is one of its Secrets.
func TestMCPNeverEditsSecrets(t *testing.T) {
	a, home, _ := mcpApp(t)
	ctx := context.Background()
	opencodeFile := filepath.Join(home, ".config", "opencode", "opencode.json")
	agyFile := filepath.Join(home, ".gemini", "config", "mcp_config.json")
	os.WriteFile(opencodeFile, []byte(`{"provider":{"x":{"options":{"apiKey":"k"}}}}`), 0o600)
	os.WriteFile(agyFile, []byte(`{"mcpServers":{"o":{"url":"u","headers":{"Authorization":"t"}}}}`), 0o600)

	copies, err := a.MCPInstall(ctx, MCPOptions{Bin: mcpTestBin})
	if err != nil {
		t.Fatal(err)
	}
	for id, manual := range map[agent.ID][]string{
		"opencode":    {"opencode", "mcp", "add", "--global", "hopsesh", "--", mcpTestBin, "mcp"},
		"antigravity": {"agy", "mcp", "add", "hopsesh", mcpTestBin, "mcp"},
	} {
		c := mcpCopy(t, copies, id, false)
		if c.State != integrate.Unmanaged || c.Path != "" || c.Reason == "" || c.Changed || !slices.Equal(c.Manual, manual) {
			t.Fatalf("%s: %+v", id, c)
		}
	}
	if strings.Contains(mustRead(t, opencodeFile), "hopsesh") || strings.Contains(mustRead(t, agyFile), "hopsesh") {
		t.Fatal("a file of secrets was edited")
	}
	if MCPState(copies) != integrate.Current {
		t.Fatalf("unmanaged copies must not count: %s", MCPState(copies))
	}

	srv := agent.MCPServer{Name: MCPServerName, Command: mcpTestBin, Args: MCPServerArgs}
	checked := 0
	a.agentFolders(ctx, func(mod agent.Module) bool { _, ok := mod.(agent.MCPIntegrator); return ok },
		func(mod agent.Module, name, _ string, h agent.Host, in agent.Install) {
			ig := mod.(agent.MCPIntegrator).MCP(h, in, srv)
			if ig.File == nil {
				if ig.Reason == "" {
					t.Errorf("%s: no file and no reason", name)
				}
				return
			}
			checked++
			if err := ig.File.Valid(); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			if !strings.HasPrefix(ig.File.Path, home) {
				t.Errorf("%s: %s is outside the test's home", name, ig.File.Path)
			}
			for _, secret := range mod.Spec().Secrets {
				pattern := strings.Replace(secret, "~", home, 1)
				for root, dir := range in.Roots {
					pattern = strings.ReplaceAll(pattern, "{"+root+"}", dir)
				}
				if ok, _ := path.Match(filepath.ToSlash(pattern), filepath.ToSlash(ig.File.Path)); ok {
					t.Errorf("%s: the MCP file %s is one of the agent's secrets (%s)", name, ig.File.Path, secret)
				}
			}
		})
	if checked < 4 {
		t.Fatalf("only %d MCP files checked", checked)
	}
}

// Without a hopsesh program on the machine nothing is installed, and removal still works.
func TestMCPInstallNeedsTheProgram(t *testing.T) {
	a, home, _ := mcpApp(t)
	ctx := context.Background()
	if _, err := CLIExecutable(); err == nil {
		t.Skip("a hopsesh program is on this machine's PATH")
	}
	if _, err := a.MCPInstall(ctx, MCPOptions{}); err == nil {
		t.Fatal("installed without a program")
	}
	if _, err := os.Stat(filepath.Join(home, ".claude.json")); err == nil {
		t.Fatal("a file was written")
	}
	if _, err := a.MCPInstall(ctx, MCPOptions{Bin: mcpTestBin}); err != nil {
		t.Fatal(err)
	}
	// An entry that starts hopsesh, with no program here to compare it with: stale.
	if copies := a.MCPStatus(ctx, MCPOptions{}); MCPState(copies) != integrate.Stale {
		t.Fatalf("%+v", copies)
	}
	if copies, err := a.MCPRemove(ctx, MCPOptions{}); err != nil || MCPState(copies) != integrate.Absent {
		t.Fatalf("%+v %v", copies, err)
	}
}
