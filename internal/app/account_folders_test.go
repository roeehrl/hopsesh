package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/peer"
	"github.com/roeehrl/hopsesh/internal/testkit/thirdagent"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func accountsApp(t *testing.T) (*App, string) {
	t.Helper()
	home := t.TempDir()
	home, _ = filepath.EvalSymlinks(home)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	t.Setenv("HOPSESH_CONFIG_DIR", filepath.Join(home, "config"))
	t.Setenv("HOPSESH_STATE_DIR", filepath.Join(home, "state"))
	t.Setenv("HOPSESH_MACHINE", "here")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg, all.Registry(), config.StateDir(), nil)
	t.Cleanup(func() { _ = a.Catalog.Close() })
	return a, home
}

// A new account folder is ~/.hopsesh/accounts/<agent>/<name>, keeps its sign-in where the
// default folder does, and can have a command of its own.
func TestNewAccountFolderLivesInHopseshAccounts(t *testing.T) {
	a, home := accountsApp(t)
	os.MkdirAll(filepath.Join(home, ".codex"), 0o700)
	os.WriteFile(filepath.Join(home, ".codex", "config.toml"), []byte("model = \"x\"\ncli_auth_credentials_store = \"file\"\n"), 0o600)
	p, err := a.AddAccount(context.Background(), "", "codex", "Client A", []string{"Work"}, AddAccountOptions{Command: runtime.GOOS != "windows"})
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(home, ".hopsesh", "accounts", "codex", "client-a")
	if p.Root != want || !p.Managed {
		t.Fatalf("root %s, want %s", p.Root, want)
	}
	b, err := os.ReadFile(filepath.Join(want, "config.toml"))
	if err != nil || !strings.Contains(string(b), `cli_auth_credentials_store = "file"`) || strings.Contains(string(b), "model") {
		t.Fatalf("storage not inherited alone: %q %v", b, err)
	}
	if runtime.GOOS != "windows" {
		cmd := filepath.Join(home, ".local", "bin", "codex-client-a")
		s, err := os.ReadFile(cmd)
		if err != nil || p.Command != "codex-client-a" || !strings.Contains(string(s), "export CODEX_HOME='"+want+"'") || !strings.Contains(string(s), "unset OPENAI_API_KEY") {
			t.Fatalf("command: %q %v", s, err)
		}
		if err := a.ForgetAccount(p.ID, p.Generation); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(cmd); !os.IsNotExist(err) {
			t.Fatal("forgetting the account left its command")
		}
		if _, err := os.Stat(want); err != nil {
			t.Fatal("forgetting the account removed its folder")
		}
	}
	// A folder that is there already (a forgotten account's) is never taken over by a
	// new one: adopting it is its own, explicit step.
	if _, err := a.AddAccount(context.Background(), "", "codex", "client a", nil, AddAccountOptions{}); err == nil {
		t.Fatal("an existing folder was taken again")
	}
}

// A command of that name the user has is never replaced.
func TestAccountCommandNeverReplacesTheUsers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no account commands on Windows")
	}
	a, home := accountsApp(t)
	mine := filepath.Join(home, ".local", "bin", "claude-work")
	os.MkdirAll(filepath.Dir(mine), 0o755)
	os.WriteFile(mine, []byte("#!/bin/sh\necho mine\n"), 0o755)
	if _, err := a.AddAccount(context.Background(), "", "claude", "work", nil, AddAccountOptions{Command: true}); err == nil || !strings.Contains(err.Error(), "not hopsesh's") {
		t.Fatalf("%v", err)
	}
	if b, _ := os.ReadFile(mine); string(b) != "#!/bin/sh\necho mine\n" {
		t.Fatal("the user's command was replaced")
	}
}

// Folders hopsesh made in its state folder move to ~/.hopsesh/accounts on request.
func TestOldAccountFoldersMoveOutOfTheStateFolder(t *testing.T) {
	a, home := accountsApp(t)
	p, err := a.AddAccount(context.Background(), "", "claude", "Personal", nil, AddAccountOptions{})
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(a.StateDir, "profiles", p.ID, "claude")
	os.MkdirAll(filepath.Dir(old), 0o700)
	if err := os.Rename(p.Root, old); err != nil {
		t.Fatal(err)
	}
	if err := a.accountStore().Relocate(p.ID, p.Root, old); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(old, "marker"), []byte("x"), 0o600)
	moves, err := a.FoldersToMove()
	if err != nil || len(moves) != 1 || moves[0].To != filepath.Join(home, ".hopsesh", "accounts", "claude", "personal") {
		t.Fatalf("%+v %v", moves, err)
	}
	done, err := a.MoveFolders()
	if err != nil || len(done) != 1 {
		t.Fatalf("%+v %v", done, err)
	}
	if _, err := os.Stat(filepath.Join(done[0].To, "marker")); err != nil {
		t.Fatal("contents did not move")
	}
	ps, _ := a.Accounts()
	for _, q := range ps {
		if q.ID == p.ID && q.Root != done[0].To {
			t.Fatalf("registry still points at %s", q.Root)
		}
	}
	if left, _ := a.FoldersToMove(); len(left) != 0 {
		t.Fatalf("left: %+v", left)
	}
}

// An agent with several roots gets each pinned in its account command, and a new folder
// copies only the listed settings, never a credential.
func TestAccountFolderOfMultiRootAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no account commands on Windows")
	}
	home := t.TempDir()
	root := filepath.Join(home, "accounts", "third", "work")
	if _, err := addShellCommand(home, "third-work", thirdagent.New(), root); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".local", "bin", "third-work"))
	for _, want := range []string{"export THIRD_DATA_DIR='" + root + "'", "export THIRD_CONFIG_DIR='" + filepath.Join(root, "config") + "'"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("the command lacks %s:\n%s", want, b)
		}
	}
	// The default folders: the data root, and the config root elsewhere. A JSONC
	// settings file in the config root lands in the new folder's config root.
	from, fromConfig := filepath.Join(home, "default"), filepath.Join(home, ".config", "third")
	os.MkdirAll(from, 0o700)
	os.MkdirAll(fromConfig, 0o700)
	os.WriteFile(filepath.Join(fromConfig, "settings.json"), []byte(`{
  // the user's theme
  "theme": "dark", /* kept */
  "tui": {"scroll": 3, "token": "x", "server": "https://u:p@h"},
  "apiKey": "sk-x",
}`), 0o600)
	os.WriteFile(filepath.Join(from, "config.toml"), []byte("theme = \"light\"\nkey = \"x\"\n"), 0o600)
	os.MkdirAll(root, 0o700)
	spec := thirdagent.New().Spec()
	base := agent.Install{Agent: spec.ID, MainRoot: "data", Roots: map[string]string{"data": from, "config": fromConfig}}
	if err := inherit(base, spec, root); err != nil {
		t.Fatal(err)
	}
	js, _ := os.ReadFile(filepath.Join(root, "config", "settings.json"))
	if !strings.Contains(string(js), `"theme": "dark"`) || !strings.Contains(string(js), `"scroll": 3`) || strings.Contains(string(js), "sk-x") || strings.Contains(string(js), "token") || strings.Contains(string(js), "u:p") {
		t.Fatalf("settings.json: %s", js)
	}
	if _, err := os.Stat(filepath.Join(root, "settings.json")); err == nil {
		t.Fatal("a config-root file landed in the data root")
	}
	toml, _ := os.ReadFile(filepath.Join(root, "config.toml"))
	if !strings.Contains(string(toml), "light") || strings.Contains(string(toml), "key") {
		t.Fatalf("config.toml: %s", toml)
	}
}

// A folder made without a command, or one whose command went (a restore without
// ~/.local/bin), gets it later, again, and loses it on request.
func TestAccountCommandAddedLaterAndAgain(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no account commands on Windows")
	}
	a, home := accountsApp(t)
	ctx := context.Background()
	p, err := a.AddAccount(ctx, "", "claude", "De", nil, AddAccountOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetAccountCommand(ctx, p.ID, p.Generation+1, false); err == nil {
		t.Fatal("a stale generation was accepted")
	}
	p, err = a.SetAccountCommand(ctx, p.ID, p.Generation, false)
	cmd := filepath.Join(home, ".local", "bin", "claude-de")
	b, _ := os.ReadFile(cmd)
	if err != nil || p.Command != "claude-de" || !strings.Contains(string(b), "export CLAUDE_CONFIG_DIR='"+p.Root+"'") || !strings.Contains(string(b), commandMark) {
		t.Fatalf("%+v %v\n%s", p, err, b)
	}
	if a.CommandMissing(ctx, p) {
		t.Fatal("a command that is there reported missing")
	}
	os.Remove(cmd)
	if !a.CommandMissing(ctx, p) {
		t.Fatal("a missing command was not reported")
	}
	// Added again under the name it had, even after a rename.
	if err := a.EditAccount(p.ID, "Germany", nil, p.Generation); err != nil {
		t.Fatal(err)
	}
	p.Generation++
	if p, err = a.SetAccountCommand(ctx, p.ID, p.Generation, false); err != nil || p.Command != "claude-de" {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := os.Stat(cmd); err != nil {
		t.Fatal("not added again")
	}
	if p, err = a.SetAccountCommand(ctx, p.ID, p.Generation, true); err != nil || p.Command != "" {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := os.Stat(cmd); !os.IsNotExist(err) {
		t.Fatal("not removed")
	}
	if a.CommandMissing(ctx, p) {
		t.Fatal("no command recorded, yet reported missing")
	}
}

// Adding or removing a command never touches one the user has of that name, and hopsesh
// there takes only account command names (a request comes from another machine).
func TestAccountCommandLeavesOthersAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no account commands on Windows")
	}
	a, home := accountsApp(t)
	ctx := context.Background()
	p, err := a.AddAccount(ctx, "", "claude", "work", nil, AddAccountOptions{})
	if err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(home, ".local", "bin", "claude-work")
	os.MkdirAll(filepath.Dir(mine), 0o755)
	os.WriteFile(mine, []byte("#!/bin/sh\necho mine\n"), 0o755)
	if _, err := a.SetAccountCommand(ctx, p.ID, p.Generation, false); err == nil || !strings.Contains(err.Error(), "not hopsesh's") {
		t.Fatalf("%v", err)
	}
	if _, err := a.localAccountCommand("claude", p.Root, "claude-work", true); err == nil {
		t.Fatal("removed the user's command")
	}
	if b, _ := os.ReadFile(mine); string(b) != "#!/bin/sh\necho mine\n" {
		t.Fatal("the user's command was changed")
	}
	for _, name := range []string{"../claude-x", "claude-x/y", "codex-work", "ls", "claude-X"} {
		if _, err := a.localAccountCommand("claude", p.Root, name, false); err == nil {
			t.Errorf("%q was accepted", name)
		}
	}
	if _, err := a.localAccountCommand("claude", "relative/dir", "claude-rel", false); err == nil {
		t.Error("a relative folder was accepted")
	}
	if _, err := a.localAccountCommand("claude", filepath.Join(home, "nowhere"), "claude-nowhere", false); err == nil {
		t.Error("a folder that is not there was accepted")
	}
}

// A folder moved out of the state folder keeps a working command: it runs the new path.
func TestMovedAccountFolderCommandFollows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no account commands on Windows")
	}
	a, home := accountsApp(t)
	p, err := a.AddAccount(context.Background(), "", "claude", "Personal", nil, AddAccountOptions{Command: true})
	if err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(a.StateDir, "profiles", p.ID, "claude")
	os.MkdirAll(filepath.Dir(old), 0o700)
	if err := os.Rename(p.Root, old); err != nil {
		t.Fatal(err)
	}
	if err := a.accountStore().Relocate(p.ID, p.Root, old); err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(p.Root, 0o700) // taken meanwhile: it moves to personal-2
	done, err := a.MoveFolders()
	if err != nil || len(done) != 1 || done[0].To == p.Root {
		t.Fatalf("%+v %v", done, err)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".local", "bin", "claude-personal"))
	if !strings.Contains(string(b), "export CLAUDE_CONFIG_DIR='"+done[0].To+"'") {
		t.Fatalf("the command still runs the old folder:\n%s", b)
	}
}

// hopsesh in the login session there adds and removes an account command when this
// machine asks, and says in hello that it can, so an older one is asked to update.
func TestAccountCommandOverPeer(t *testing.T) {
	if !peer.LoginMethod(peer.MethodAccountCommand) {
		t.Fatal("not a login request")
	}
	if runtime.GOOS == "windows" {
		t.Skip("no account commands on Windows")
	}
	a, home := accountsApp(t)
	ctx := context.Background()
	s := &peerSession{a: a}
	if !slices.Contains(s.hello(ctx).Features, peer.FeatureAccountCommand) {
		t.Fatal("hello does not offer account commands")
	}
	root := filepath.Join(home, ".hopsesh", "accounts", "codex", "box")
	os.MkdirAll(root, 0o700)
	call := func(req peer.AccountCommand) (peer.AccountCommandReply, error) {
		b, _ := json.Marshal(req)
		r, err := s.login(ctx, peer.MethodAccountCommand, b)
		out, _ := r.(peer.AccountCommandReply)
		return out, err
	}
	r, err := call(peer.AccountCommand{Agent: "codex", Root: root, Name: "codex-box"})
	b, _ := os.ReadFile(filepath.Join(home, ".local", "bin", "codex-box"))
	if err != nil || r.Command != "codex-box" || !strings.Contains(string(b), "export CODEX_HOME='"+root+"'") {
		t.Fatalf("%+v %v\n%s", r, err, b)
	}
	if _, err := call(peer.AccountCommand{Agent: "codex", Root: root, Name: "../../.zshrc"}); err == nil {
		t.Fatal("a path was taken as a command name")
	}
	if r, err := call(peer.AccountCommand{Agent: "codex", Root: root, Name: "codex-box", Remove: true}); err != nil || r.Command != "" {
		t.Fatalf("%+v %v", r, err)
	}
	if _, err := os.Stat(filepath.Join(home, ".local", "bin", "codex-box")); !os.IsNotExist(err) {
		t.Fatal("not removed")
	}
}

func TestDiscoverManagedAccountFoldersAndRespectForget(t *testing.T) {
	a, home := accountsApp(t)
	root := filepath.Join(home, ".hopsesh", "accounts", "codex", "team-b")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root+".lock", 0o700); err != nil { // a lock on the folder, not an account
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(root)
	if want == "" {
		want = root
	}
	if runtime.GOOS != "windows" {
		cmdPath := filepath.Join(home, ".local", "bin", "codex-team-b")
		if err := os.MkdirAll(filepath.Dir(cmdPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cmdPath, []byte("#!/bin/sh\n"+commandMark+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	inv := a.Scan(context.Background(), ScanOptions{SkipGit: true})
	inv.Close()

	ps, err := a.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	var found *agent.RuntimeProfile
	for i := range ps {
		if strings.HasSuffix(ps[i].Root, ".lock") {
			t.Fatalf("a lock was registered as an account: %+v", ps[i])
		}
	}
	for i := range ps {
		if ps[i].Agent == "codex" && ps[i].Root == want {
			found = &ps[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("expected auto-discovered codex/team-b in Accounts(), got %+v", ps)
	}
	if !found.Managed || found.Name != "team-b" {
		t.Fatalf("unexpected discovered profile: %+v", *found)
	}
	if runtime.GOOS != "windows" && found.Command != "codex-team-b" {
		t.Fatalf("expected command codex-team-b, got %+v", *found)
	}

	if err := a.ForgetAccount(found.ID, found.Generation); err != nil {
		t.Fatal(err)
	}
	inv2 := a.Scan(context.Background(), ScanOptions{SkipGit: true})
	inv2.Close()

	ps2, err := a.Accounts()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps2 {
		if p.Agent == "codex" && p.Root == want {
			t.Fatalf("forgotten folder was re-registered on rescan: %+v", p)
		}
	}
}
