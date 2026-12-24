package gui

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/integrate"
	"github.com/roeehrl/hopsesh/internal/core/lnp"
	"github.com/roeehrl/hopsesh/internal/core/proc"
	"github.com/roeehrl/hopsesh/internal/ui/skill"
	"github.com/roeehrl/hopsesh/internal/version"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// SettingsDTO is everything the Settings screen shows.
type SettingsDTO struct {
	Appearance       string                   `json:"appearance"`
	NoticeHooks      []app.MovementHookStatus `json:"noticeHooks"`
	NoticeHooksError string                   `json:"noticeHooksError,omitempty"`
	MovementNotices  bool                     `json:"movementNotices"` // the original is protected (block or advise)
	Original         string                   `json:"original"`        // block | advise | off
	Version          string                   `json:"version"`
	ReposDir         string                   `json:"reposDir"`
	Layout           string                   `json:"layout"` // flat | ghq
	SyncCode         bool                     `json:"syncCode"`
	PushSource       bool                     `json:"pushSource"`
	UpdateChk        string                   `json:"updateCheck"`
	AppIcons         bool                     `json:"appIcons"` // installed desktop apps' icons picture the agents
	Previews         bool                     `json:"previews"` // the inspector shows the end of a conversation
	Agents           []AgentDTO               `json:"agents"`

	CLI         integrate.CLIStatus `json:"cli"`
	CLIReady    bool                `json:"cliReady"` // the skill and hooks can run hopsesh
	Skill       app.SkillReport     `json:"skill"`
	SkillBin    string              `json:"skillBin"`
	SkillPrompt string              `json:"skillPrompt"`
	// MCP is hopsesh's MCP server in each agent's MCP settings, and MCPState the worst
	// state among the ones hopsesh edits.
	MCP      []app.MCPCopy `json:"mcp"`
	MCPState string        `json:"mcpState"`

	// SetUpIntegrations: setting hopsesh up on a machine also adds its hooks and skill.
	SetUpIntegrations bool `json:"setUpIntegrations"`

	LocalNetworkGated bool   `json:"localNetworkGated"`
	ConfigDir         string `json:"configDir"`
	StateDir          string `json:"stateDir"`
}

// skillFiles renders this build's skill for the enabled agents that keep sessions on
// machines (the skill names the clouds itself); the command line renders the same files.
func (a *App) skillFiles() (map[string][]byte, string) {
	bin := integrate.SkillBin()
	files, _ := skill.Render(skill.SpecParams(bin, version.Version, a.snapshot().Specs()))
	return files, bin
}

func ctx20() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 20*time.Second)
}

// Settings returns the current settings and integration state.
func (a *App) Settings() SettingsDTO {
	ctx, cancel := ctx20()
	defer cancel()
	files, bin := a.skillFiles()
	rep := a.snapshot().Skill(ctx, files, bin)
	hooks, hookErr := a.snapshot().NoticeHooks(ctx)
	hookProblem := ""
	if hookErr != nil {
		hookProblem = hookErr.Error()
	}
	mcp := a.snapshot().MCPStatus(ctx, app.MCPOptions{})
	a.mu.Lock()
	defer a.mu.Unlock()
	cfg := a.core.Cfg
	return SettingsDTO{MCP: mcp, MCPState: app.MCPState(mcp), Appearance: cfg.AppearanceMode(), NoticeHooks: hooks, NoticeHooksError: hookProblem, Version: version.Version, ReposDir: cfg.ReposDir, Layout: nonEmpty(cfg.Layout, "flat"),
		MovementNotices: cfg.MovementNoticesOn(), Original: cfg.OriginalGuard(), SyncCode: cfg.SyncCodeOn(), PushSource: cfg.PushSource, UpdateChk: cfg.UpdateCheck, AppIcons: cfg.AppIconsOn(), Previews: cfg.PreviewsOn(),
		Agents: a.agentsLocked(), CLI: integrate.CheckCLI().WithVersion(), CLIReady: CLIReady(integrate.CheckCLI()), Skill: rep, SkillBin: bin, SkillPrompt: cfg.SkillPrompt,
		SetUpIntegrations: cfg.Peer.SetUpIntegrations, LocalNetworkGated: lnp.Gated(), ConfigDir: config.Dir(), StateDir: config.StateDir()}
}

// SettingsInput are the settings the user can change.
type SettingsInput struct {
	// Nil preserves the current choice for callers changing unrelated settings.
	Appearance *string `json:"appearance,omitempty"`
	Original   string  `json:"original"` // block | advise | off ("" keeps the current choice)
	Layout     string  `json:"layout"`
	SyncCode   bool    `json:"syncCode"`
	PushSource bool    `json:"pushSource"`
	UpdateChk  string  `json:"updateCheck"`
	AppIcons   bool    `json:"appIcons"`
	Previews   bool    `json:"previews"`
	// SetUpIntegrations: nil keeps the current choice.
	SetUpIntegrations *bool `json:"setUpIntegrations,omitempty"`
}

// SaveSettings stores the user's choices.
func (a *App) SaveSettings(in SettingsInput) error {
	a.mu.Lock()
	before := a.core.Cfg
	err := a.saveSettingsLocked(in)
	changed := before.AppearanceMode() != a.core.Cfg.AppearanceMode()
	if err != nil {
		a.core.Cfg = before
	}
	a.mu.Unlock()
	if err == nil && changed {
		a.publishAppearance()
	}
	return err
}

func (a *App) saveSettingsLocked(in SettingsInput) error {
	if in.Appearance != nil {
		if err := config.CheckAppearance(*in.Appearance); err != nil {
			return err
		}
		a.core.Cfg.Appearance = *in.Appearance
	}
	switch in.Layout {
	case "flat", "ghq":
		a.core.Cfg.Layout = in.Layout
	}
	switch in.UpdateChk {
	case "on", "off":
		a.core.Cfg.UpdateCheck = in.UpdateChk
	}
	switch in.Original {
	case config.OriginalBlock:
		a.core.Cfg.Original = "" // the default
	case config.OriginalAdvise, config.OriginalOff:
		a.core.Cfg.Original = in.Original
	case "":
	default:
		return fmt.Errorf("original is %q: use block, advise or off", in.Original)
	}
	sync := in.SyncCode
	a.core.Cfg.SyncCode = &sync
	a.core.Cfg.PushSource = in.PushSource
	icons := in.AppIcons
	a.core.Cfg.AppIcons = &icons
	if in.SetUpIntegrations != nil {
		a.core.Cfg.Peer.SetUpIntegrations = *in.SetUpIntegrations
	}
	a.core.Cfg.Previews = nil
	if !in.Previews {
		off := false
		a.core.Cfg.Previews = &off
	}
	return a.save()
}

// SetAgent turns an agent on or off (an agent that is off is not scanned and cannot be
// moved into), and sets whether sessions continued in it turn its remote control on and
// go through its own importer.
func (a *App) SetAgent(id string, enabled, remoteControl, imp bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.core.Reg.Get(agent.ID(id)); !ok {
		return errors.New("unknown agent " + id)
	}
	if a.core.Cfg.Agents == nil {
		a.core.Cfg.Agents = map[string]config.Agent{}
	}
	ac := a.core.Cfg.Agents[id]
	ac.Disabled, ac.RemoteControl, ac.Import = !enabled, remoteControl, imp
	if ac.IsZero() {
		delete(a.core.Cfg.Agents, id)
	} else {
		a.core.Cfg.Agents[id] = ac
	}
	return a.save()
}

// SetAgentKind shows or hides one kind of an agent's sessions (Codex voice conversations,
// Work threads); the next scan lists them or leaves them out.
func (a *App) SetAgentKind(id, kind string, show bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	m, ok := a.core.Reg.Get(agent.ID(id))
	if !ok {
		return errors.New("unknown agent " + id)
	}
	if !slices.ContainsFunc(m.Spec().Kinds, func(k agent.SessionKind) bool { return k.ID == kind }) {
		return fmt.Errorf("%s has no %q sessions", m.Spec().Name, kind)
	}
	if a.core.Cfg.Agents == nil {
		a.core.Cfg.Agents = map[string]config.Agent{}
	}
	ac := a.core.Cfg.Agents[id]
	if !ac.SetShowsWith(kind, show, m.Spec().KindDefaultOn(kind)) {
		return fmt.Errorf("hopsesh has no setting for %q sessions", kind)
	}
	if ac.IsZero() {
		delete(a.core.Cfg.Agents, id)
	} else {
		a.core.Cfg.Agents[id] = ac
	}
	return a.save()
}

// cliOffer reports whether to offer linking the command-line tool (the app has one and
// nothing is linked yet).
func cliOffer() bool {
	if _, err := integrate.AppCLI(); err != nil {
		return false
	}
	return integrate.CheckCLI().State == integrate.CLIMissing
}

// InstallCLI links the hopsesh command into ~/.local/bin.
func (a *App) InstallCLI(force bool) (integrate.CLIStatus, error) {
	return integrate.InstallCLI(force)
}

// UninstallCLI removes the link the app made (and its PATH block).
func (a *App) UninstallCLI() (integrate.CLIStatus, error) {
	err := integrate.UninstallCLI()
	return integrate.CheckCLI(), err
}

// AddCLIToPath adds ~/.local/bin to the login shell's PATH (only on the user's click).
func (a *App) AddCLIToPath() (string, error) {
	return integrate.AddToPath()
}

// InstallSkill installs or updates the hopsesh skill in every installed agent, the same
// files in each; addRules also adds each agent's approval rules (read-only commands run
// without asking, moves always ask).
func (a *App) InstallSkill(force, addRules bool) (app.SkillReport, error) {
	if err := requireCLI(); err != nil {
		return app.SkillReport{}, err
	}
	ctx, cancel := ctx20()
	defer cancel()
	files, bin := a.skillFiles()
	rep, err := a.snapshot().InstallSkill(ctx, files, version.Version, bin, force, addRules)
	if err == nil {
		a.mu.Lock()
		a.core.Cfg.SkillPrompt = ""
		_ = a.save()
		a.mu.Unlock()
	}
	return rep, err
}

// RemoveSkill removes every copy of the skill and the approval rules.
func (a *App) RemoveSkill(force bool) (app.SkillReport, error) {
	ctx, cancel := ctx20()
	defer cancel()
	files, bin := a.skillFiles()
	core := a.snapshot()
	err := core.RemoveSkill(ctx, files, bin, force)
	return core.Skill(ctx, files, bin), err
}

// InstallMCP adds hopsesh's MCP server to every installed agent's MCP settings, or
// updates it; force replaces an entry named hopsesh that starts something else. The
// copies say what happened to each, also when some could not be changed.
func (a *App) InstallMCP(force bool) ([]app.MCPCopy, error) {
	if err := requireCLI(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	core := a.snapshot()
	copies, err := core.MCPInstall(ctx, app.MCPOptions{Force: force})
	if len(copies) > 0 {
		err = errors.Join(err, core.MCPAddWithOwnCommands(ctx, copies))
	}
	return copies, err
}

// RemoveMCP takes hopsesh's MCP server out of every installed agent's MCP settings.
func (a *App) RemoveMCP(force bool) ([]app.MCPCopy, error) {
	ctx, cancel := ctx20()
	defer cancel()
	return a.snapshot().MCPRemove(ctx, app.MCPOptions{Force: force})
}

// SkillPreview returns the SKILL.md this build installs.
func (a *App) SkillPreview() (string, error) {
	files, _ := a.skillFiles()
	b, ok := files["SKILL.md"]
	if !ok {
		return "", errors.New("the skill did not render")
	}
	return string(b), nil
}

// DismissSkillOffer stops the app from offering the skill (it stays in Settings).
func (a *App) DismissSkillOffer() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.core.Cfg.SkillPrompt = "declined"
	return a.save()
}

// DismissCLIOffer stops the app from offering to link the command-line tool.
func (a *App) DismissCLIOffer() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.core.Cfg.CLIPrompt = "declined"
	return a.save()
}

// DismissSetup stops the app from showing its "Finish setting up" line; each step stays
// in Machines and Settings.
func (a *App) DismissSetup() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.core.Cfg.SetupPrompt = "declined"
	return a.save()
}

// Reveal shows a file or folder in Finder, Explorer or the system file manager.
func (a *App) Reveal(path string) error {
	if path == "" {
		return errors.New("no path")
	}
	path = filepath.Clean(path)
	switch runtime.GOOS {
	case "darwin":
		return proc.Command("open", "-R", path).Run()
	case "windows":
		// Explorer exits with 1 even when it opened the window.
		var exit *exec.ExitError
		if err := proc.Command("explorer", "/select,", path).Run(); err != nil && !(errors.As(err, &exit) && exit.ExitCode() == 1) {
			return err
		}
		return nil
	}
	return proc.Command("xdg-open", filepath.Dir(path)).Run()
}

// ErrCLIRequired starts the error the window shows as "install the command first": the
// skill tells agents to run hopsesh, and the protection hooks run it, so both need it.
const ErrCLIRequired = "cli-required: "

func requireCLI() error {
	st := integrate.CheckCLI()
	if CLIReady(st) {
		return nil
	}
	why := "the hopsesh command is not installed"
	switch st.State {
	case integrate.CLIDangling:
		why = "the hopsesh command points to an app that moved or was removed"
	}
	return errors.New(ErrCLIRequired + why + "; the skill and the protection hooks run it. Install the command first (Settings › Machines).")
}
