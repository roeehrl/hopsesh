// Package grok is the module for xAI's Grok Build desktop app. It reads and writes
// Grok Build's agent-host-daemon session store (~/.grok/agent-host-daemon/sessions/<id>/
// {session.sqlite, meta.json}) through the Host's confined SQL interface, never touching
// credentials, tokens, or the running daemon.
package grok

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Module is the Grok Build module.
type Module struct {
	mu sync.Mutex
	// familyRemaps records, for each keep-both/fork destination root ID, the old->new
	// session ID mapping learnt from the root convfile so companion files stay consistent.
	familyRemaps map[agent.SessionID]map[string]string
}

// New returns the module.
func New() *Module { return &Module{} }

var (
	_ agent.Module               = (*Module)(nil)
	_ agent.VirtualSessions      = (*Module)(nil)
	_ agent.SessionStamper       = (*Module)(nil)
	_ agent.Previewer            = (*Module)(nil)
	_ agent.Renamer              = (*Module)(nil)
	_ agent.LiveDetector         = (*Module)(nil)
	_ agent.ContextSizer         = (*Module)(nil)
	_ agent.SessionWatchProvider = (*Module)(nil)
	_ agent.HostResumer          = (*Module)(nil)
	_ agent.AccountProber        = (*Module)(nil)
	_ agent.Reader               = (*Module)(nil)
	_ agent.Writer               = (*Module)(nil)
	_ agent.WriteRecoverer       = (*Module)(nil)
	_ agent.GraphDiscoverer      = (*Module)(nil)
	_ agent.GraphReader          = (*Module)(nil)
	_ agent.GraphWriter          = (*Module)(nil)
	_ agent.NativeForkVerifier   = (*Module)(nil)
	_ agent.Materializer         = (*Module)(nil)
	_ agent.FileRewriter         = (*Module)(nil)
	_ agent.VendorInstaller      = (*Module)(nil)
	_ agent.SessionStore         = (*Module)(nil)
	_ agent.SessionCleaner       = (*Module)(nil)
	_ agent.SessionIDMinter      = (*Module)(nil)
	_ agent.DirChanger           = (*Module)(nil)
	_ agent.MovementHookIntegrator = (*Module)(nil)
	_ agent.NoticeHookProtocol   = (*Module)(nil)
	_ agent.HookTrustReporter    = (*Module)(nil)
	_ agent.Integrator           = (*Module)(nil)
)

// VirtualSessions marks Grok Build conversations as SQLite-backed sessions whose Size
// counts messages.
func (*Module) VirtualSessions() {}

// Detect resolves ~/.grok (or GROK_HOME / HOPSESH_GROK_HOME), ~/.cursor (for hooks and
// skills), and the Grok Build desktop app bundle.
func (m *Module) Detect(_ context.Context, h agent.Host) (agent.Install, error) {
	in := agent.DefaultInstall(m.Spec(), h)
	in.Present = false
	grokRoot := in.Root(rootGrok)
	if grokRoot != "" {
		if fi, err := h.FS().Stat(daemonDir(h, in)); err == nil && fi.IsDir() {
			in.Present = true
		}
		if fi, err := h.FS().Stat(sessionsDir(h, in)); err == nil && fi.IsDir() {
			in.Present = true
		}
	}
	if grokRoot != "" && h.Facts().Home != "" && h.Facts().Env[envHopseshGrok] == "" && h.Facts().Env[envGrokHome] == "" &&
		h.Path().Clean(grokRoot) == h.Path().Clean(h.Path().Join(h.Facts().Home, ".grok")) {
		in.NativeDefaultRoot = grokRoot
	}
	detectDesktop(h, &in)
	if in.Desktop != "" {
		in.Present = true
	}
	if in.Version == "" && in.DesktopVersion != "" {
		in.Version = in.DesktopVersion
	}
	if in.Version == "" && grokRoot != "" {
		if b, err := h.FS().ReadFile(h.Path().Join(daemonDir(h, in), "daemon.json"), 64<<10); err == nil {
			var dj struct {
				CursorVersion string `json:"cursorVersion"`
			}
			if json.Unmarshal(b, &dj) == nil && dj.CursorVersion != "" {
				in.Version = strings.TrimSpace(dj.CursorVersion)
			}
		}
	}
	return in, nil
}

// versionGate refuses known Grok Build versions older than minVersion. An unknown
// version (empty string) is not refused.
func versionGate(in agent.Install) error {
	if in.Version != "" && !agent.VersionAtLeast(in.Version, minVersion) {
		return &agent.VersionError{Agent: id, Have: in.Version, Blocking: true}
	}
	return nil
}

// Resume returns the desktop app launch command for o.App; Grok Build has no terminal
// session resume command.
func (m *Module) Resume(in agent.Install, key agent.SessionKey, _ agent.Placement, o agent.ResumeOptions) agent.Command {
	if !o.App {
		return agent.Command{}
	}
	if m.CheckApp(in, key, o) != nil {
		return agent.Command{}
	}
	return desktopCommand(in, key)
}

// ResumeOn validates that a session opens in the Grok Build desktop app.
func (m *Module) ResumeOn(_ context.Context, _ agent.Host, in agent.Install, key agent.SessionKey, _ agent.Placement, o agent.ResumeOptions) (agent.Command, error) {
	if !o.App {
		return agent.Command{}, fmt.Errorf("%w: Grok Build conversations open in the Grok Build desktop app", agent.ErrUnsupported)
	}
	if err := m.CheckApp(in, key, o); err != nil {
		return agent.Command{}, err
	}
	return desktopCommand(in, key), nil
}

// SessionWatchPaths narrows GUI file watchers to session and daemon metadata dirs,
// excluding noisy daemon.log writes.
func (*Module) SessionWatchPaths(in agent.Install, pa agent.Path) []string {
	root := in.Root(rootGrok)
	if root == "" {
		return nil
	}
	d := pa.Join(root, "agent-host-daemon")
	return []string{
		pa.Join(d, "sessions"),
		pa.Join(d, "data.sqlite"),
		pa.Join(d, "data.sqlite-wal"),
		pa.Join(root, "hopsesh", string(id), "sessions"),
	}
}
