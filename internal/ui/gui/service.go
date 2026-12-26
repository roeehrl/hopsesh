// Package gui is the backend of the hopsesh desktop app (Wails v3). The frontend in
// assets/ calls these methods; every use case is the app layer's, as for the command
// line.
package gui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/appicon"
	"github.com/roeehrl/hopsesh/internal/core/audit"
	"github.com/roeehrl/hopsesh/internal/core/lnp"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/core/proc"
	"github.com/roeehrl/hopsesh/internal/core/pty"
	"github.com/roeehrl/hopsesh/internal/core/registry"
	"github.com/roeehrl/hopsesh/internal/ui/skill"
	"github.com/roeehrl/hopsesh/internal/update"
	"github.com/roeehrl/hopsesh/internal/version"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// MenuEvent carries a menu-bar command to the window ("palette", "refresh", "sessions",
// "activity", "machines", "settings", "undo-last").
const MenuEvent = "hopsesh:menu"

// App is the service bound to the frontend.
type App struct {
	Desktop DesktopShell `json:"-"`
	closing bool
	view    agentView
	// attendedBy replaces the desktop shell's answer to "is someone looking?" (tests).
	attendedBy       func() bool
	watchDone        chan struct{}
	watchOnce        sync.Once
	watchLocal       bool
	watchCancel      context.CancelFunc
	selectionReads   int
	scanCancel       context.CancelFunc
	scanRevision     atomic.Uint64
	planCancel       context.CancelFunc
	planCancelSeq    uint64
	applyCancel      context.CancelFunc
	applyCancelSeq   uint64
	desktopMu        sync.Mutex
	quick            quickState
	mu               sync.Mutex
	scanMu           sync.Mutex // serialize inventory refreshes
	scans            map[string]MachineScan
	core             *app.App // its Cfg is the saved configuration; calls work on snapshots
	cfgErr           error    // the configuration file could not be used (see StartFresh)
	inv              *app.Inventory
	historyStale     map[string]bool      // entries requiring a fresh read after History settings change; guarded by mu
	restartOK        map[string]time.Time // sessions the person agreed to restart the agent's service for (AllowServiceRestart); guarded by mu
	reviewGeneration uint64               // pending reviews are invalidated independently of borrowed active actions
	planGeneration   uint64
	pushGeneration   uint64
	actionRunning    bool      // an apply owns the published plan/connection until its deferred release
	invAt            time.Time // when inv last read the other machines and the clouds
	plan             *move.Plan
	input            move.Input
	res              *move.Result
	push             *app.Push // a push planned on another machine, its connection open
	pw               *pwBroker
	appIcons         map[agent.ID]string // installed apps' icons, read once ("" when none)
	pwOnce           sync.Once
	step             *pendingStep // the terminal step a hand-off waits for
	quitting         atomic.Bool  // the user confirmed quitting (or an update restarts the app)
	remembered       atomic.Bool  // the tabs' sessions are written down for the next launch (rememberTabs)
	termName         atomic.Value // the user's terminal app's name, for the terminal window (a string)

	endDestinationToken string // one use, tied to the latest exact return review
	endDestinationPlan  *move.Plan
	// Wails is the running application (events, clipboard, dialogs).
	Wails *application.App `json:"-"`
	// Terms are the terminal's tabs and window (not bound to the window: see terminal.go).
	Terms *Terminals `json:"-"`
	// Emitter takes the window's events when there is no Wails app (the browser tests).
	Emitter func(name string, data any) `json:"-"`
}

// Option configures service behavior before any discovery starts.
type Option func(*App)

// MemoryLimit keeps the desktop app's resident memory near what it uses: Go's collector
// otherwise lets the heap grow to twice the live data before collecting, so one large
// session read left hundreds of megabytes resident. It costs nothing while idle.
const MemoryLimit = 768 << 20

// LimitMemory applies MemoryLimit unless GOMEMLIMIT sets one.
func LimitMemory() {
	if os.Getenv("GOMEMLIMIT") == "" {
		debug.SetMemoryLimit(MemoryLimit)
	}
}

// WithoutSessionWatching lets headless fixture services publish changes explicitly.
// Desktop applications watch local session files by default.
func WithoutSessionWatching() Option { return func(a *App) { a.watchLocal = false } }

// NewApp loads the configuration for the modules in reg. A configuration an older hopsesh
// wrote is reported by Info, not returned: the window offers to start fresh.
func NewApp(reg *registry.Registry, options ...Option) *App {
	cfg, err := config.Load()
	log, _ := audit.Open(filepath.Join(config.StateDir(), "log"))
	a := &App{cfgErr: err, Terms: NewTerminals(version.Version), watchLocal: true}
	for _, option := range options {
		option(a)
	}
	a.core = app.New(cfg, reg, config.StateDir(), log)
	a.core.Skills = skill.For(a.core.Specs)
	a.core.Passwords = a.passwordFor
	a.core.Steps = a.runStep
	a.attachTerminal()
	guardReads.mu.Lock()
	guardReads.window = a // shown the copies' protection when a reading of hooks ends
	guardReads.mu.Unlock()
	return a
}

// snapshot is the app layer with a private copy of the configuration, for calls that run
// while the window changes settings.
func (a *App) snapshot() *app.App {
	a.mu.Lock()
	defer a.mu.Unlock()
	c := *a.core
	c.Cfg = a.core.Cfg.Clone()
	return &c
}

// save stores the configuration (callers hold a.mu).
func (a *App) save() error {
	if a.cfgErr != nil {
		return a.cfgErr // never overwrite a file the user has not set aside
	}
	return config.Save(a.core.Cfg)
}

// AgentDTO is one agent module.
type AgentDTO struct {
	ID            agent.ID           `json:"id"`
	Name          string             `json:"name"`
	Stability     agent.Stability    `json:"stability"`
	Enabled       bool               `json:"enabled"`
	RemoteControl bool               `json:"remoteControl"`
	Import        bool               `json:"import"`  // continued sessions go through its own importer
	Version       string             `json:"version"` // installed here ("" when not)
	Folder        string             `json:"folder"`  // its data folder here
	Tested        []string           `json:"tested"`
	Capabilities  []agent.Capability `json:"capabilities"`
	Icon          string             `json:"icon,omitempty"` // a data URL: the installed app's icon or the module's mark ("": initials)
	// Clouds are the vendor clouds the agent reaches, with what hopsesh can do there.
	Clouds []AgentCloudDTO `json:"clouds"`
	// Runtime is "app" when the agent runs from its desktop app's bundled runtime here.
	Runtime string `json:"runtime,omitempty"`
	// App is its desktop app as found here, with its version ("Antigravity 2.40.0"); ""
	// when none is.
	App string `json:"app,omitempty"`
	// Kinds are sessions hidden unless shown (voice conversations, Work threads).
	Kinds []AgentKindDTO `json:"kinds"`
	AgentFacts
}

// AgentFacts are what the window needs to know of an agent, from its module, so the
// window keeps no table of agents of its own.
type AgentFacts struct {
	Short string `json:"short"` // "Claude"
	// Local: it keeps sessions on machines (not cloud-only).
	Local bool `json:"local"`
	// Accounts: it takes account folders; InheritsSignIn: a new one keeps its sign-in
	// where the default folder does (Codex).
	Accounts       bool `json:"accounts"`
	InheritsSignIn bool `json:"inheritsSignIn"`
	// DefaultRoot is its default folder as people write it ("~/.claude").
	DefaultRoot string `json:"defaultRoot,omitempty"`
	// AppName names its desktop app ("Claude", "ChatGPT"); Desktop is how that app signs
	// in and runs sessions.
	AppName string      `json:"appName,omitempty"`
	Desktop *DesktopDTO `json:"desktop,omitempty"`
	// Tools are its columns on the Accounts screen.
	Tools []ToolDTO `json:"tools"`
	// HookReview: it runs a new hook only after the user approves it there (Codex).
	HookReview bool `json:"hookReview"`
	// Virtual: it keeps sessions in a database (agent.VirtualSessions: OpenCode), so a
	// session's path is hopsesh's anchor, not a file to show.
	Virtual bool `json:"virtual"`
	// ServiceTurns: its turns run in its background service, so quitting its tab leaves a
	// turn running (agent.Spec).
	ServiceTurns bool `json:"serviceTurns"`
	// ResumeAcrossAccounts: a session continues under another account (agent.Spec).
	ResumeAcrossAccounts bool `json:"resumeAcrossAccounts"`
	// CanStop: hopsesh can cleanly exit a live session of this agent (agent.CapStop).
	CanStop bool `json:"canStop,omitempty"`
	// RemoteControlTyped is what to type in a session to turn remote control on there.
	RemoteControlTyped string `json:"remoteControlTyped,omitempty"`
}

// DesktopDTO is agent.Desktop.
type DesktopDTO struct {
	Tool      string `json:"tool"`
	Product   string `json:"product"`
	OwnSignIn bool   `json:"ownSignIn"`
	Shared    bool   `json:"shared"`
}

// agentFacts are a module's AgentFacts on an OS.
func agentFacts(m agent.Module, goos string) AgentFacts {
	s := m.Spec()
	f := AgentFacts{Short: s.Short(), Local: s.MainRoot().Name != "", Accounts: s.Accounts != nil, AppName: appicon.Name(s.Icon.Apps),
		Tools: []ToolDTO{}, ResumeAcrossAccounts: s.ResumeAcrossAccounts, ServiceTurns: s.ServiceTurns}
	if d := s.Desktop; d != nil {
		f.Desktop = &DesktopDTO{Tool: d.Tool, Product: d.Product, OwnSignIn: d.OwnSignIn, Shared: d.Shared}
	}
	if s.Accounts != nil {
		f.InheritsSignIn = s.Accounts.InheritsSignIn
	}
	if r := s.MainRoot(); r.Name != "" {
		f.DefaultRoot = r.DefaultFor(goos)
	}
	if f.Local && agent.Has(m, agent.CapAccount) {
		f.Tools = accountTools(s)
	}
	f.HookReview = agent.ApprovesHooks(m)
	f.Virtual = agent.IsVirtual(m)
	f.CanStop = agent.Has(m, agent.CapStop)
	if rc, ok := m.(agent.RemoteControlTyper); ok {
		f.RemoteControlTyped = rc.RemoteControlInSession()
	}
	return f
}

// desktopLine names an agent's desktop app found here, with its version: the product's
// name (agent.Desktop), else the bundle's ("Antigravity"); "" when none was found.
func desktopLine(s agent.Spec, in agent.Install) string {
	d := strings.TrimRight(filepath.ToSlash(in.Desktop), "/")
	if !strings.HasSuffix(d, ".app") && !strings.HasSuffix(strings.ToLower(d), ".exe") {
		return ""
	}
	name := strings.TrimSuffix(strings.TrimSuffix(path.Base(d), ".app"), ".exe")
	if s.Desktop != nil && s.Desktop.Product != "" {
		name = s.Desktop.Product
	}
	if in.DesktopVersion != "" {
		name += " " + in.DesktopVersion
	}
	return name
}

// AgentKindDTO is a kind of session hidden by default, and whether the user shows it.
type AgentKindDTO struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Note  string `json:"note"`
	Shown bool   `json:"shown"`
}

// AgentCloudDTO is one of an agent's clouds in Settings: the cloud capabilities its
// module has (cloud-list, cloud-fetch, …), and whether its listing is partial.
type AgentCloudDTO struct {
	Name         string             `json:"name"`
	Title        string             `json:"title"`
	Capabilities []agent.Capability `json:"capabilities"`
	Partial      bool               `json:"partial"`
	Fidelity     string             `json:"fidelity"` // what comes back of a conversation
}

// Info is static information for the window.
type Info struct {
	// Companion is MyCNC Host here, which the window recommends and links to.
	Companion      app.Companion `json:"companion"`
	DesktopManaged bool          `json:"desktopManaged"`
	Version        string        `json:"version"`
	OS             string        `json:"os"` // runtime.GOOS: the window words things for its system
	Host           string        `json:"host"`
	ReposDir       string        `json:"reposDir"`
	AuditDir       string        `json:"auditDir"`
	HasHosts       bool          `json:"hasHosts"`
	ConfigError    string        `json:"configError,omitempty"`
	// ConfigNewer: a newer hopsesh wrote the configuration; the window offers to update
	// hopsesh first, and setting the file aside only as a second, confirmed choice.
	ConfigNewer bool       `json:"configNewer,omitempty"`
	Agents      []AgentDTO `json:"agents"`
	// LocalNetwork describes macOS local network privacy: gated (macOS 15+) and firstRun
	// (the prompt has probably not been answered yet).
	LocalNetwork struct {
		Gated    bool `json:"gated"`
		FirstRun bool `json:"firstRun"`
	} `json:"localNetwork"`
	UpdateCheck string `json:"updateCheck"` // "", "on" or "off"
	// Terminal is the terminal app sessions open in, by name ("iTerm2"): the window says
	// "Open in iTerm2".
	Terminal string `json:"terminal"`
	// Where is where sessions resume and steps run: here (the hopsesh Terminal window),
	// terminal (the user's terminal app) or ask.
	Where       string `json:"where"`
	SkillState  string `json:"skillState"`  // across every agent: absent | current | stale | modified | foreign | broken
	SkillPrompt string `json:"skillPrompt"` // "declined" once the user said not now
	CLIOffer    bool   `json:"cliOffer"`    // offer to link the command-line tool
	// SetupDismissed: the user closed the "Finish setting up" line.
	SetupDismissed bool `json:"setupDismissed"`
	// Layout is the window's pane layout, restored before the first paint.
	Layout LayoutDTO `json:"layout"`
	// List is how the session list shows sessions.
	List ListDTO `json:"list"`
	// Places is where each agent's sessions resume, as last chosen (by agent id: here,
	// terminal or app); an agent not listed follows Where.
	Places map[string]string `json:"places"`
	// Previews: the inspector shows the end of a session's conversation.
	Previews bool `json:"previews"`
	Receive  bool `json:"receive"` // other machines' hopsesh may send sessions here
	// SetUpIntegrations: setting hopsesh up on a machine adds its hooks and skill too.
	SetUpIntegrations bool `json:"setUpIntegrations"`
	Defaults          struct {
		MovementNotices bool   `json:"movementNotices"`
		Original        string `json:"original"`
		SyncCode        bool   `json:"syncCode"`
		PushSource      bool   `json:"pushSource"`
	} `json:"defaults"`
}

// Info returns app and machine information.
func (a *App) Info() Info { return a.info(false) }

// Bootstrap is configuration-only: integration checks cannot hold first paint.
func (a *App) Bootstrap() Info { return a.info(true) }
func (a *App) info(fast bool) Info {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	skillState := "checking"
	if !fast {
		files, bin := a.skillFiles()
		skillState = a.snapshot().Skill(ctx, files, bin).State
	}
	info := a.infoOf(ctx, fast, skillState)
	tellListMenu(info.List.GroupBy, info.List.SortBy, info.List.Density == "compact")
	return info
}

func (a *App) infoOf(ctx context.Context, fast bool, skillState string) Info {
	a.mu.Lock()
	defer a.mu.Unlock()
	cfg := a.core.Cfg
	info := Info{DesktopManaged: a.Desktop != nil, Version: version.Version, OS: runtime.GOOS, Host: app.LocalName(), ReposDir: cfg.ReposDir,
		AuditDir: filepath.Join(config.StateDir(), "log"), UpdateCheck: cfg.UpdateCheck,
		SkillState: skillState, SkillPrompt: cfg.SkillPrompt, Receive: cfg.Peer.Receive, SetUpIntegrations: cfg.Peer.SetUpIntegrations,
		SetupDismissed: cfg.SetupPrompt == "declined", Layout: layoutOf(cfg.Window, cfg.Inspector),
		List: listOf(cfg.List), Places: map[string]string{}, Previews: cfg.PreviewsOn()}
	for k, ag := range cfg.Agents {
		if ag.Place != "" {
			info.Places[k] = ag.Place
		}
	}
	if a.cfgErr != nil {
		info.ConfigError = a.cfgErr.Error()
		info.ConfigNewer = errors.Is(a.cfgErr, config.ErrNewConfig)
	}
	for _, h := range cfg.Hosts {
		info.HasHosts = info.HasHosts || h.Allowed
	}
	if fast {
		for _, m := range a.core.Reg.All() {
			s := m.Spec()
			info.Agents = append(info.Agents, AgentDTO{ID: s.ID, Name: s.Name, Stability: s.Stability, Enabled: a.core.Cfg.AgentEnabled(string(s.ID)), Capabilities: agent.Capabilities(m), Tested: s.Tested, Icon: "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(s.Icon.SVG)), AgentFacts: agentFacts(m, runtime.GOOS)})
		}
	} else {
		info.Agents = a.agentsLocked()
	}
	if !fast && cfg.CLIPrompt != "declined" {
		info.CLIOffer = cliOffer()
	}
	info.Defaults.MovementNotices = cfg.MovementNoticesOn()
	info.Defaults.Original = cfg.OriginalGuard()
	info.Defaults.SyncCode, info.Defaults.PushSource = cfg.SyncCodeOn(), cfg.PushSource
	info.LocalNetwork.Gated = lnp.Gated()
	info.LocalNetwork.FirstRun = lnp.FirstRun(config.StateDir())
	if !fast {
		if t := a.core.MyTerminal(ctx); t != nil && runtime.GOOS == "darwin" {
			info.Terminal = t.Name()
		}
	}
	info.Companion = app.DetectCompanion()
	info.Where = cfg.AppResume()
	if info.Where == config.ResumeAsk {
		info.Where = config.AppResumeDefault // the app's Resume menu is the asking
	}
	return info
}

// iconLocked pictures an agent: its installed desktop app's icon (read once, when the
// setting is on), else the module's mark, else nothing (the window shows initials).
func (a *App) iconLocked(s agent.Spec) string {
	if a.core.Cfg.AppIconsOn() {
		if a.appIcons == nil {
			a.appIcons = map[agent.ID]string{}
		}
		url, seen := a.appIcons[s.ID]
		if !seen {
			home, _ := os.UserHomeDir()
			url, _ = appicon.Find(s.Icon.Apps, home)
			a.appIcons[s.ID] = url
		}
		if url != "" {
			return url
		}
	}
	if s.Icon.SVG != "" {
		return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(s.Icon.SVG))
	}
	return ""
}

func (a *App) agentsLocked() []AgentDTO {
	var here map[agent.ID]app.AgentState
	if a.inv != nil && a.inv.Local() != nil {
		here = map[agent.ID]app.AgentState{}
		for _, st := range a.inv.Local().Agents {
			old, exists := here[st.Agent]
			if !exists || st.Install.Profile != nil && st.Install.Profile.Default || !old.Install.Present && st.Install.Present {
				here[st.Agent] = st
			}
		}
	}
	var out []AgentDTO
	for _, m := range a.core.Reg.All() {
		s := m.Spec()
		ac := a.core.Cfg.Agents[string(s.ID)]
		d := AgentDTO{ID: s.ID, Name: s.Name, Stability: s.Stability, Enabled: !ac.Disabled, RemoteControl: ac.RemoteControl,
			Import: ac.Import, Tested: s.Tested, Capabilities: agent.Capabilities(m), Icon: a.iconLocked(s), Clouds: []AgentCloudDTO{}, Kinds: []AgentKindDTO{}, AgentFacts: agentFacts(m, runtime.GOOS)}
		for _, k := range s.Kinds {
			d.Kinds = append(d.Kinds, AgentKindDTO{ID: k.ID, Name: k.Name, Note: k.Note, Shown: ac.ShowsWith([]string{k.ID}, s.KindDefaultOn)})
		}
		for _, c := range s.Clouds {
			ac := AgentCloudDTO{Name: c.Name, Title: c.Title, Capabilities: []agent.Capability{}, Fidelity: string(c.Down)}
			for _, cp := range d.Capabilities {
				if agent.IsCloudCapability(cp) {
					ac.Capabilities = append(ac.Capabilities, cp)
				}
			}
			if a.inv != nil {
				if sc := a.inv.Cloud(c.Name); sc != nil {
					ac.Partial = sc.Partial
				}
			}
			d.Clouds = append(d.Clouds, ac)
		}
		if st, ok := here[s.ID]; ok && (st.Install.Present || st.Install.Binary != "") {
			d.Version, d.Runtime, d.Folder = st.Install.Version, st.Install.Runtime, st.Install.Main()
		}
		if st, ok := here[s.ID]; ok {
			d.App = desktopLine(s, st.Install)
		}
		out = append(out, d)
	}
	return out
}

// StartFresh sets aside a configuration file an older hopsesh wrote and starts with
// defaults (machines are added again). It returns where the old file went. A file a newer
// hopsesh wrote is set aside only when the user chose that over updating (newer).
func (a *App) StartFresh(newer bool) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case errors.Is(a.cfgErr, config.ErrNewConfig):
		if !newer {
			return "", errors.New("a newer hopsesh wrote these settings: update hopsesh, or choose to set them aside")
		}
	case !errors.Is(a.cfgErr, config.ErrOldConfig):
		return "", errors.New("the configuration is in use; nothing to set aside")
	}
	old, err := config.SetAside()
	if err != nil {
		return "", err
	}
	cfg, err := config.Load()
	if err != nil {
		return old, err
	}
	a.core.Cfg, a.cfgErr = cfg, nil
	return old, nil
}

// SetUpdateCheck records whether the app may look for new releases once a day.
func (a *App) SetUpdateCheck(on bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.core.Cfg.UpdateCheck = map[bool]string{true: "on", false: "off"}[on]
	return a.save()
}

// UpdateDTO is the result of an update check.
type UpdateDTO struct {
	Latest string `json:"latest"`
	Newer  bool   `json:"newer"`
	URL    string `json:"url"`
	// CanInstall: this app can install the update itself (a release build, not managed by
	// a package manager); otherwise the window offers the release page.
	CanInstall bool `json:"canInstall"`
}

// canInstall reports whether this app updates itself.
func canInstall() bool {
	t, err := update.Current()
	if err != nil || t.Kind == update.KindCLI || update.PublicKey == "" {
		return false
	}
	who, _ := update.ManagedBy()
	return who == ""
}

// InstallUpdate downloads the newest release, verifies it (release signature and
// checksum; on macOS also the same Apple developer and notarization), installs it over
// this app, opens the new version and quits this one.
func (a *App) InstallUpdate() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	rel, err := update.Latest(ctx)
	if err != nil {
		return fmt.Errorf("could not check for updates: %w", err)
	}
	if !update.Newer(rel.Version, version.Version) {
		return errors.New("this is already the newest version")
	}
	t, err := update.Install(ctx, rel)
	if err != nil {
		return err
	}
	a.core.Audit.Write(audit.Entry{Action: "update", Detail: map[string]any{"from": version.Version, "to": rel.Version, "what": string(t.Kind)}})
	// Before the new version starts: it reopens these tabs.
	a.rememberTabs(true)
	if err := update.Relaunch(t); err != nil {
		a.remembered.Store(false) // quitting later writes them down again, as a quit
		return fmt.Errorf("installed hopsesh %s; quit and reopen the app to use it (%w)", rel.Version, err)
	}
	if a.Wails != nil {
		a.quitting.Store(true) // the window asked about running tabs before installing
		go func() { time.Sleep(300 * time.Millisecond); a.Wails.Quit() }()
	}
	return nil
}

// LatestRelease is a user-requested check: always fetch now, regardless of the daily
// check's opt-in or cached result, and report failures to the window.
func (a *App) LatestRelease() (*UpdateDTO, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rel, err := update.Latest(ctx)
	if err != nil {
		return nil, fmt.Errorf("could not check for updates: %w", err)
	}
	return &UpdateDTO{Latest: rel.Version, URL: rel.URL, Newer: update.Newer(rel.Version, version.Version), CanInstall: canInstall()}, nil
}

// CheckUpdate looks for a newer release, at most once a day, and only when allowed.
func (a *App) CheckUpdate() (*UpdateDTO, error) {
	a.mu.Lock()
	on := a.core.Cfg.UpdateCheck == "on"
	a.mu.Unlock()
	if !on {
		return &UpdateDTO{}, nil
	}
	stamp := filepath.Join(config.StateDir(), "update-check.json")
	var last struct {
		At  time.Time `json:"at"`
		DTO UpdateDTO `json:"result"`
	}
	if b, err := os.ReadFile(stamp); err == nil && json.Unmarshal(b, &last) == nil && time.Since(last.At) < 24*time.Hour {
		last.DTO.Newer = update.Newer(last.DTO.Latest, version.Version)
		last.DTO.CanInstall = canInstall()
		return &last.DTO, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	rel, err := update.Latest(ctx)
	if err != nil {
		return &UpdateDTO{}, nil // quiet: offline or nothing published
	}
	last.At, last.DTO = time.Now(), UpdateDTO{Latest: rel.Version, URL: rel.URL, Newer: update.Newer(rel.Version, version.Version), CanInstall: canInstall()}
	if b, err := json.Marshal(last); err == nil {
		_ = os.WriteFile(stamp, b, 0o600)
	}
	return &last.DTO, nil
}

// OpenURL opens a web page in the default browser: hopsesh's release pages, Tailscale's
// sign-in check for a machine, a cloud session's page, and an upstream problem a cloud
// points to.
func (a *App) OpenURL(url string) error {
	if !strings.HasPrefix(url, "https://github.com/"+update.Repo+"/") && !strings.HasPrefix(url, "https://login.tailscale.com/") && !cloudPage(a.snapshot(), url) && !a.listedPage(url) && !handoffPage(url) {
		return errors.New("only hopsesh release pages, Tailscale sign-in and cloud sessions' pages can be opened")
	}
	return openInBrowser(url)
}

// OpenConversationLink opens a clicked and confirmed transcript link. Keep this
// separate from OpenURL's allowlist for app-generated links.
func (a *App) OpenConversationLink(raw string) error {
	u, ok := pty.LinkTarget(raw)
	if !ok {
		return errors.New("only web links (http and https) can open from a conversation")
	}
	return openInBrowser(u)
}

// openInBrowser opens a web page in the default browser.
func openInBrowser(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return proc.Command("open", url).Run()
	case "windows":
		return proc.Command("rundll32", "url.dll,FileProtocolHandler", url).Run()
	}
	return proc.Command("xdg-open", url).Run()
}

// OpenLocalNetworkSettings opens System Settings at Privacy & Security, where the Local
// Network list is (macOS offers no link to the list itself).
func (a *App) OpenLocalNetworkSettings() error {
	if runtime.GOOS != "darwin" {
		return errors.New("only macOS has a Local Network setting")
	}
	return proc.Command("open", lnp.SettingsURL).Run()
}

// RetryLocalNetwork makes the next scan wait for the macOS prompt again, for someone who
// just changed the setting or wants to answer a prompt they dismissed.
func (a *App) RetryLocalNetwork() {
	lnp.ResetWait(config.StateDir()) // each scan makes new connections, so nothing else is cached
}

// CopyText puts text on the clipboard.
func (a *App) CopyText(text string) bool {
	if a.Wails == nil {
		return false
	}
	return a.Wails.Clipboard.SetText(text)
}

// ChooseFolder asks for a directory.
func (a *App) ChooseFolder(title string) (string, error) {
	if a.Wails == nil {
		return "", errors.New("no window")
	}
	return a.Wails.Dialog.OpenFile().CanChooseDirectories(true).CanChooseFiles(false).SetTitle(title).PromptForSingleSelection()
}

// SetReposDir changes the clone folder.
func (a *App) SetReposDir(dir string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.core.Cfg.ReposDir = dir
	return a.save()
}

// Shutdown closes connections and ends the terminal's tabs.
func (a *App) Shutdown() {
	a.mu.Lock()
	a.closing = true
	watchCancel := a.watchCancel
	watchDone := a.watchDone
	scanCancel := a.scanCancel
	a.mu.Unlock()
	if watchCancel != nil {
		watchCancel()
	}
	if scanCancel != nil {
		scanCancel()
	}
	if watchDone != nil {
		<-watchDone
	}
	if a.quick.cancel != nil {
		a.quick.cancel()
	}
	if a.Desktop != nil {
		a.Desktop.Stop()
	}
	if a.Terms != nil {
		a.rememberTabs(false)
		a.Terms.CloseAll()
	}
	guardReads.mu.Lock()
	if guardReads.window == a {
		guardReads.window = nil
	}
	guardReads.mu.Unlock()
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.core.Catalog != nil {
		_ = a.core.Catalog.Close()
	}
	if a.inv != nil {
		a.inv.Close()
	}
	a.closePushLocked()
}

// emit sends an event to the window (nothing without one).
func (a *App) emit(name string, data any) {
	switch {
	case a.Wails != nil:
		a.Wails.Event.Emit(name, data)
	case a.Emitter != nil:
		a.Emitter(name, data)
	}
}
