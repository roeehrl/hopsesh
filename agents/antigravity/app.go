package antigravity

import (
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// desktopAppName is the desktop app as macOS knows it (quit app "Antigravity", open -a
// Antigravity).
const desktopAppName = "Antigravity"

// DesktopApp is the Antigravity desktop app, which hopsesh may quit and reopen around a
// transfer when it has one of the transfer's conversations open (--restart-app). Only on
// a Mac, the one OS where hopsesh knows the app. agy remote-control serve, which can hold
// conversations open too, is its companion: stopped, not started again (it is a launchd
// service, which starts itself again when it is set to).
func (*Module) DesktopApp(h agent.Host, _ agent.Install) (agent.DesktopApp, bool) {
	if h == nil || h.Facts().OS != "darwin" {
		return agent.DesktopApp{}, false
	}
	return agent.DesktopApp{Name: desktopAppName, Owns: appProcess, Companion: remoteControlServe}, true
}

// remoteControlServe: the process is agy's Remote Control server (agy remote-control
// serve), which holds the conversations it serves open.
func remoteControlServe(name, command string) bool {
	f := strings.Fields(command)
	if len(f) == 0 {
		return false
	}
	prog := f[0]
	if i := strings.LastIndexAny(prog, `/\`); i >= 0 {
		prog = prog[i+1:]
	}
	if prog != binName && name != binName {
		return false
	}
	for i := 1; i+1 < len(f); i++ {
		if f[i] == "remote-control" && f[i+1] == "serve" {
			return true
		}
	}
	return false
}
