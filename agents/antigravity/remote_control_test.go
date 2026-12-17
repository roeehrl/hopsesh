package antigravity

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
)

func TestParseRemoteControlRunning(t *testing.T) {
	runningOut := []byte("Daemon state = running\nDaemon pid = 14035\nDaemon state = active\nLogs: /tmp/daemon.log\n")
	stoppedOut := []byte("Daemon status: not running\nInstance name: not assigned yet.\n")

	for _, tc := range []struct {
		name string
		out  []byte
		want bool
	}{
		{name: "running-macos", out: runningOut, want: true},
		{name: "status-running", out: []byte("Daemon status: running\n"), want: true},
		{name: "stopped", out: stoppedOut, want: false},
		{name: "not-running-after-running", out: []byte("Daemon state = running\nDaemon status: not running\n"), want: false},
		{name: "empty", out: nil, want: false},
		{name: "unrelated", out: []byte("agy 1.5.31\n"), want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseRemoteControlRunning(tc.out); got != tc.want {
				t.Fatalf("parseRemoteControlRunning(%q) = %v, want %v", tc.out, got, tc.want)
			}
		})
	}
}

func TestPostTransferWarnings(t *testing.T) {
	runningStdout := "Daemon state = running\nDaemon pid = 14035\nDaemon state = active\n"
	ctx := context.Background()
	cliKey := agent.SessionKey{Agent: id, Session: convMain}

	t.Run("darwin-running", func(t *testing.T) {
		fh, m, in := fixture(t)
		fh.Programs[binName] = func(argv []string, _ agent.RunOptions) agent.Result {
			if len(argv) >= 3 && argv[1] == "remote-control" && argv[2] == "status" {
				return agent.Result{Stdout: []byte(runningStdout), Code: 0}
			}
			return agent.Result{Code: 1}
		}
		got := m.PostTransferWarnings(ctx, confined(darwin{fh}, m, in), in, cliKey)
		if len(got) != 1 || !strings.Contains(got[0], "launchctl kickstart -k gui/$(id -u)/"+remoteControlServiceLabel) || !strings.Contains(got[0], "agy remote-control stop && agy remote-control start") {
			t.Fatalf("darwin warnings = %v", got)
		}
	})

	t.Run("linux-running", func(t *testing.T) {
		fh, m, in := fixture(t)
		fh.Programs[binName] = func(argv []string, _ agent.RunOptions) agent.Result {
			return agent.Result{Stdout: []byte(runningStdout), Code: 0}
		}
		got := m.PostTransferWarnings(ctx, confined(fh, m, in), in, cliKey)
		if len(got) != 1 || strings.Contains(got[0], "launchctl") || !strings.Contains(got[0], "agy remote-control stop && agy remote-control start") {
			t.Fatalf("linux warnings = %v", got)
		}
	})

	t.Run("stopped", func(t *testing.T) {
		fh, m, in := fixture(t)
		fh.Programs[binName] = func([]string, agent.RunOptions) agent.Result {
			return agent.Result{Stdout: []byte("Daemon status: not running\n"), Code: 0}
		}
		if got := m.PostTransferWarnings(ctx, confined(darwin{fh}, m, in), in, cliKey); len(got) != 0 {
			t.Fatalf("stopped warnings = %v, want nil", got)
		}
	})

	t.Run("nonzero-exit-and-exec-error", func(t *testing.T) {
		fh, m, in := fixture(t)
		fh.Programs[binName] = func([]string, agent.RunOptions) agent.Result {
			return agent.Result{Code: 1}
		}
		if got := m.PostTransferWarnings(ctx, confined(darwin{fh}, m, in), in, cliKey); len(got) != 0 {
			t.Fatalf("nonzero warnings = %v, want nil", got)
		}
		delete(fh.Programs, binName)
		if got := m.PostTransferWarnings(ctx, confined(darwin{fh}, m, in), in, cliKey); len(got) != 0 {
			t.Fatalf("exec error warnings = %v, want nil", got)
		}
	})

	t.Run("custom-gemini-dir-skipped", func(t *testing.T) {
		fh, m, _ := fixture(t)
		fh.SetEnv(envGeminiDir, "/data/gemini")
		fh.Put("/data/gemini/antigravity-cli/conversations/.keep", nil, time.Now())
		customIn, err := m.Detect(ctx, darwin{fh})
		if err != nil {
			t.Fatal(err)
		}
		called := false
		fh.Programs[binName] = func([]string, agent.RunOptions) agent.Result {
			called = true
			return agent.Result{Stdout: []byte(runningStdout), Code: 0}
		}
		if got := m.PostTransferWarnings(ctx, confined(darwin{fh}, m, customIn), customIn, cliKey); len(got) != 0 || called {
			t.Fatalf("custom gemini_dir: called=%v warnings=%v", called, got)
		}
	})

	t.Run("missing-binary-skipped", func(t *testing.T) {
		fh := agenttest.NewFakeHost(home)
		fh.Put(cliDir+"/conversations/.keep", nil, time.Now())
		m := New()
		in, err := m.Detect(ctx, darwin{fh})
		if err != nil {
			t.Fatal(err)
		}
		called := false
		fh.Programs[binName] = func([]string, agent.RunOptions) agent.Result {
			called = true
			return agent.Result{Stdout: []byte(runningStdout), Code: 0}
		}
		if got := m.PostTransferWarnings(ctx, confined(darwin{fh}, m, in), in, cliKey); len(got) != 0 || called {
			t.Fatalf("missing binary: called=%v warnings=%v", called, got)
		}
	})

	t.Run("app-store-skipped", func(t *testing.T) {
		fh, m, in := fixture(t)
		called := false
		fh.Programs[binName] = func([]string, agent.RunOptions) agent.Result {
			called = true
			return agent.Result{Stdout: []byte(runningStdout), Code: 0}
		}
		appKey := agent.SessionKey{Agent: id, Session: convApp}
		if got := m.PostTransferWarnings(ctx, confined(darwin{fh}, m, in), in, appKey); len(got) != 0 || called {
			t.Fatalf("app store: called=%v warnings=%v", called, got)
		}
	})
}
