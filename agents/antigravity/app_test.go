package antigravity

import (
	"testing"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
)

func TestDesktopAppOnlyOnAMac(t *testing.T) {
	h := agenttest.NewFakeHost("/home/u")
	if _, ok := New().DesktopApp(h, agent.Install{}); ok {
		t.Fatal("a desktop app to restart on linux")
	}
	h.SetOS("darwin")
	app, ok := New().DesktopApp(h, agent.Install{})
	if !ok || app.Name != "Antigravity" || app.Owns == nil || app.Companion == nil {
		t.Fatalf("app = %+v, %v", app, ok)
	}
	if !app.Owns("Antigravity Helper", "") || app.Owns("agy", "/usr/local/bin/agy -r x") {
		t.Fatal("Owns")
	}
}

func TestRemoteControlServe(t *testing.T) {
	for _, c := range []struct {
		name, command string
		want          bool
	}{
		{"agy", "/opt/homebrew/bin/agy remote-control serve", true},
		{"agy", "agy remote-control serve --port 0", true},
		{"node", "/usr/local/bin/agy remote-control serve", true},
		{"agy", "/usr/local/bin/agy remote-control status", false},
		{"agy", "/usr/local/bin/agy -r 92e1cdca", false},
		{"language_server", "language_server remote-control serve", false},
		{"agy", "", false},
	} {
		if got := remoteControlServe(c.name, c.command); got != c.want {
			t.Errorf("remoteControlServe(%q, %q) = %v", c.name, c.command, got)
		}
	}
}
