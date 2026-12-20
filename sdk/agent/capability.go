package agent

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/sdk/ir"
)

// Capability names something a module can do beyond the required interface.
type Capability string

const (
	CapLive          Capability = "live"           // LiveDetector
	CapStop          Capability = "stop"           // Stopper
	CapAccount       Capability = "account"        // AccountProber
	CapSanitize      Capability = "sanitize"       // Sanitizer: same-agent move to another account
	CapPostInstall   Capability = "post-install"   // PostInstaller
	CapRead          Capability = "read"           // Reader: a conversion source
	CapWrite         Capability = "write"          // Writer: a conversion target
	CapNativeReplay  Capability = "native-replay"  // Writer renders tool calls natively (Profile.NativeReplay)
	CapIntegrate     Capability = "integrate"      // Integrator: skill and approval rules
	CapFork          Capability = "fork"           // Resume honours ResumeOptions.Fork (Spec.Features)
	CapRemoteControl Capability = "remote-control" // Resume honours ResumeOptions.RemoteControl (Spec.Features)
	CapApp           Capability = "app"            // Resume honours ResumeOptions.App (Spec.Features)
	CapImport        Capability = "import"         // Importer: the agent converts another agent's sessions itself
	CapPreview       Capability = "preview"        // Previewer: the end of a conversation, for the app
	CapRename        Capability = "rename"         // Renamer: a new title in the agent's own data
	CapGraph         Capability = "graph"          // GraphDiscoverer: discovers and reads/writes child sub-sessions and forks
)

// LiveDetector reports which sessions are open right now.
type LiveDetector interface {
	Live(ctx context.Context, h Host, in Install, ids []SessionID) (map[SessionID]LiveInfo, error)
}

// Stopper asks an open session to end, waiting up to grace.
type Stopper interface {
	Stop(ctx context.Context, h Host, in Install, s Summary, grace time.Duration) error
}

// AppRestarter is an agent whose desktop app hopsesh may quit and reopen around a transfer
// when the app (or a companion process of it) has a session of the transfer open
// (--restart-app). The core never quits an app on its own: the person opts in.
type AppRestarter interface {
	// DesktopApp is the agent's desktop app on the machine h is, ok false where it has none
	// hopsesh can quit and reopen (not installed, or an OS hopsesh cannot drive).
	DesktopApp(h Host, in Install) (DesktopApp, bool)
}

// DesktopApp is an agent's desktop app as hopsesh quits and reopens it.
type DesktopApp struct {
	// Name is the app as the OS knows it: on macOS, quit app "<Name>" and open -a "<Name>".
	Name string `json:"name"`
	// Owns says a process is the app's own (the app, its helpers, the language server it
	// starts), from its name and command line: those end when the app quits, and a straggler
	// is stopped once the app has gone.
	Owns func(name, command string) bool `json:"-"`
	// Companion says a process is not the app's but may hold the agent's sessions open, and
	// hopsesh may stop it (and does not start it again): Antigravity's
	// agy remote-control serve. nil: none.
	Companion func(name, command string) bool `json:"-"`
}

// AccountProber identifies the login the agent uses on a machine, without reading
// credentials.
type AccountProber interface {
	Account(ctx context.Context, h Host, in Install) (Account, error)
}

// Sanitizer is the extra policy for a same-agent move to a machine signed in to another
// account (content bound to the source account is removed).
type Sanitizer interface {
	Sanitize() RewritePolicy
}

// PostInstaller runs after a session was installed (for example to make the agent index
// it).
type PostInstaller interface {
	AfterInstall(ctx context.Context, h Host, in Install, key SessionKey, p Placement) error
}

// PostTransferAdvisor is an optional module interface that returns non-blocking
// target-host notices after a session has been installed or written (for example,
// when a running background daemon indexes conversations only at startup and needs
// a restart to show newly transferred sessions).
type PostTransferAdvisor interface {
	PostTransferWarnings(ctx context.Context, h Host, in Install, key SessionKey) []string
}

// Reader lifts a session into the conversation IR, from a cursor (incremental reads for
// round trips).
type Reader interface {
	Read(ctx context.Context, h Host, in Install, s Summary, from ir.Cursor) (ir.Segment, error)
}

// Importer is the agent's own importer of another agent's sessions: it converts a native
// session file itself, an alternative to the core's conversion through Writer.
type Importer interface {
	CanImport(from ID) bool
	// Import converts the session file at path (on h's machine) into a new session of this
	// agent and returns its id. If validation fails after creation, return both its
	// id and an error so the core can adopt the file for undo without launching it.
	Import(ctx context.Context, h Host, in Install, from ID, path, cwd, title string) (SessionID, error)
}

// Writer writes IR into the agent's native format: a new session, or an append to one it
// can extend.
type Writer interface {
	Profile(in Install) ir.Profile
	Write(ctx context.Context, h Host, in Install, req ir.WriteRequest) (ir.WriteResult, error)
}

// Integrator says where the shared hopsesh skill goes for this agent, and how the agent is
// told which hopsesh commands may run without asking.
type Integrator interface {
	Integration(h Host, in Install) Integration
}

// Integration is an agent's integration points.
type Integration struct {
	SkillDir string    // folder that holds skills ("~/.claude/skills"); the skill goes in SkillDir/hopsesh
	Rules    *RuleFile // nil when the agent has no rules the core can manage
}

// Rules are hopsesh command prefixes (after the binary) by approval.
type Rules struct {
	Bin   string     // the command as the agent runs it ("hopsesh")
	Allow [][]string // run without asking: {"ls"}, {"show"}
	Ask   [][]string // ask first: {"pull"}, {"undo"}
}

// RuleFile is where an agent keeps approval rules.
type RuleFile struct {
	Path string
	// Owned: hopsesh writes the whole file (Render). Otherwise it is the agent's shared
	// settings file, edited with Merge and checked with Has.
	Owned  bool
	Render func(r Rules) []byte
	Merge  func(existing []byte, r Rules) ([]byte, error)
	Has    func(existing []byte, r Rules) bool
	Remove func(existing []byte, r Rules) ([]byte, error)
}

// Capabilities lists what a module can do, from the interfaces it implements and the
// features its Spec declares.
func Capabilities(m Module) []Capability {
	var out []Capability
	add := func(ok bool, c Capability) {
		if ok {
			out = append(out, c)
		}
	}
	_, live := m.(LiveDetector)
	_, stop := m.(Stopper)
	_, acct := m.(AccountProber)
	_, san := m.(Sanitizer)
	_, post := m.(PostInstaller)
	_, read := m.(Reader)
	w, write := m.(Writer)
	_, integ := m.(Integrator)
	_, imp := m.(Importer)
	_, preview := m.(Previewer)
	_, rename := m.(Renamer)
	_, cd := m.(DirChanger)
	_, graph := m.(GraphDiscoverer)
	_, clist := m.(CloudLister)
	_, csend := m.(CloudSender)
	_, cfetch := m.(CloudFetcher)
	_, cfollow := m.(CloudFollower)
	_, carchive := m.(CloudArchiver)
	add(live, CapLive)
	add(stop, CapStop)
	add(acct, CapAccount)
	add(san, CapSanitize)
	add(post, CapPostInstall)
	add(read, CapRead)
	add(write, CapWrite)
	add(write && w.Profile(Install{}).NativeReplay, CapNativeReplay)
	add(integ, CapIntegrate)
	add(imp, CapImport)
	add(preview, CapPreview)
	add(rename, CapRename)
	add(cd, CapChangeDir)
	add(graph, CapGraph)
	add(clist, CapCloudList)
	add(csend, CapCloudSend)
	add(cfetch, CapCloudFetch)
	add(cfollow, CapCloudFollow)
	add(carchive, CapCloudArchive)
	out = append(out, m.Spec().Features...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Has reports whether a module has a capability.
func Has(m Module, c Capability) bool {
	for _, x := range Capabilities(m) {
		if x == c {
			return true
		}
	}
	return false
}

// IsExperimental reports whether a module marks a capability experimental.
func IsExperimental(m Module, c Capability) bool {
	for _, x := range m.Spec().Experimental {
		if x == c {
			return true
		}
	}
	return false
}

// DefaultInstall resolves a Spec's roots and first binary from a machine's facts.
func DefaultInstall(s Spec, h Host) Install {
	f := h.Facts()
	in := Install{Accounts: s.Accounts, Agent: s.ID, Roots: map[string]string{}, MainRoot: s.MainRoot().Name}
	getenv := func(k string) string { return f.Env[k] }
	for _, r := range s.Roots {
		in.Roots[r.Name] = Expand(r.Locate(f.OS, getenv), f.Home, in.Roots, h.Path())
	}
	if len(s.Binaries) > 0 {
		if b, ok := f.Binaries[s.Binaries[0].Name]; ok {
			in.Binary, in.Version = b.Path, VersionOf(b.Version)
		}
	}
	if len(s.Roots) > 0 {
		if fi, err := h.FS().Stat(in.Main()); err == nil && fi.IsDir() {
			in.Present = true
		}
	}
	return in
}

// Expand replaces a leading "~" with home and "{name}" with resolved roots.
func Expand(p, home string, roots map[string]string, pa Path) string {
	if p == "~" {
		return home
	}
	if strings.HasPrefix(p, "~/") {
		p = pa.Join(home, p[2:])
	}
	for n, v := range roots {
		p = strings.ReplaceAll(p, "{"+n+"}", v)
	}
	return pa.Clean(p)
}

// VersionOf extracts a dotted version ("2.1.284") from a --version line.
func VersionOf(line string) string {
	for _, f := range strings.Fields(line) {
		f = strings.TrimPrefix(f, "v")
		if len(f) > 0 && f[0] >= '0' && f[0] <= '9' && strings.Contains(f, ".") {
			return strings.TrimRight(f, ",;)")
		}
	}
	return ""
}

// TestedWith reports whether a version matches one of the Spec's tested version prefixes.
func (s Spec) TestedWith(version string) bool {
	for _, t := range s.Tested {
		if version == t || strings.HasPrefix(version, t+".") {
			return true
		}
	}
	return false
}

// AppChecker validates an installation-specific desktop resume before it is offered or run.
type AppChecker interface {
	CheckApp(Install, SessionKey, ResumeOptions) error
}

// AppFocusVerifier rechecks ownership before a vendor focus route that could
// otherwise import a stale session ID. It is not needed for pure navigation URLs.
type AppFocusVerifier interface {
	VerifyAppFocus(context.Context, Host, Install, SessionKey) error
}

// StoreOption describes one selectable conversation store of an agent.
type StoreOption struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Note string `json:"note,omitempty"`
}

// StoreSelector is an optional module interface for agents that maintain multiple
// isolated conversation stores under one module (such as agy CLI vs Antigravity app).
type StoreSelector interface {
	SessionStoreOf(s Summary) string
	TargetStoreFor(in Install, app bool, targetStore string) string
	StoreOptions(in Install) []StoreOption
}
