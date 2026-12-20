package codex_test

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/agents/codex"
	"github.com/roeehrl/hopsesh/internal/testkit/fakecloud"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// codexNow is a Codex without `codex cloud` (removed in 0.175.0).
const codexNow = "0.179.0"

// From Codex 0.175 on a hand-off runs `codex exec --cloud --env <env> --json <brief>` (no
// --branch: the branch is named in the prompt) and reads the thread's id from its
// thread.started event; a starting diff and several attempts are refused before codex runs.
func TestSendCloudThreads(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in origin's hook needs a POSIX shell")
	}
	repo := demoRepo(t)
	dir := t.TempDir()
	h, in, argvs, _ := cloudHostAt(t, dir, map[string]string{"FAKE_CODEX_ENVS": "env_1=acme-api"}, codexNow)
	m := codex.New()
	ctx := context.Background()
	brief := agent.NotePrefix + "Fix the parser."
	sent, err := m.SendCloud(ctx, h, in, agent.SendRequest{Dir: repo, Repo: "github.com/example/demo", Branch: "hopsesh/handoff/x", Env: "env_1", Brief: brief, Title: "Fix it"})
	cs := sent.Session
	if err != nil || len(cs.Key.Session) != 36 || cs.URL != "https://chatgpt.com/codex" || cs.Branch != "hopsesh/handoff/x" || cs.Env != "env_1" ||
		cs.Attempts != 1 || cs.State != agent.CloudRunning || cs.Title != "Fix it" || sent.Run != nil {
		t.Fatalf("exec --cloud: %+v %v", cs, err)
	}
	got := (*argvs)[len(*argvs)-1]
	if !strings.HasPrefix(got, "/bin/codex exec --cloud --env env_1 --json "+brief) || strings.Contains(got, "--branch") ||
		!strings.Contains(got, "git fetch origin hopsesh/handoff/x && git checkout hopsesh/handoff/x") {
		t.Errorf("argv: %s", got)
	}
	s, err := fakecloud.Open(dir).Get(string(cs.Key.Session))
	if err != nil || s.Env != "env_1" || !strings.HasPrefix(s.Messages[0].Text, brief) {
		t.Errorf("the thread: %+v %v", s, err)
	}
	for _, r := range []agent.SendRequest{
		{Dir: repo, Repo: "github.com/example/demo", Branch: "main", Env: "env_1", Brief: brief, Code: agent.ViaStartingDiff, Diff: []byte("diff --git a/x b/x\n")},
		{Dir: repo, Repo: "github.com/example/demo", Branch: "main", Env: "env_1", Brief: brief, Attempts: 2},
	} {
		n := len(*argvs)
		if _, err := m.SendCloud(ctx, h, in, r); !errors.Is(err, agent.ErrUnsupported) || !strings.Contains(err.Error(), "0.175") || len(*argvs) != n {
			t.Errorf("%+v: %v", r, err)
		}
	}
	if _, err := m.SendCloud(ctx, h, in, agent.SendRequest{Dir: repo, Repo: "github.com/example/demo", Branch: "main", Env: "env_9", Brief: brief}); !errors.Is(err, agent.ErrNoEnvironment) {
		t.Errorf("an unknown environment: %v", err)
	}
	h, in, _, _ = cloudHostAt(t, dir, map[string]string{"FAKE_CLOUD_FAIL": "signed-out"}, codexNow)
	if _, err := m.SendCloud(ctx, h, in, agent.SendRequest{Dir: repo, Repo: "github.com/example/demo", Branch: "main", Env: "env_1", Brief: brief}); !errors.Is(err, agent.ErrSignedOut) {
		t.Errorf("signed out: %v", err)
	}
}

// A codex whose version is unknown gets the old command first; its "unrecognized subcommand"
// sends the hand-off through `codex exec --cloud`.
func TestSendCloudUnknownVersionFallsBack(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in origin's hook needs a POSIX shell")
	}
	repo := demoRepo(t)
	h, _, argvs, _ := cloudHostAt(t, t.TempDir(), nil, codexNow)
	m := codex.New()
	sent, err := m.SendCloud(context.Background(), h, agent.Install{Agent: "codex"}, agent.SendRequest{Dir: repo, Repo: "github.com/example/demo", Branch: "main", Env: "env_1",
		Brief: agent.NotePrefix + "Go on."})
	if err != nil || len(sent.Session.Key.Session) != 36 {
		t.Fatalf("%+v %v", sent, err)
	}
	all := strings.Join(*argvs, "\n")
	if !strings.Contains(all, "codex cloud exec") || !strings.Contains(all, "codex exec --cloud") {
		t.Errorf("argv: %s", all)
	}
}

// Without a list command the listing is partial: the recorded threads and tasks, in an
// unknown state, and codex is not asked.
func TestListCloudThreads(t *testing.T) {
	h, in, argvs, _ := cloudHostAt(t, t.TempDir(), nil, codexNow)
	m := codex.New()
	thread := agent.SessionID("0199a6f0-1c2d-7e3f-8a4b-5c6d7e8f9a0b")
	l, err := m.ListCloud(context.Background(), h, in, agent.CloudQuery{Known: []agent.SessionID{thread, "task_e_68f2c41a9b7c81909d3e", "not a task"}})
	if err != nil || !l.Partial || len(l.Sessions) != 2 || len(l.Errors) != 1 || l.Sessions[0].State != agent.CloudUnknown ||
		l.Sessions[0].URL != "https://chatgpt.com/codex" || l.Sessions[1].URL != "https://chatgpt.com/codex/tasks/task_e_68f2c41a9b7c81909d3e" {
		t.Fatalf("%+v %v", l, err)
	}
	if len(*argvs) != 0 {
		t.Errorf("codex was asked: %v", *argvs)
	}
	// An unknown version asks `codex cloud list`, and reads its refusal the same way.
	l, err = m.ListCloud(context.Background(), h, agent.Install{Agent: "codex"}, agent.CloudQuery{Known: []agent.SessionID{thread}})
	if err != nil || !l.Partial || len(l.Sessions) != 1 {
		t.Errorf("unknown version: %+v %v", l, err)
	}
}

// Bringing a thread or task back is refused with what was removed and what to do instead.
func TestFetchCloudThreads(t *testing.T) {
	h, in, _, _ := cloudHostAt(t, t.TempDir(), nil, codexNow)
	m := codex.New()
	ctx := context.Background()
	for _, sid := range []agent.SessionID{"0199a6f0-1c2d-7e3f-8a4b-5c6d7e8f9a0b", "task_e_68f2c41a9b7c81909d3e"} {
		_, err := m.FetchCloud(ctx, h, in, sid, agent.FetchTarget{Code: agent.ViaDiff})
		if !errors.Is(err, agent.ErrUnsupported) || !strings.Contains(err.Error(), "Codex 0.175 removed `codex cloud status`, `codex cloud diff` and `codex apply`") ||
			!strings.Contains(err.Error(), "codex resume --cloud") {
			t.Errorf("%s: %v", sid, err)
		}
	}
	// An unknown version runs `codex cloud status` and maps its refusal.
	if _, err := m.FetchCloud(ctx, h, agent.Install{Agent: "codex"}, "task_e_68f2c41a9b7c81909d3e", agent.FetchTarget{}); !errors.Is(err, agent.ErrUnsupported) ||
		!strings.Contains(err.Error(), "0.175") {
		t.Errorf("unknown version: %v", err)
	}
}

// The readiness test checks `codex exec --help` for --cloud and says, as a failed check
// that is not an error, that listing and bringing back are gone.
func TestTestCloudThreads(t *testing.T) {
	m := codex.New()
	ctx := context.Background()
	for name, in := range map[string]func(agent.Install) agent.Install{
		"0.179":   func(in agent.Install) agent.Install { return in },
		"unknown": func(agent.Install) agent.Install { return agent.Install{Agent: "codex"} },
	} {
		h, detected, argvs, _ := cloudHostAt(t, t.TempDir(), nil, codexNow)
		ct, err := m.TestCloud(ctx, h, in(detected), "codex-cloud")
		if err != nil || len(ct.Checks) != 3 || !ct.Checks[0].OK || !ct.Checks[1].OK || ct.Checks[2].OK ||
			!strings.Contains(ct.Checks[2].Text, "Codex 0.175 removed `codex cloud list`") {
			t.Fatalf("%s: %+v %v", name, ct, err)
		}
		if got := strings.Join(*argvs, "\n"); !strings.Contains(got, "/bin/codex exec --help") || strings.Contains(got, "cloud list") {
			t.Errorf("%s argv: %s", name, got)
		}
	}
	h, in, _, _ := cloudHostAt(t, t.TempDir(), map[string]string{"FAKE_CODEX_LOGIN": "none"}, codexNow)
	if _, err := m.TestCloud(ctx, h, in, "codex-cloud"); !errors.Is(err, agent.ErrSignedOut) {
		t.Errorf("not logged in: %v", err)
	}
}
