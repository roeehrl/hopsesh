package antigravity

import (
	"context"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

const (
	remoteControlServiceLabel = "com.google.antigravity-cli-daemon"
	remoteControlStatusWait   = 5 * time.Second
)

// PostTransferWarnings notifies the user when Antigravity's Remote Control daemon is
// running in the default ~/.gemini store: the daemon reconciles conversations/*.db only on
// startup, so newly transferred conversations will not appear in Remote Control until the
// daemon restarts.
func (m *Module) PostTransferWarnings(ctx context.Context, h agent.Host, in agent.Install, key agent.SessionKey) []string {
	if h == nil || h.Exec() == nil {
		return nil
	}
	root := in.Root(rootGemini)
	if root == "" || root != in.NativeDefaultRoot {
		return nil
	}
	if h.Facts().Binaries[binName].Path == "" {
		return nil
	}
	if key.Session != "" {
		if s, err := locate(h, in, key.Session); err == nil && s.Kind != "" {
			return nil
		}
	}
	res, err := h.Exec().Run(ctx, []string{binName, "remote-control", "status"}, agent.RunOptions{Timeout: remoteControlStatusWait})
	if err != nil || res.Code != 0 || !parseRemoteControlRunning(res.Stdout) {
		return nil
	}
	var msg string
	if h.Facts().OS == "darwin" {
		msg = "Antigravity's remote-control daemon is running and only scans new conversations on startup; to see this conversation in Remote Control, restart it with: launchctl kickstart -k gui/$(id -u)/" +
			remoteControlServiceLabel + " (or agy remote-control stop && agy remote-control start; restarting briefly disconnects active Remote Control turns)"
	} else {
		msg = "Antigravity's remote-control daemon is running and only scans new conversations on startup; to see this conversation in Remote Control, restart it with: agy remote-control stop && agy remote-control start (restarting briefly disconnects active Remote Control turns)"
	}
	return []string{msg}
}

// parseRemoteControlRunning reports whether `agy remote-control status` shows a running
// background daemon.
func parseRemoteControlRunning(stdout []byte) bool {
	running := false
	for _, raw := range strings.Split(string(stdout), "\n") {
		line := strings.ToLower(strings.TrimSpace(raw))
		if line == "" {
			continue
		}
		if strings.Contains(line, "not running") {
			return false
		}
		if (strings.Contains(line, "daemon state") || strings.Contains(line, "daemon status")) &&
			strings.Contains(line, "running") {
			running = true
		}
	}
	return running
}
