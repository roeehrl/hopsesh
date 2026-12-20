package move

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
)

// appModule is an agent with a desktop app hopsesh can restart on any OS (the real
// Antigravity one is a Mac's only), and optionally a Stopper.
type appModule struct {
	agent.Module
	noApp bool
}

func (m appModule) DesktopApp(agent.Host, agent.Install) (agent.DesktopApp, bool) {
	if m.noApp {
		return agent.DesktopApp{}, false
	}
	return agent.DesktopApp{
		Name:      "Antigravity",
		Owns:      func(name, _ string) bool { return strings.HasPrefix(name, "Antigravity") },
		Companion: func(_, command string) bool { return strings.Contains(command, "agy remote-control serve") },
	}, true
}

type stoppingAppModule struct{ appModule }

func (stoppingAppModule) Stop(context.Context, agent.Host, agent.Install, agent.Summary, time.Duration) error {
	return nil
}

func gateFixture(t *testing.T, mod agent.Module, local bool) (Input, *agenttest.FakeHost) {
	t.Helper()
	h := agenttest.NewFakeHost("/home/u")
	h.PIDCommands = map[int]string{}
	for pid, p := range map[int][2]string{
		10: {"Antigravity Helper", "/Applications/Antigravity.app/Contents/Frameworks/Antigravity Helper"},
		20: {"agy", "/usr/local/bin/agy remote-control serve"},
		30: {"agy", "/usr/local/bin/agy -r 92e1cdca"},
	} {
		h.PIDs[pid], h.PIDNames[pid], h.PIDCommands[pid] = true, p[0], p[1]
	}
	m := &host.Machine{Name: "tnt-mini", Local: local}
	in := Input{Source: Side{Machine: m, Module: mod, Install: agent.Install{Agent: "antigravity"}}}
	return in, h
}

func liveNode(status string, procs ...agent.LiveProc) agent.GraphNodeSummary {
	li := agent.LiveInfo{State: agent.Live, Status: status, Procs: procs}
	for _, p := range procs {
		li.App = li.App || p.App
	}
	return agent.GraphNodeSummary{Key: agent.SessionKey{Agent: "antigravity", Session: "92e1cdca"}, Title: "InAction (Acceptance)", Live: li}
}

var (
	appProc   = agent.LiveProc{PID: 10, App: true}
	serveProc = agent.LiveProc{PID: 20}
	termProc  = agent.LiveProc{PID: 30}
)

func TestLiveChildGate(t *testing.T) {
	ctx := context.Background()
	mod := appModule{Module: antigravity.New()}
	cases := []struct {
		name        string
		mod         agent.Module
		remote      bool
		node        agent.GraphNodeSummary
		opt         Options
		want        liveChild
		warn        string // a warning that must be there ("" none)
		restart     bool
		stopSources int
	}{
		{name: "idle in the app moves with a warning", node: liveNode("idle", appProc), want: childMoves, warn: "loaded in the desktop app on tnt-mini but idle"},
		{name: "working in the app blocks and points at --restart-app", node: liveNode("working", appProc), want: childBlocks, warn: "pass --restart-app"},
		{name: "unknown state in the app blocks", node: liveNode("", appProc), want: childBlocks, warn: "pass --restart-app"},
		{name: "idle but also served to Remote Control blocks", node: liveNode("idle", appProc, serveProc), want: childBlocks, warn: "pass --restart-app"},
		{name: "idle in a terminal blocks", node: liveNode("idle", termProc), want: childBlocks},
		{name: "--restart-app frees one working in the app", node: liveNode("working", appProc, serveProc), opt: Options{RestartApp: true}, want: childMoves, warn: "ends the turn it is in the middle of", restart: true},
		{name: "--restart-app does not help a terminal", node: liveNode("idle", appProc, termProc), opt: Options{RestartApp: true}, want: childBlocks},
		{name: "--restart-app needs this machine", remote: true, node: liveNode("working", appProc), opt: Options{RestartApp: true}, want: childBlocks},
		{name: "--restart-app needs a desktop app", mod: appModule{Module: antigravity.New(), noApp: true}, node: liveNode("working", appProc), opt: Options{RestartApp: true}, want: childBlocks},
		{name: "--skip-live still skips an idle one", node: liveNode("idle", appProc), opt: Options{SkipLive: true}, want: childSkip},
		{name: "--stop-local quits one in a terminal", mod: stoppingAppModule{mod}, node: liveNode("working", termProc), opt: Options{StopLocal: true}, want: childMoves, warn: "hopsesh quits it first (--stop-local)", stopSources: 1},
		{name: "--stop-local does not quit the app", mod: stoppingAppModule{mod}, node: liveNode("working", appProc), opt: Options{StopLocal: true}, want: childBlocks, warn: "pass --restart-app"},
		{name: "--stop-local needs a Stopper", node: liveNode("working", termProc), opt: Options{StopLocal: true}, want: childBlocks},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := c.mod
			if m == nil {
				m = mod
			}
			in, h := gateFixture(t, m, !c.remote)
			p := &Plan{}
			got := liveChildGate(ctx, p, in, c.opt, h, c.node)
			if got != c.want {
				t.Fatalf("gate = %v, want %v (warnings %q)", got, c.want, p.Warnings)
			}
			all := strings.Join(p.Warnings, "\n")
			if c.warn != "" && !strings.Contains(all, c.warn) {
				t.Fatalf("warnings %q lack %q", p.Warnings, c.warn)
			}
			if c.warn == "" && len(p.Warnings) > 0 {
				t.Fatalf("unexpected warnings %q", p.Warnings)
			}
			if c.restart != (len(p.AppRestarts) == 1) {
				t.Fatalf("restarts = %+v", p.AppRestarts)
			}
			if c.restart {
				r := p.AppRestarts[0]
				if r.App != "Antigravity" || r.Machine != "tnt-mini" || len(r.AppPIDs) != 1 || r.AppPIDs[0] != 10 || len(r.Companions) != 1 || r.Companions[0] != 20 || !r.Working {
					t.Fatalf("restart = %+v", r)
				}
			}
			if len(p.StopSources) != c.stopSources {
				t.Fatalf("stopSources = %+v", p.StopSources)
			}
		})
	}
}

func TestIdleInApp(t *testing.T) {
	for _, c := range []struct {
		li   agent.LiveInfo
		want bool
	}{
		{agent.LiveInfo{State: agent.Live, App: true, Status: "idle"}, true},
		{agent.LiveInfo{State: agent.Live, App: true, Status: "idle", Procs: []agent.LiveProc{appProc}}, true},
		{agent.LiveInfo{State: agent.Live, App: true, Status: "idle", Procs: []agent.LiveProc{appProc, termProc}}, false},
		{agent.LiveInfo{State: agent.Live, App: true, Status: "working"}, false},
		{agent.LiveInfo{State: agent.Live, App: true}, false},
		{agent.LiveInfo{State: agent.Live, Status: "idle"}, false},
		{agent.LiveInfo{State: agent.Unknown, App: true, Status: "idle"}, false},
	} {
		if got := idleInApp(c.li); got != c.want {
			t.Errorf("idleInApp(%+v) = %v", c.li, got)
		}
	}
}

func TestDropHereCopyRestart(t *testing.T) {
	side := Side{Machine: &host.Machine{Name: "here", Local: true}, Module: appModule{Module: antigravity.New()}}
	app, _ := appModule{}.DesktopApp(nil, agent.Install{})
	p := &Plan{}
	p.addAppRestart(side, app, hereCopy, []int{1}, nil, false)
	p.Warnings = append(p.Warnings, restartAppNote(hereCopy, "Antigravity", false), "other")
	p.addAppRestart(side, app, `sub-session "x" (x)`, []int{2}, nil, false)
	p.dropHereCopyRestart()
	if len(p.AppRestarts) != 1 || len(p.AppRestarts[0].Sessions) != 1 || p.AppRestarts[0].Sessions[0] != `sub-session "x" (x)` {
		t.Fatalf("restarts = %+v", p.AppRestarts)
	}
	if len(p.Warnings) != 1 || p.Warnings[0] != "other" {
		t.Fatalf("warnings = %q", p.Warnings)
	}
	p2 := &Plan{}
	p2.addAppRestart(side, app, hereCopy, nil, nil, false)
	p2.dropHereCopyRestart()
	if p2.AppRestarts != nil {
		t.Fatalf("restarts = %+v", p2.AppRestarts)
	}
}

func TestApplyRefusesAPlanThatRestartsApps(t *testing.T) {
	p := &Plan{AppRestarts: []AppRestart{{App: "Antigravity"}}}
	_, err := applyPlan(context.Background(), p, Input{}, Env{})
	if err == nil || !strings.Contains(err.Error(), "--restart-app") {
		t.Fatalf("err = %v", err)
	}
}
