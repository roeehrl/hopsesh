// Package host gives the core and its agent modules access to a machine: this one, or
// another over SSH. A Machine is probed once (one round trip, generated from every
// module's Spec); For returns the agent.Host a module sees, confined to its Spec and with
// every write journaled.
package host

import (
	"context"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/repos"
	"github.com/roeehrl/hopsesh/internal/core/transport"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// FS is the core's filesystem: the module FS plus what the journal and the installer
// need.
type FS interface {
	agent.FS
	Remove(p string) error // a file or an empty folder
	Truncate(p string, size int64) error
	Chtimes(p string, t time.Time) error
	MkdirAll(p string) error
}

// Facts is what one probe learned about a machine.
type Facts struct {
	DesktopProtocols map[string]bool             `json:"desktopProtocols,omitempty"`
	Endpoint         string                      `json:"endpoint"`
	OS               string                      `json:"os"`
	Arch             string                      `json:"arch"`
	Home             string                      `json:"home"`
	Env              map[string]string           `json:"env"`
	Binaries         map[string]agent.BinaryFact `json:"binaries"`
	HasGit           bool                        `json:"hasGit"`
	// LoginSession: the answers come from hopsesh running in the user's login session
	// there, which sees what an SSH login cannot (a Mac's Keychain, its desktop apps).
	LoginSession bool `json:"loginSession,omitempty"`
}

// Machine is a place sessions live: this machine, one reached over SSH, or a snapshot
// another machine's hopsesh sent.
type Machine struct {
	Name  string
	Local bool
	Conn  *transport.Conn // nil for this machine
	Facts Facts
	Log   *slog.Logger
	// Keeper keeps the identity of a machine without hopsesh (see HopseshThere).
	Keeper Keeper

	mu   sync.Mutex
	fs   FS
	rfs  *transport.RemoteFS
	snap *memFS // a snapshot another machine's hopsesh sent (NewSnapshot)

	sqlMu     sync.Mutex
	sqlTier   string     // the remote SQL tier, once probed (sql_remote.go)
	sqlPython bool       // it has python3 (sql_remote.go)
	sqlFailed time.Time  // when the last probe failed
	sqlExec   agent.Exec // stands in for SSH in tests of the remote SQL tiers
	sqlLine   string     // the command line of hopsesh's reader there, on Windows (sql_hopsesh.go)
	sqlServe  sqlServer  // stands in for hopsesh there in tests (sql_hopsesh.go)
}

// FS returns the machine's filesystem (opening SFTP on first use for a remote machine).
func (m *Machine) FS(ctx context.Context) (FS, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fs != nil {
		return m.fs, nil
	}
	if m.Local {
		m.fs = withCompressed(localFS{})
		return m.fs, nil
	}
	r, err := m.Conn.OpenSFTP(ctx, m.Facts.OS == "windows")
	if err != nil {
		return nil, err
	}
	m.rfs = r
	m.fs = withCompressed(remoteFS{r})
	return m.fs, nil
}

// Path is the machine's path form.
func (m *Machine) Path() agent.Path { return agent.PathFor(m.Facts.OS) }

// Exec runs programs on the machine.
func (m *Machine) Exec() agent.Exec {
	if m.snap != nil {
		return snapExec{}
	}
	if m.Local {
		return localExec{}
	}
	return remoteExec{m}
}

// Procs checks and stops processes on the machine.
func (m *Machine) Procs() agent.Procs {
	if m.snap != nil {
		return snapProcs{}
	}
	if m.Local {
		return localProcs{}
	}
	return remoteProcs{m}
}

// Locks probes lock files on the machine.
func (m *Machine) Locks() agent.Locks {
	if m.snap != nil {
		return snapLocks{}
	}
	if m.Local {
		return localLocks{}
	}
	return remoteLocks{m}
}

// Close ends the machine's SFTP session and shared SSH connection.
func (m *Machine) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rfs != nil {
		_ = m.rfs.Close()
		m.rfs, m.fs = nil, nil
	}
	if m.Conn != nil {
		m.Conn.Close()
	}
}

// For returns the Host a module sees on this machine: facts limited to what its Spec
// declares, writes through w (the journal, or nil for read-only work), confined to the
// install's roots and away from its secrets.
func (m *Machine) For(ctx context.Context, s agent.Spec, in agent.Install, w Writes) (agent.Host, error) {
	in.Accounts = s.Accounts
	fsys, err := m.FS(ctx)
	if err != nil {
		return nil, err
	}
	h := &moduleHost{m: m, fs: fsys, facts: m.specFacts(s), w: w, install: in}
	if in.Profile != nil {
		h.facts.UserEnv = maps.Clone(h.facts.Env)
	}
	for _, e := range in.ProfileEnv() {
		k, v, _ := strings.Cut(e, "=")
		h.facts.Env[k] = v
	}
	if in.Agent == "" { // before Detect: nothing may be written
		return h, nil
	}
	return agent.Confine(h, s, in), nil
}

// Writes is where module writes go: the journal records how to undo each before it
// happens.
type Writes interface {
	WriteFile(fsys FS, machine, p string, b []byte, perm fs.FileMode) error
	Append(fsys FS, machine, p string, b []byte, o agent.AppendOptions) error
	Rename(fsys FS, machine, from, to string) error
}

func (m *Machine) specFacts(s agent.Spec) agent.Facts {
	f := agent.Facts{DesktopProtocols: map[string]bool{s.DesktopScheme: m.Facts.DesktopProtocols[s.DesktopScheme]}, Machine: m.Name, Local: m.Local, OS: m.Facts.OS, Arch: m.Facts.Arch, Home: m.Facts.Home,
		Env: map[string]string{}, Binaries: map[string]agent.BinaryFact{}}
	for _, k := range SpecEnv(s) {
		f.Env[k] = m.Facts.Env[k]
	}
	for _, b := range s.Binaries {
		if bf, ok := m.Facts.Binaries[b.Name]; ok {
			f.Binaries[b.Name] = bf
		}
	}
	return f
}

// SpecEnv lists the variables a Spec reads (roots and login environment).
func SpecEnv(s agent.Spec) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range s.Roots {
		for _, e := range r.Vars() {
			if !seen[e] {
				seen[e] = true
				out = append(out, e)
			}
		}
	}
	for _, e := range s.LoginEnv {
		if !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	return out
}

type moduleHost struct {
	install agent.Install
	m       *Machine
	fs      FS
	facts   agent.Facts
	w       Writes
}

func (h *moduleHost) Facts() agent.Facts { return h.facts }
func (h *moduleHost) FS() agent.FS       { return moduleFS{h} }
func (h *moduleHost) Exec() agent.Exec   { return profileExec{h.m.Exec(), h.install} }
func (h *moduleHost) Path() agent.Path   { return h.m.Path() }
func (h *moduleHost) Locks() agent.Locks { return h.m.Locks() }
func (h *moduleHost) Procs() agent.Procs { return h.m.Procs() }

// SQL makes the module's host an agent.SQLHost: the machine's database reader, which
// agent.Confine limits to the module's tables. A snapshot has none.
func (h *moduleHost) SQL() agent.SQL { return h.m.SQL() }
func (h *moduleHost) Log() *slog.Logger {
	if h.m.Log != nil {
		return h.m.Log
	}
	return slog.Default()
}

type moduleFS struct{ h *moduleHost }

func (f moduleFS) Stat(p string) (fs.FileInfo, error)             { return f.h.fs.Stat(p) }
func (f moduleFS) ReadDir(p string) ([]fs.FileInfo, error)        { return f.h.fs.ReadDir(p) }
func (f moduleFS) Open(p string) (agent.File, error)              { return f.h.fs.Open(p) }
func (f moduleFS) RealPath(p string) (string, error)              { return f.h.fs.RealPath(p) }
func (f moduleFS) ReadFile(p string, limit int64) ([]byte, error) { return f.h.fs.ReadFile(p, limit) }

// FreeSpace passes through when the machine's filesystem can tell.
func (f moduleFS) FreeSpace(p string) (int64, error) {
	if sr, ok := f.h.fs.(agent.SpaceReporter); ok {
		return sr.FreeSpace(p)
	}
	return 0, agent.ErrUnsupported
}

func (f moduleFS) WriteFile(p string, b []byte, perm fs.FileMode) error {
	if f.h.w == nil {
		return errReadOnly
	}
	return f.h.w.WriteFile(f.h.fs, f.h.m.Name, p, b, perm)
}

func (f moduleFS) Append(p string, b []byte, o agent.AppendOptions) error {
	if f.h.w == nil {
		return errReadOnly
	}
	return f.h.w.Append(f.h.fs, f.h.m.Name, p, b, o)
}

func (f moduleFS) Rename(from, to string) error {
	if f.h.w == nil {
		return errReadOnly
	}
	return f.h.w.Rename(f.h.fs, f.h.m.Name, from, to)
}

// GitProbe returns the git state of folders on the machine. excl are agent-managed
// worktree folders.
func (m *Machine) GitProbe(ctx context.Context, dirs, excl []string) ([]repos.GitState, error) {
	if len(dirs) == 0 || !m.Facts.HasGit {
		return nil, nil
	}
	if m.Local {
		return repos.ProbeLocal(ctx, dirs, excl)
	}
	if m.Facts.OS == "windows" {
		out, err := m.Conn.RunPowerShell(ctx, repos.PowerShellProbe(dirs, excl, repos.RemoteProbeTimeout))
		if err != nil {
			return nil, err
		}
		return repos.WindowsPaths(repos.ParseProbe(out, excl)), nil
	}
	script, args := repos.ProbeScript(dirs, excl, repos.RemoteProbeTimeout)
	out, err := m.Conn.RunSh(ctx, script, args[1:]...)
	if err != nil {
		return nil, err
	}
	return repos.ParseProbe(out, excl), nil
}

// profileExec pins all module subprocesses, including one-shot app servers, to this root.
type profileExec struct {
	base    agent.Exec
	install agent.Install
}

func (e profileExec) Run(ctx context.Context, argv []string, o agent.RunOptions) (agent.Result, error) {
	c := e.install.ScopeCommand(agent.Command{Argv: argv, Env: o.Env, Unset: o.Unset})
	o.Env, o.Unset = c.Env, c.Unset
	return e.base.Run(ctx, c.Argv, o)
}

// SignInsHidden reports that the machine's sign-ins may be invisible to hopsesh here, so
// a signed-out answer proves nothing. On a Mac they live in the Keychain, which a process
// started over SSH cannot read; hopsesh running in the user's login session there
// (Facts.LoginSession) sees them.
func (m *Machine) SignInsHidden() bool {
	if m.snap != nil || m.Facts.OS != "darwin" || m.Facts.LoginSession {
		return false
	}
	return !m.Local || os.Getenv("SSH_CONNECTION") != "" && os.Getenv(LoginSessionEnv) == ""
}

// LoginSessionEnv is set for hopsesh started in the user's login session (hopsesh serve
// and what it runs), where a Mac's Keychain is readable even when it was reached by SSH.
const LoginSessionEnv = "HOPSESH_LOGIN_SESSION"

// RemoteFS is the SFTP side of a machine reached over SSH (for uploads).
func (m *Machine) RemoteFS() (*transport.RemoteFS, bool) {
	if m.Local || m.snap != nil {
		return nil, false
	}
	if _, err := m.FS(context.Background()); err != nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rfs, m.rfs != nil
}

// FilesOnly is h without its database reader: a module reads a session from its files
// (the Reader's file mode), as a receiver without the agent's database does. The core uses
// it for files it staged.
func FilesOnly(h agent.Host) agent.Host { return filesOnly{h} }

type filesOnly struct{ agent.Host }
