// Package scenario runs hopsesh's command line through scripted scenarios (testdata/*.txtar)
// with stand-in claude, codex, opencode and agy programs on the PATH, on every OS, with no
// network.
package scenario

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"

	"github.com/roeehrl/hopsesh/agents/claude"
	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/testkit/fakeagent"
	"github.com/roeehrl/hopsesh/internal/testkit/fakeagy"
	"github.com/roeehrl/hopsesh/internal/testkit/fakecloud"
	"github.com/roeehrl/hopsesh/internal/testkit/fakegrok"
	"github.com/roeehrl/hopsesh/internal/ui/cli"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func TestMain(m *testing.M) {
	testscript.Main(m, map[string]func(){
		"hopsesh":  func() { os.Exit(hopsesh()) },
		"claude":   func() { os.Exit(fakeagent.Claude()) },
		"codex":    func() { os.Exit(fakeagent.Codex()) },
		"opencode": func() { os.Exit(fakeagent.OpenCode()) },
		"agy":        func() { os.Exit(fakeagent.Agy()) },
		"grok-build": func() { os.Exit(fakeagent.Grok()) },
		// What the GUI does with a session that the command line has no command for.
		"hopsesh-preview": func() { os.Exit(sessionAction("preview")) },
		"hopsesh-rename":  func() { os.Exit(sessionAction("rename")) },
		"gh": func() {
			code, _ := fakeagent.Vendor("gh")
			os.Exit(code)
		},
	})
}

// sessionAction plays a session action of the GUI (internal/app) on this machine:
// hopsesh-preview REF [N] prints the end of a session as "role: text" lines, and
// hopsesh-rename REF TITLE renames it.
func sessionAction(what string) int {
	fail := func(err error) int { fmt.Fprintln(os.Stderr, "error:", err); return 1 }
	if len(os.Args) < 2 {
		return fail(fmt.Errorf("usage: hopsesh-%s REF ...", what))
	}
	cfg, err := config.Load()
	if err != nil {
		return fail(err)
	}
	a := app.New(cfg, all.Registry(), config.StateDir(), nil)
	defer a.Catalog.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	inv := a.Scan(ctx, app.ScanOptions{NoCache: true, SkipGit: true, Hosts: []string{app.LocalName()}})
	defer inv.Close()
	e, err := inv.Find(app.ParseRef(os.Args[1]))
	if err != nil {
		return fail(err)
	}
	switch what {
	case "rename":
		if len(os.Args) != 3 {
			return fail(fmt.Errorf("usage: hopsesh-rename REF TITLE"))
		}
		if _, err := a.Rename(ctx, inv, e, os.Args[2]); err != nil {
			return fail(err)
		}
		return 0
	}
	n := 10
	if len(os.Args) > 2 {
		fmt.Sscan(os.Args[2], &n)
	}
	p, err := a.Preview(ctx, inv, e, n)
	if err != nil {
		return fail(err)
	}
	for _, it := range p.Items {
		text := strings.Join(strings.Fields(it.Text), " ")
		if it.Role == agent.PreviewTools {
			var kinds []string
			for k, c := range it.Tools {
				kinds = append(kinds, fmt.Sprintf("%s×%d", k, c))
			}
			sort.Strings(kinds)
			text = strings.Join(kinds, " ")
		}
		fmt.Printf("%s: %s\n", it.Role, text)
	}
	if p.More {
		fmt.Println("(earlier messages)")
	}
	return 0
}

func hopsesh() int {
	if err := cli.NewRoot(os.Stdout, all.Registry()).Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		return 1
	}
	return 0
}

func TestScenarios(t *testing.T) {
	testscript.Run(t, testscript.Params{
		Dir: "testdata",
		Setup: func(env *testscript.Env) error {
			home := filepath.Join(env.WorkDir, "home")
			for _, d := range []string{home, filepath.Join(home, ".claude"), filepath.Join(home, ".codex", "sessions")} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					return err
				}
			}
			env.Setenv("HOME", home)
			env.Setenv("USERPROFILE", home)
			env.Setenv("HOPSESH_CONFIG_DIR", filepath.Join(home, "hopsesh-config"))
			env.Setenv("HOPSESH_STATE_DIR", filepath.Join(home, "hopsesh-state"))
			env.Setenv("HOPSESH_MACHINE", "here")
			env.Setenv("HOPSESH_TAILSCALE", "off")
			env.Setenv("HOPSESH_APP_RUNTIMES", "off")
			env.Setenv("FAKE_AGENT_LOG", filepath.Join(env.WorkDir, "agents.log"))
			env.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, ".gitconfig"))
			env.Setenv("GIT_AUTHOR_NAME", "Sam Doe")
			env.Setenv("GIT_AUTHOR_EMAIL", "sam@example.com")
			env.Setenv("GIT_COMMITTER_NAME", "Sam Doe")
			env.Setenv("GIT_COMMITTER_EMAIL", "sam@example.com")
			return standInsFirst(env)
		},
		Cmds: map[string]func(ts *testscript.TestScript, neg bool, args []string){
			"agent-turn":     agentTurn,
			"family-count":   familyCount,
			"result-session": resultSession,
			"account-id":     accountID,
			"at-terminal":    atTerminal,
			"claude-session": claudeSession,
			"cloud-world":    cloudWorld,
			"cloud-work":     cloudWork,
			"git-repo":       gitRepo,
			"agy-conv":       agyConv,
			"grok-conv":      grokConv,
			"wait-file":      waitFile,
		},
	})
}

// standInsFirst checks that the stand-in programs come first on the scripts' PATH (the
// folder testscript puts the TestMain programs in), so a real claude, codex, opencode or
// agy installed on this machine (~/.local/bin/agy, say) is never the one a script runs.
func standInsFirst(env *testscript.Env) error {
	first, _, _ := strings.Cut(env.Getenv("PATH"), string(os.PathListSeparator))
	for _, name := range []string{"claude", "codex", "opencode", "agy", "grok-build"} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if _, err := os.Stat(filepath.Join(first, name)); err != nil {
			return fmt.Errorf("the stand-in %s is not first on PATH (%s): %v", name, first, err)
		}
	}
	return nil
}

// grokConv writes a Grok Build session into $HOME/.grok: grok-conv [-title T] ID DIR PROMPT REPLY
func grokConv(ts *testscript.TestScript, neg bool, args []string) {
	usage := "usage: grok-conv [-title T] ID DIR PROMPT REPLY"
	var opts fakegrok.SeedOptions
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		if args[0] == "-title" && len(args) >= 2 {
			opts.Title = args[1]
			args = args[2:]
		} else {
			ts.Fatalf("%s", usage)
		}
	}
	if neg || len(args) != 4 {
		ts.Fatalf("%s", usage)
	}
	opts.CWD = args[1]
	ts.Check(fakegrok.Seed(filepath.Join(ts.Getenv("HOME"), ".grok"), args[0], opts, fakegrok.Turn{User: args[2], Assistant: args[3]}))
}

// agyConv writes an Antigravity conversation into $HOME/.gemini, as agy 1.5.30 keeps one
// (fakeagy.Write): agy-conv [-app] [-parent ID] [-format N] [-uncached] [-title T]
// [-annotation T] [-status S] ID DIR PROMPT REPLY [TOOL...] (DIR is relative to the
// script's work folder).
func agyConv(ts *testscript.TestScript, neg bool, args []string) {
	usage := "usage: agy-conv [-app] [-parent ID] [-format N] [-uncached] [-title T] [-annotation T] [-status S] ID DIR PROMPT REPLY [TOOL...]"
	if neg {
		ts.Fatalf("%s", usage)
	}
	var c fakeagy.Conversation
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		flag := args[0]
		args = args[1:]
		value := func() string {
			if len(args) == 0 {
				ts.Fatalf("%s", usage)
			}
			v := args[0]
			args = args[1:]
			return v
		}
		switch flag {
		case "-app":
			c.Store = fakeagy.App
		case "-uncached":
			c.Uncached = true
		case "-parent":
			c.Parent, c.Nesting = value(), 1
		case "-format":
			fmt.Sscan(value(), &c.StepFormat)
		case "-title":
			c.Title = value()
		case "-annotation":
			c.Annotation = value()
		case "-status":
			c.Status = value()
		default:
			ts.Fatalf("%s", usage)
		}
	}
	if len(args) < 4 {
		ts.Fatalf("%s", usage)
	}
	dir := ts.MkAbs(args[1])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		ts.Fatalf("%v", err)
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	c.ID, c.Dir = args[0], dir
	c.Turns = []fakeagy.Turn{{Prompt: args[2], Reply: args[3], Tools: args[4:]}}
	ts.Check(fakeagy.Write(filepath.Join(ts.Getenv("HOME"), ".gemini"), c))
}

// waitFile waits (up to a minute) until a file exists: wait-file FILE.
func waitFile(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: wait-file FILE")
	}
	f := ts.MkAbs(args[0])
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(f); err == nil {
			return
		}
	}
	ts.Fatalf("%s did not appear", args[0])
}

// claudeSession writes a Claude Code session: claude-session [-desktop] ID DIR TITLE
// PROMPT... (DIR is relative to the script's work folder; the prompt names a file in it).
// -desktop writes it as the Claude desktop app's Claude Code does: its entry point and the
// app's own records.
func claudeSession(ts *testscript.TestScript, neg bool, args []string) {
	desktop := len(args) > 0 && args[0] == "-desktop"
	if desktop {
		args = args[1:]
	}
	if neg || len(args) < 4 {
		ts.Fatalf("usage: claude-session [-desktop] ID DIR TITLE PROMPT...")
	}
	id, title, prompt := args[0], args[2], strings.Join(args[3:], " ")
	dir := ts.MkAbs(args[1])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		ts.Fatalf("%v", err)
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	rec := func(v map[string]any) string { b, _ := json.Marshal(v); return string(b) }
	file := filepath.Join(dir, "main.go")
	entry := "cli"
	if desktop {
		entry = "claude-desktop"
	}
	var lines []string
	if desktop {
		lines = append(lines, rec(map[string]any{"type": "mode", "mode": "default", "sessionId": id}))
	}
	lines = append(lines,
		rec(map[string]any{"type": "user", "uuid": "u1", "parentUuid": nil, "sessionId": id, "cwd": dir, "version": "2.1.284", "entrypoint": entry,
			"timestamp": "2026-10-01T10:00:00Z", "message": map[string]any{"role": "user", "content": prompt + " " + file}}),
		rec(map[string]any{"type": "assistant", "uuid": "a1", "parentUuid": "u1", "sessionId": id, "cwd": dir, "entrypoint": entry,
			"timestamp": "2026-10-01T10:00:05Z", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Edited " + file}}}}),
		rec(map[string]any{"type": "custom-title", "customTitle": title, "sessionId": id}),
	)
	if desktop {
		lines = append(lines, rec(map[string]any{"type": "agent-name", "agentName": title, "sessionId": id}))
	}
	path := filepath.Join(ts.Getenv("HOME"), ".claude", "projects", claude.Slug(dir), id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		ts.Fatalf("%v", err)
	}
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		ts.Fatalf("%v", err)
	}
}

// agentTurn appends a turn to a session the way its agent does when you keep working in
// it: agent-turn AGENT ID TEXT (claude or codex; ID may be a glob). It sets $SESSION to the
// session's file.
func agentTurn(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 3 {
		ts.Fatalf("usage: agent-turn AGENT ID TEXT")
	}
	home, id, text := ts.Getenv("HOME"), args[1], args[2]
	rec := func(v map[string]any) string { b, _ := json.Marshal(v); return string(b) }
	var pattern, line string
	switch args[0] {
	case "claude":
		pattern = filepath.Join(home, ".claude", "projects", "*", id+".jsonl")
		line = rec(map[string]any{"type": "user", "uuid": "turn-" + text, "sessionId": id, "timestamp": "2026-10-01T11:00:00Z",
			"message": map[string]any{"role": "user", "content": text}})
	case "codex":
		pattern = filepath.Join(home, ".codex", "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl")
		line = rec(map[string]any{"timestamp": "2026-10-01T11:00:00Z", "type": "response_item",
			"payload": map[string]any{"type": "message", "role": "user", "content": []any{map[string]any{"type": "input_text", "text": text}}}})
	default:
		ts.Fatalf("agent-turn: unknown agent %q", args[0])
	}
	files, _ := filepath.Glob(pattern)
	if len(files) != 1 {
		ts.Fatalf("agent-turn: %d sessions match %s", len(files), pattern)
	}
	f, err := os.OpenFile(files[0], os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		ts.Fatalf("%v", err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		ts.Fatalf("%v", err)
	}
	ts.Setenv("SESSION", files[0])
}

// cloudWorld makes a repository whose GitHub remote is a local bare repository, and a
// Claude Code cloud session on it that pushed its work to a claude/… branch: cloud-world
// DIR. It sets $CLOUDID to the session's id and $FAKE_CLOUD_DIR to the stand-in cloud.
func cloudWorld(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: cloud-world DIR")
	}
	// fakecloud runs git in this process, which scripts share: the script's own
	// environment goes in the run's variables.
	store := ts.MkAbs("cloud")
	ts.Setenv("FAKE_CLOUD_DIR", store)
	ts.Setenv("FAKE_CLAUDE_SAYS", "ok") // the user sends a message in the teleported copy
	vars := map[string]string{"FAKE_CLOUD_DIR": store}
	for _, k := range []string{"HOME", "GIT_CONFIG_GLOBAL", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		vars[k] = ts.Getenv(k)
	}
	o, err := fakecloud.NewOrigin(ts.MkAbs("origins"), "https://github.com/example/demo.git")
	ts.Check(err)
	ts.Check(o.Redirect(ts.Getenv("GIT_CONFIG_GLOBAL")))
	gitRepo(ts, false, []string{args[0], o.URL})
	dir := ts.MkAbs(args[0])
	for _, a := range [][]string{{"push", "-q", "origin", "main"}} {
		cmd := exec.Command("git", a...)
		cmd.Dir = dir
		cmd.Env = os.Environ()
		for k, v := range vars {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			ts.Fatalf("git %v: %v\n%s", a, err, out)
		}
	}
	s, err := fakecloud.Open(store).Seed(fakecloud.Session{Cloud: fakecloud.ClaudeCloud, Title: "Add rate limiting", Repo: "github.com/example/demo",
		CloneURL: o.FileURL(), Branch: "main", Code: "branch",
		Messages: []fakecloud.Message{{Role: "user", Text: "[hopsesh] add rate limiting to search"}, {Role: "assistant", Text: "On it."}}})
	ts.Check(err)
	ts.Check(fakecloud.Work(fakecloud.Proc{Vars: vars}, s.ID, false))
	ts.Setenv("CLOUDID", s.ID)
}

// cloudWork plays the cloud agent on the newest session of a cloud (cloud-work CLOUD), as
// fakecloud work does, and sets $TASKID to its id.
func cloudWork(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: cloud-work CLOUD")
	}
	vars := map[string]string{"FAKE_CLOUD_DIR": ts.Getenv("FAKE_CLOUD_DIR")}
	for _, k := range []string{"HOME", "GIT_CONFIG_GLOBAL", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
		vars[k] = ts.Getenv(k)
	}
	all, err := fakecloud.Open(vars["FAKE_CLOUD_DIR"]).List(args[0])
	ts.Check(err)
	if len(all) == 0 {
		ts.Fatalf("cloud-work: no %s session", args[0])
	}
	ts.Check(fakecloud.Work(fakecloud.Proc{Vars: vars}, all[0].ID, false))
	ts.Setenv("TASKID", all[0].ID)
}

// gitRepo makes a git repository with one commit and a remote: git-repo DIR URL.
func gitRepo(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 2 {
		ts.Fatalf("usage: git-repo DIR URL")
	}
	dir := ts.MkAbs(args[0])
	if err := os.MkdirAll(dir, 0o700); err != nil {
		ts.Fatalf("%v", err)
	}
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"remote", "add", "origin", args[1]}, {"commit", "-q", "--allow-empty", "-m", "start"}} {
		cmd := exec.Command("git", a...)
		cmd.Dir = dir
		cmd.Env = os.Environ()
		for _, k := range []string{"HOME", "GIT_CONFIG_GLOBAL", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
			cmd.Env = append(cmd.Env, k+"="+ts.Getenv(k))
		}
		if out, err := cmd.CombinedOutput(); err != nil {
			ts.Fatalf("git %v: %v\n%s", a, err, out)
		}
	}
}

// result-session reads an applied transfer's explicit destination, not a guessed id.
func resultSession(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: result-session JSON-FILE")
	}
	var result struct {
		Plan struct {
			Placement struct {
				Key struct {
					Session string `json:"session"`
				} `json:"key"`
			} `json:"placement"`
		} `json:"plan"`
	}
	b, err := os.ReadFile(ts.MkAbs(args[0]))
	ts.Check(err)
	ts.Check(json.Unmarshal(b, &result))
	if result.Plan.Placement.Key.Session == "" {
		ts.Fatalf("missing destination session in transfer result")
	}
	ts.Setenv("RETURN_ID", result.Plan.Placement.Key.Session)
}

func accountID(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: account-id JSON-FILE")
	}
	var p struct {
		ID string `json:"id"`
	}
	b, err := os.ReadFile(ts.MkAbs(args[0]))
	ts.Check(err)
	ts.Check(json.Unmarshal(b, &p))
	if p.ID == "" {
		ts.Fatalf("missing profile id")
	}
	ts.Setenv("ACCOUNT_ID", p.ID)
}

// family-count inspects the public CLI grouping contract after real transfers.
func familyCount(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 3 {
		ts.Fatalf("usage: family-count FILE FAMILIES BRANCHES")
	}
	var result struct {
		Groups []struct {
			Items []json.RawMessage `json:"items"`
		} `json:"groups"`
	}
	if err := json.Unmarshal([]byte(ts.ReadFile(args[0])), &result); err != nil {
		ts.Fatalf("%v", err)
	}
	branches := 0
	for _, g := range result.Groups {
		branches += len(g.Items)
	}
	if fmt.Sprint(len(result.Groups)) != args[1] || fmt.Sprint(branches) != args[2] {
		ts.Fatalf("got %d families / %d branches; want %s / %s", len(result.Groups), branches, args[1], args[2])
	}
}
