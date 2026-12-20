package gui

import (
	"reflect"
	"testing"

	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/testkit/thirdagent"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// The window learns each agent's facts from its module; for Claude Code and Codex they
// are what the window used to keep in tables of its own.
func TestAgentFactsFromModules(t *testing.T) {
	reg := all.Registry()
	facts := map[agent.ID]AgentFacts{}
	for _, m := range reg.All() {
		facts[m.Spec().ID] = agentFacts(m, "darwin")
	}
	c, x := facts["claude"], facts["codex"]
	if c.Short != "Claude" || x.Short != "Codex" || !c.Local || !x.Local || !c.Accounts || !x.Accounts {
		t.Fatalf("claude %+v codex %+v", c, x)
	}
	if got := []ToolDTO{{"claude-terminal", "Claude Code · terminal"}, {"claude-desktop", "Claude desktop"}}; !reflect.DeepEqual(c.Tools, got) {
		t.Fatalf("claude tools %+v", c.Tools)
	}
	if got := []ToolDTO{{"codex-terminal", "Codex · terminal"}, {"codex-app", "Codex app"}}; !reflect.DeepEqual(x.Tools, got) {
		t.Fatalf("codex tools %+v", x.Tools)
	}
	if c.AppName != "Claude" || x.AppName != "ChatGPT" || !c.Desktop.OwnSignIn || !x.Desktop.Shared || c.Desktop.Shared || x.Desktop.OwnSignIn {
		t.Fatalf("apps: claude %+v %+v codex %+v %+v", c.AppName, c.Desktop, x.AppName, x.Desktop)
	}
	if c.DefaultRoot != "~/.claude" || c.InheritsSignIn || !x.InheritsSignIn {
		t.Fatalf("folders: claude %+v codex %+v", c, x)
	}
	if c.HookReview || !x.HookReview || !c.ResumeAcrossAccounts || x.ResumeAcrossAccounts {
		t.Fatalf("hooks and accounts: claude %+v codex %+v", c, x)
	}
	if c.RemoteControlTyped != "/remote-control" || x.RemoteControlTyped != "" {
		t.Fatalf("remote control: %q %q", c.RemoteControlTyped, x.RemoteControlTyped)
	}
	// A cloud-only module has no columns and no local folder.
	if f := facts["copilot"]; f.Local || len(f.Tools) != 0 {
		t.Fatalf("copilot %+v", f)
	}
}

// A third local agent with several roots gets its facts from its module alone: its main
// root is its default folder, its columns follow its desktop app, and settings it carries
// into a new folder do not make it keep its sign-in there.
func TestAgentFactsThirdAgent(t *testing.T) {
	f := agentFacts(thirdagent.New(), "windows")
	if f.Short != "Third" || !f.Local || !f.Accounts || f.InheritsSignIn || f.HookReview || f.RemoteControlTyped != "" || f.Virtual || f.ServiceTurns {
		t.Fatalf("third %+v", f)
	}
	if f.DefaultRoot != "~/.local/share/third" {
		t.Fatalf("default folder %q, want the main root's", f.DefaultRoot)
	}
	if got := []ToolDTO{{"third-terminal", "Third Agent · terminal"}, {"third-desktop", "Third desktop"}}; !reflect.DeepEqual(f.Tools, got) {
		t.Fatalf("third tools %+v", f.Tools)
	}
	if f.Desktop == nil || f.Desktop.Product != "Third" || f.Desktop.OwnSignIn || f.Desktop.Shared {
		t.Fatalf("third desktop %+v", f.Desktop)
	}
}

func TestPlanLabel(t *testing.T) {
	for _, c := range []struct{ plans, label, want string }{
		{"Claude", "max", "Claude Max"},
		{"Claude", "Claude Pro", "Claude Pro"},
		{"", "ChatGPT plus", "ChatGPT Plus"},
		{"Claude", "", ""},
	} {
		if got := planLabel(c.plans, c.label); got != c.want {
			t.Errorf("planLabel(%q, %q) = %q, want %q", c.plans, c.label, got, c.want)
		}
	}
}

// OpenCode has account folders now, keeps no sign-in in a new one (each signs in to its
// providers itself), and resumes under any of them; its desktop app shares the terminal's,
// and its sessions are in a database, with no file to show.
func TestAgentFactsOpenCode(t *testing.T) {
	m, ok := all.Registry().Get("opencode")
	if !ok {
		t.Fatal("no OpenCode module")
	}
	f := agentFacts(m, "darwin")
	if !f.Local || !f.Accounts || f.InheritsSignIn || !f.ResumeAcrossAccounts || f.HookReview || !f.Virtual || !f.ServiceTurns {
		t.Fatalf("opencode %+v", f)
	}
	if f.DefaultRoot != "~/.local/share/opencode" || f.AppName != "OpenCode" {
		t.Fatalf("folder %q app %q", f.DefaultRoot, f.AppName)
	}
	if got := []ToolDTO{{"opencode-terminal", "OpenCode · terminal"}, {"opencode-desktop", "OpenCode desktop"}}; !reflect.DeepEqual(f.Tools, got) {
		t.Fatalf("opencode tools %+v", f.Tools)
	}
	if f.Desktop == nil || !f.Desktop.Shared || f.Desktop.OwnSignIn {
		t.Fatalf("opencode desktop %+v", f.Desktop)
	}
}

// Antigravity has no account folders (one sign-in, decision D6), keeps its conversations
// in databases, and runs its hooks without an approval step; the window names its desktop
// app from the bundle.
func TestAgentFactsAntigravity(t *testing.T) {
	m, ok := all.Registry().Get("antigravity")
	if !ok {
		t.Fatal("no Antigravity module")
	}
	f := agentFacts(m, "darwin")
	if f.Short != "Antigravity" || !f.Local || f.Accounts || f.HookReview || !f.Virtual || f.ServiceTurns || len(f.Tools) != 0 {
		t.Fatalf("antigravity %+v", f)
	}
	if f.DefaultRoot != "~/.gemini" || f.AppName != "Antigravity" {
		t.Fatalf("folder %q app %q", f.DefaultRoot, f.AppName)
	}
}

func TestAgentFactsGrok(t *testing.T) {
	m, ok := all.Registry().Get("grok")
	if !ok {
		t.Fatal("no Grok Build module")
	}
	f := agentFacts(m, "darwin")
	if f.Short != "Grok" || !f.Local || f.Accounts || !f.ResumeAcrossAccounts || f.HookReview || !f.Virtual || f.ServiceTurns {
		t.Fatalf("grok %+v", f)
	}
	if got := []ToolDTO{{"grok-terminal", "Grok Build · terminal"}, {"grok-build", "Grok Build"}}; !reflect.DeepEqual(f.Tools, got) {
		t.Fatalf("grok tools %+v, want %+v", f.Tools, got)
	}
	if f.DefaultRoot != "~/.grok" || f.AppName != "Grok Build" {
		t.Fatalf("folder %q app %q", f.DefaultRoot, f.AppName)
	}
	if f.Desktop == nil || f.Desktop.Product != "Grok Build" {
		t.Fatalf("grok desktop %+v", f.Desktop)
	}
}

// The desktop app line names the app found here with its version: the product's name, else
// the bundle's; nothing when no app was found.
func TestDesktopLine(t *testing.T) {
	ag, _ := all.Registry().Get("antigravity")
	cx, _ := all.Registry().Get("codex")
	gk, _ := all.Registry().Get("grok")
	for _, c := range []struct {
		spec agent.Spec
		in   agent.Install
		want string
	}{
		{ag.Spec(), agent.Install{Desktop: "/Applications/Antigravity.app", DesktopVersion: "2.40.0"}, "Antigravity 2.40.0"},
		{ag.Spec(), agent.Install{Desktop: "/Users/u/Applications/Antigravity.app/"}, "Antigravity"},
		{ag.Spec(), agent.Install{}, ""},
		{ag.Spec(), agent.Install{Desktop: "/usr/bin/agy"}, ""},
		{cx.Spec(), agent.Install{Desktop: "/Applications/ChatGPT.app", DesktopVersion: "26.1209.41427"}, cx.Spec().Desktop.Product + " 26.1209.41427"},
		{gk.Spec(), agent.Install{Desktop: "/Applications/Grok Build.app", DesktopVersion: "3.35.11"}, "Grok Build 3.35.11"},
	} {
		if got := desktopLine(c.spec, c.in); got != c.want {
			t.Errorf("%s %+v: %q, want %q", c.spec.ID, c.in, got, c.want)
		}
	}
}

// A session's kinds reach the window with their names, in the agent's order; a kind the
// module does not declare, or a session of an agent hopsesh doesn't have, has none.
func TestKindsOf(t *testing.T) {
	core := app.New(config.Defaults(), all.Registry(), t.TempDir(), nil)
	defer core.Catalog.Close()
	entry := func(id agent.ID, kinds ...string) app.Entry {
		return app.Entry{Agent: id, Session: agent.Summary{Key: agent.SessionKey{Agent: id, Session: "s"}, Kinds: kinds}}
	}
	if got := kindsOf(core, entry("antigravity", "app")); !reflect.DeepEqual(got, []EntryKindDTO{{ID: "app", Name: "Antigravity app conversations"}}) {
		t.Errorf("app conversation: %+v", got)
	}
	if got := kindsOf(core, entry("codex", "work", "voice")); len(got) != 2 || got[0].ID != "voice" || got[1].ID != "work" {
		t.Errorf("codex: %+v", got)
	}
	for _, e := range []app.Entry{entry("antigravity"), entry("antigravity", "nope"), entry("nobody", "app")} {
		if got := kindsOf(core, e); got != nil {
			t.Errorf("%+v: %+v", e, got)
		}
	}
}
