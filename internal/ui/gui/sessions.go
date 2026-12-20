package gui

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/convert"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/core/presence"
	"github.com/roeehrl/hopsesh/internal/core/proc"
	"github.com/roeehrl/hopsesh/internal/core/pty"
	"github.com/roeehrl/hopsesh/internal/core/repos"
	"github.com/roeehrl/hopsesh/internal/core/termapp"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// ProgressEvent carries the steps of a move or continuation to the window.
const ProgressEvent = "hopsesh:progress"

// ProgressDetailEvent carries structured progress updates (percent, counts, bytes) for progress bars and ETA.
const ProgressDetailEvent = "hopsesh:progress-detail"

// MachineDTO summarises one scanned machine.
type MachineDTO struct {
	Phase                string    `json:"phase,omitempty"`
	CheckedAt            time.Time `json:"checkedAt,omitempty"`
	AccountSetupRequired bool      `json:"accountSetupRequired"` // reachable remote without a persistent endpoint identity
	Name                 string    `json:"name"`
	Status               string    `json:"status"`
	Hint                 string    `json:"hint"`
	Error                string    `json:"error"`
	OS                   string    `json:"os"`
	Sessions             int       `json:"sessions"`
	Local                bool      `json:"local"`
	Agents               []string  `json:"agents"`     // "Claude Code 2.1.284"
	AgentNames           []string  `json:"agentNames"` // detected agents, without versions or duplicate profiles
	Hopsesh              string    `json:"hopsesh"`    // hopsesh's version there ("" when not installed)
	// Presence is how hopsesh works with the machine (app.Presence*; "" for this one).
	Presence string `json:"presence,omitempty"`
	// Receiving: hopsesh there runs in the login session and accepts sessions (the
	// sidebar's green mark); Newest is the newest hopsesh on your machines when this one
	// is older ("" otherwise).
	Receiving bool   `json:"receiving"`
	Newest    string `json:"newest,omitempty"`
}

// AgentOpt is an agent a session can continue in here.
type AgentOpt struct {
	ID           agent.ID `json:"id"`
	Name         string   `json:"name"`
	Experimental bool     `json:"experimental,omitempty"`
}

// EntryDTO is one session row.
type EntryDTO struct {
	Cached       bool                  `json:"cached,omitempty"`
	Relationship app.Relationship      `json:"relationship"`
	ObservedAt   time.Time             `json:"observedAt,omitempty"`
	Returns      []app.ReturnCandidate `json:"returns,omitempty"`
	Movement     *app.MovementNotice   `json:"movement,omitempty"`
	// Departure: this copy moved on (to where, and what is known there). Arrival: how it
	// came here. Guard: how this original is protected until the session moves back.
	Departure       *app.MovementNotice   `json:"departure,omitempty"`
	Arrival         *app.Arrival          `json:"arrival,omitempty"`
	Guard           *GuardDTO             `json:"guard,omitempty"`
	ContextOverflow bool                  `json:"contextOverflow,omitempty"`
	CanApp          bool                  `json:"canApp"`
	AppWhy          string                `json:"appWhy,omitempty"`
	Profile         *agent.RuntimeProfile `json:"profile,omitempty"`
	// Owner is the account that ran it, as the agent recorded it (Profile's sign-in is
	// only who is signed in to its root now).
	Owner     app.SessionOwner `json:"owner"`
	Machine   string           `json:"machine"`
	Agent     agent.ID         `json:"agent"`
	AgentName string           `json:"agentName"`
	Key       string           `json:"key"` // agent/session
	Title     string           `json:"title"`
	// TitleSource is where the title comes from: custom (renamed), live (the running
	// agent's name for it), generated (the agent's own title), prompt (the first prompt),
	// reply (the first reply) or none ("Untitled · folder").
	TitleSource string `json:"titleSource"`
	// Session is the agent's session id; Path its file on its machine; AgentVersion the
	// agent version that last wrote it.
	Session      string `json:"session"`
	Path         string `json:"path"`
	AgentVersion string `json:"agentVersion"`
	// CanRename: its agent's own title can be changed (Rename); CanPreview: the end of its
	// conversation can be shown (Preview).
	CanRename bool `json:"canRename"`
	// CanChangeDir: it can continue in another folder on its machine (Change folder…).
	CanChangeDir bool       `json:"canChangeDir"`
	CanPreview   bool       `json:"canPreview"`
	Places       []PlaceDTO `json:"places"` // where it is open on this machine, besides hopsesh's tabs
	Status       string     `json:"status"`
	Live         bool       `json:"live"`
	LastActive   string     `json:"lastActive"`
	LastPrompt   string     `json:"lastPrompt"`
	CWD          string     `json:"cwd"`
	Branch       string     `json:"branch"`
	Worktree     string     `json:"worktree"`
	MainBranch   string     `json:"mainBranch"`
	Unpushed     int        `json:"unpushed"`
	Dirty        int        `json:"dirty"`
	SizeKB       int64      `json:"sizeKB"`             // on disk (0 for an agent that counts messages)
	Messages     int64      `json:"messages,omitempty"` // its size for an agent that counts settled messages instead (OpenCode)
	Copies       []CopyDTO  `json:"copies,omitempty"`   // every copy, across machines and agents
	HereNewest   bool       `json:"hereNewest"`         // the newest copy is on this machine
	StaleHere    bool       `json:"staleHere"`          // an older copy is on this machine
	ContinueIn   []AgentOpt `json:"continueIn"`         // other agents here it can continue in
	Needs        bool       `json:"needs"`              // the agent waits for the person (an approval)
	// App names the agent's desktop app ("Claude") when that app, not a terminal, runs the
	// open session.
	App string `json:"app,omitempty"`
	// Kinds are the kinds of session it is, of those its agent hides by default (an
	// Antigravity app conversation, a Codex voice thread), as the user turned them on.
	Kinds []EntryKindDTO `json:"kinds,omitempty"`
	// RemoteControl is "on" or "off" when the open session says whether Remote Control
	// reaches it ("" when it doesn't say or isn't open); RemoteURL is its page then.
	RemoteControl     string           `json:"remoteControl,omitempty"`
	RemoteURL         string           `json:"remoteUrl,omitempty"`
	Journey           *lineage.Journey `json:"journey,omitempty"`
	CanArchiveLineage bool             `json:"canArchiveLineage"`
	LineageError      string           `json:"lineageError,omitempty"`
	History           []HopDTO         `json:"history"` // where it has been, oldest first
	// BringIn is the agent here a cloud-only module's session (Copilot's log, Amp's thread)
	// is written into by default: the one it was handed off from, else Claude Code;
	// ContinueIn then lists the others.
	BringIn *AgentOpt `json:"bringIn,omitempty"`
	// Location is "machine" or "cloud"; a cloud session's row has Cloud (Machine is the
	// cloud's name), and a session the vendor mirrors (Remote Control) has Mirror.
	Location string         `json:"location"`
	Cloud    *CloudEntryDTO `json:"cloud,omitempty"`
	Mirror   *MirrorDTO     `json:"mirror,omitempty"`
	// Subagents is the count of discovered child sub-sessions/subagents under this root.
	Subagents        int                 `json:"subagents,omitempty"`
	NativeParent     string              `json:"nativeParent,omitempty"`
	ParentSession    string              `json:"parentSession,omitempty"`
	ParentTitle      string              `json:"parentTitle,omitempty"`
	ParentKey        string              `json:"parentKey,omitempty"`
	ParentMachine    string              `json:"parentMachine,omitempty"`
	ParentEdge       string              `json:"parentEdge,omitempty"`
	TreeID           string              `json:"treeId,omitempty"`
	Forks            int                 `json:"forks,omitempty"`
	ForkDestinations []ForkDestDTO       `json:"forkDestinations,omitempty"`
	Store            string              `json:"store,omitempty"`
	StoreLabel       string              `json:"storeLabel,omitempty"`
	Stores           []agent.StoreOption `json:"stores,omitempty"`
	// Handoff are the clouds it can be handed off to (every cloud; a disabled one with its
	// reason); Hop, for a cloud session, the other clouds it can be handed on to through
	// this machine.
	Handoff []app.HandoffTarget `json:"handoff"`
	Hop     []app.HandoffTarget `json:"hop"`
}

// ForkDestDTO describes a child branch, fork, or side-session linked to a parent entry.
type ForkDestDTO struct {
	Machine    string   `json:"machine"`
	Key        string   `json:"key"`
	Title      string   `json:"title"`
	Agent      agent.ID `json:"agent"`
	AgentName  string   `json:"agentName"`
	Store      string   `json:"store,omitempty"`
	StoreLabel string   `json:"storeLabel,omitempty"`
	Kind       string   `json:"kind"` // fork | side-session
}

// EntryKindDTO is a kind of session (agent.SessionKind) a session is: its id ("app") and
// what the agent's kinds call it ("Antigravity app conversations").
type EntryKindDTO struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// kindsOf are the Spec.Kinds the session is, in the Spec's order; a kind the module does
// not declare is left out.
func kindsOf(core *app.App, e app.Entry) []EntryKindDTO {
	if len(e.Session.Kinds) == 0 {
		return nil
	}
	m, ok := core.Module(e.Agent)
	if !ok {
		return nil
	}
	var out []EntryKindDTO
	for _, k := range m.Spec().Kinds {
		if slices.Contains(e.Session.Kinds, k.ID) {
			out = append(out, EntryKindDTO{ID: k.ID, Name: k.Name})
		}
	}
	return out
}

// CopyDTO is one copy of a session, on some machine and in some agent.
type CopyDTO struct {
	Profile    *agent.RuntimeProfile `json:"profile,omitempty"`
	Machine    string                `json:"machine"`
	Agent      agent.ID              `json:"agent"`
	AgentName  string                `json:"agentName"`
	Key        string                `json:"key"` // agent/session, as EntryDTO.Key
	Local      bool                  `json:"local"`
	LeftBehind bool                  `json:"leftBehind,omitempty"` // moved on since
	Newest     bool                  `json:"newest"`
}

// HopDTO is one step of a session's history.
type HopDTO struct {
	Operation string   `json:"operation,omitempty"`
	Branch    string   `json:"branch,omitempty"`
	Loss      []string `json:"loss,omitempty"`
	When      string   `json:"when"` // RFC 3339
	What      string   `json:"what"`
}

// GroupDTO is one repository.
type GroupDTO struct {
	Name        string     `json:"name"`
	Remote      string     `json:"remote"`
	Local       string     `json:"local"`
	NoRepo      bool       `json:"noRepo"`                // not in a git checkout
	NoRemote    bool       `json:"noRemote"`              // a checkout without a remote (matched by path only)
	RepoPending bool       `json:"repoPending,omitempty"` // repository discovery has not established availability
	Entries     []EntryDTO `json:"entries"`
}

// ScanDTO is the result of a scan.
type ScanDTO struct {
	Revision      uint64       `json:"revision"`
	Cached        bool         `json:"cached,omitempty"`
	Discovering   bool         `json:"discovering,omitempty"`
	Machines      []MachineDTO `json:"machines"`
	Groups        []GroupDTO   `json:"groups"`
	ProfileCopies []GroupDTO   `json:"profileCopies,omitempty"` // other native copies when grouped by account
	Total         int          `json:"total"`
	Peers         []string     `json:"peers"`   // reached machines with hopsesh, a session here can be sent to
	Updated       string       `json:"updated"` // when the scan finished (RFC 3339)
	// Elsewhere is when the other machines and the clouds were last read (RFC 3339): the
	// same as Updated, unless only this machine was read since (RefreshHere).
	Elsewhere string     `json:"elsewhere"`
	Clouds    []CloudDTO `json:"clouds"` // the clouds hopsesh can do something with
	// Adopted are copies brought from a cloud that this scan picked up.
	Adopted []BroughtDTO `json:"adopted"`
}

// Scan reads this machine and every allowed machine, for every enabled agent.
func (a *App) Scan() (*ScanDTO, error) { return a.scanAccounts(false) }
func (a *App) scanAccounts(forceAccounts bool) (*ScanDTO, error) {
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	a.mu.Lock()
	cfgErr := a.cfgErr
	if a.closing {
		cfgErr = errors.New("app is shutting down")
	}
	a.mu.Unlock()
	if cfgErr != nil {
		return nil, cfgErr
	}
	core := a.snapshot()
	scanConfig, _ := json.Marshal([]any{core.Cfg.Hosts, core.Cfg.Agents, core.Cfg.Clouds, core.Cfg.History})
	configCurrent := func() bool {
		b, _ := json.Marshal([]any{a.core.Cfg.Hosts, a.core.Cfg.Agents, a.core.Cfg.Clouds, a.core.Cfg.History})
		return string(b) == string(scanConfig)
	}
	for _, h := range core.Cfg.Hosts {
		if h.Allowed {
			a.scanPhase(h.Name, "scanning", "")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	a.mu.Lock()
	a.scanCancel = cancel
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.scanCancel = nil; a.mu.Unlock() }()
	a.mu.Lock()
	owned := a.inv
	if owned == nil {
		owned = core.CachedInventory()
		a.inv = owned
	}
	initial := owned
	partial := owned
	reviewing := a.reviewBusyLocked()
	a.mu.Unlock()

	last := time.Time{}
	binding := a.beginTerminalBindingRead("scan")
	inv := core.Scan(ctx, app.ScanOptions{ForceAccounts: forceAccounts, Progress: func(u app.ScanUpdate) {
		if reviewing {
			return
		}
		if u.Machine != nil {
			m := *u.Machine
			u.Machine = &m
		}
		partial = app.MergeDiscovery(partial, u)
		display := partial.DetachedCopy()
		a.mu.Lock()
		if !configCurrent() || a.inv != owned || a.selectionReads > 0 || a.reviewBusyLocked() {
			a.mu.Unlock()
			return
		}
		a.inv = display
		owned = display
		a.mu.Unlock()
		if time.Since(last) >= 150*time.Millisecond || u.Complete {
			last = time.Now()
			d := scanDTO(core, display, time.Time{}, time.Time{}, presence.Table{})
			d.Revision = a.scanRevision.Add(1)
			a.publishQuick(d)
			a.emit(DiscoveryEvent, d)
		}
	}})
	for _, m := range inv.Machines {
		if !m.Local {
			a.scanPhase(m.Name, "done", scanProblem(m))
		}
	}
	now := time.Now()
	a.mu.Lock()
	if !configCurrent() || reviewing || a.inv != owned || a.selectionReads > 0 || a.reviewBusyLocked() {
		current := a.inv
		a.mu.Unlock()
		if current != initial {
			initial.Close()
		}
		inv.Close()
		d := scanDTO(core, current, now, now, presence.Table{})
		d.Discovering = false
		d.Revision = a.scanRevision.Add(1)
		return d, nil
	}
	initial.Close()
	if a.inv != nil {
		a.inv.Close()
	}
	a.inv, a.invAt, a.plan, a.res = inv, now, nil, nil
	a.historyObservedLocked(inv)
	a.closePushLocked()
	a.mu.Unlock()
	a.bindTerminalSessions(inv, binding)
	d := scanDTO(core, inv, now, now)
	d.Revision = a.scanRevision.Add(1)
	d = a.bindAdopted(d)
	a.emit(DiscoveryEvent, d)
	return d, nil
}

// bindAdopted binds the tabs that brought the copies a scan adopted (bindBring).
func (a *App) bindAdopted(d *ScanDTO) *ScanDTO {
	if a.Terms != nil {
		for _, tab := range a.Terms.Tabs() {
			for _, g := range d.Groups {
				for _, e := range g.Entries {
					if e.Machine == tab.Machine && e.Key == tab.Key && tab.Association != "Session association not confirmed" {
						r := e.Relationship
						account := ""
						if e.Profile != nil && e.Profile.Account != nil {
							account = e.Profile.Account.Email
						}
						a.Terms.setMeta(tab.ID, func(m *TabMeta) { m.Relationship = &r; m.Account = account })
					}
				}
			}
		}
	}

	a.publishQuick(d)
	for _, b := range d.Adopted {
		a.bindBring(b)
	}
	return d
}

// RefreshHere reads this machine again and keeps what the last scan found on the other
// machines and in the clouds (reading those takes SSH and the vendors' commands, so the
// window does it less often). It leaves a plan in progress alone. Before any scan it is
// local-only discovery, with no remote authentication.
func (a *App) RefreshHere() (*ScanDTO, error) {
	a.mu.Lock()
	cfgErr := a.cfgErr
	if a.closing {
		cfgErr = errors.New("app is shutting down")
	}
	a.mu.Unlock()
	if cfgErr != nil {
		return nil, cfgErr
	}
	a.scanMu.Lock()
	defer a.scanMu.Unlock()
	a.mu.Lock()
	closing := a.closing
	reviewing := a.reviewBusyLocked() || a.selectionReads > 0
	a.mu.Unlock()
	if reviewing {
		return a.ScanSnapshot(), nil
	}
	if closing {
		return nil, errors.New("app is shutting down")
	}
	core := a.snapshot()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	a.mu.Lock()
	a.scanCancel = cancel
	a.mu.Unlock()
	defer func() { a.mu.Lock(); a.scanCancel = nil; a.mu.Unlock() }()
	binding := a.beginTerminalBindingRead("scan")
	fresh := core.Scan(ctx, app.ScanOptions{Hosts: []string{app.LocalName()}})
	now := time.Now()
	a.mu.Lock()
	if core.Cfg.History != a.core.Cfg.History {
		a.mu.Unlock()
		fresh.Close()
		return a.ScanSnapshot(), nil
	}
	old := a.inv
	if old == nil {
		old = &app.Inventory{}
	}
	inv := &app.Inventory{Adopted: fresh.Adopted, Waiting: fresh.Waiting, Clouds: old.Clouds}
	inv.Machines = append(inv.Machines, fresh.Machines...)
	inv.Entries = append(inv.Entries, fresh.Entries...)
	for _, m := range old.Machines {
		if m.Local {
			if hm := m.Host(); hm != nil {
				hm.Close()
			}
		} else {
			inv.Machines = append(inv.Machines, m) // its connection stays open, as in old
		}
	}
	for _, e := range old.Entries {
		if lm := old.Machine(e.Machine); lm == nil || !lm.Local {
			inv.Entries = append(inv.Entries, e) // other machines' and the clouds'
		}
	}
	sort.SliceStable(inv.Entries, func(i, j int) bool {
		return inv.Entries[i].Session.LastActivity.After(inv.Entries[j].Session.LastActivity)
	})
	a.inv = inv
	a.historyObservedLocked(fresh)
	at := a.invAt
	a.mu.Unlock()
	a.bindTerminalSessions(inv, binding)
	d := scanDTO(core, inv, now, at)
	d.Revision = a.scanRevision.Add(1)
	return a.bindAdopted(d), nil
}

// scanDTO is an inventory for the window: updated is when it was read, elsewhere when
// the other machines and the clouds were.
func scanDTO(core *app.App, inv *app.Inventory, updated, elsewhere time.Time, tables ...presence.Table) *ScanDTO {
	out := &ScanDTO{Discovering: inv.Discovering, Total: len(inv.Entries), Machines: []MachineDTO{}, Groups: []GroupDTO{}, Peers: []string{}, Updated: updated.Format(time.RFC3339),
		Elsewhere: elsewhere.Format(time.RFC3339), Clouds: shownClouds(core, inv), Adopted: []BroughtDTO{}}
	for _, f := range inv.Adopted {
		out.Adopted = append(out.Adopted, core.Brought(f))
	}
	newest := app.NewestHopsesh(inv)
	for _, m := range inv.Machines {
		d := MachineDTO{Phase: m.Phase, CheckedAt: m.CheckedAt, Name: m.Name, Status: m.Status, Hint: m.Hint, Error: scanProblem(m), OS: m.OS, Local: m.Local, Hopsesh: m.HopseshVersion(), Presence: m.Presence, Agents: []string{},
			Receiving: core.Receiving(m)}
		if app.Behind(d.Hopsesh, newest) {
			d.Newest = newest
		}
		d.AccountSetupRequired = !m.Local && m.Status == app.StatusOK && m.Host() != nil && m.Host().Facts.Endpoint == ""
		for _, e := range inv.Entries {
			if e.Machine == m.Name {
				d.Sessions++
			}
		}
		d.Agents = agentNames(m)
		d.AgentNames = machineAgentNames(m)
		out.Machines = append(out.Machines, d)
		if !m.Local && m.Status == app.StatusOK && m.Hopsesh != "" {
			out.Peers = append(out.Peers, m.Name)
		}
	}
	targets := continueTargets(core, inv)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var table presence.Table
	if len(tables) > 0 {
		table = tables[0]
	} else {
		table, _ = presence.Snapshot(ctx)
	} // where the open sessions here run (nil: not known)
	relations := inv.Relationships()
	native := map[string]app.Entry{}
	for _, e := range inv.Entries {
		native[app.EntryIdentity(e.Machine, e.Session.Key.String())] = e
	}
	// DTO publication uses only discovered repository metadata. Filesystem/git
	// probing belongs to the collector or an explicit checkout/action request.
	for _, g := range inv.Groups(nil) {
		gd := GroupDTO{Name: g.Name, Remote: g.Remote, Local: g.Local, NoRepo: g.Identity == "", NoRemote: strings.HasPrefix(g.Identity, "local:")}
		if inv.Discovering && gd.NoRepo {
			gd.Name = "Repository details pending"
			gd.NoRepo = false
			gd.RepoPending = true
		}
		for _, it := range g.Items {
			d := entryDTO(core, inv, it, targets)
			d.Relationship = relations[app.EntryIdentity(it.Entry.Machine, it.Entry.Session.Key.String())]
			if name := core.FamilyName(d.Relationship); name != "" {
				d.Relationship.Name = name
			}
			if m := inv.Machine(d.Machine); m != nil && m.Local && d.Live {
				d.Places = placesOf(it.Entry.Live, table, os.Getpid(), appKind(it.Entry.Agent))
			}
			gd.Entries = append(gd.Entries, d)
			for _, c := range it.Copies {
				if c.Machine == it.Entry.Machine && c.Key == it.Entry.Session.Key {
					continue
				}
				e, ok := native[app.EntryIdentity(c.Machine, c.Key.String())]
				if !ok {
					continue
				}
				copy := entryDTO(core, inv, app.Item{Entry: e, Copies: it.Copies}, targets)
				copy.Relationship = relations[app.EntryIdentity(e.Machine, e.Session.Key.String())]
				if name := core.FamilyName(copy.Relationship); name != "" {
					copy.Relationship.Name = name
				}
				if m := inv.Machine(e.Machine); m != nil && m.Local && copy.Live {
					copy.Places = placesOf(e.Live, table, os.Getpid(), appKind(e.Agent))
				}
				extra := GroupDTO{Name: "No repository", NoRepo: true, Entries: []EntryDTO{copy}}
				if git := e.Git; git != nil && git.Identity != "" {
					extra.Name, extra.Remote, extra.NoRepo = repos.Name(git.Identity), git.Remote, false
					if m := inv.Machine(e.Machine); m != nil && m.Local {
						extra.Local = nonEmptyStr(git.MainWorktree, git.Toplevel)
					}
				} else if git != nil && git.IsRepo {
					extra.Name, extra.NoRepo, extra.NoRemote = filepath.Base(git.Toplevel)+" (no remote)", false, true
				} else if inv.Discovering {
					extra.Name, extra.NoRepo = "Repository details pending", false
					extra.RepoPending = true
				}
				out.ProfileCopies = append(out.ProfileCopies, extra)
			}
		}
		out.Groups = append(out.Groups, gd)
	}
	linkEntryTrees(inv, out.Groups, out.ProfileCopies)
	return out
}

func linkEntryTrees(inv *app.Inventory, groups []GroupDTO, profileCopies []GroupDTO) {
	var all []*EntryDTO
	for gi := range groups {
		for ei := range groups[gi].Entries {
			all = append(all, &groups[gi].Entries[ei])
		}
	}
	for gi := range profileCopies {
		for ei := range profileCopies[gi].Entries {
			all = append(all, &profileCopies[gi].Entries[ei])
		}
	}
	if len(all) == 0 {
		return
	}
	byFull := make(map[string]*EntryDTO, len(all))
	byTriple := make(map[string]*EntryDTO, len(all))
	byPair := make(map[string]*EntryDTO, len(all))
	for _, d := range all {
		full := d.Machine + "\x00" + d.Key
		if _, exists := byFull[full]; !exists {
			byFull[full] = d
		}
		prof := ""
		if d.Profile != nil {
			prof = d.Profile.ID
		}
		triple := d.Machine + "\x00" + string(d.Agent) + "\x00" + prof + "\x00" + d.Session
		if _, exists := byTriple[triple]; !exists {
			byTriple[triple] = d
		}
		pair := d.Machine + "\x00" + string(d.Agent) + "\x00" + d.Session
		if _, exists := byPair[pair]; !exists {
			byPair[pair] = d
		}
	}

	// Map (lineage family, branch ID) -> primary active DTO on that branch, plus
	// per-family replica lists and .hopsesh-tree.json parent edges, so cross-agent and
	// cross-store tree forks link to the active target-agent parent instead of stale or
	// source-agent copies.
	type branchKey struct{ family, branch string }
	type treeParentEdge struct {
		parentFamily string
		kind         string
		updatedAt    time.Time
	}
	isMovedOutDTO := func(d *EntryDTO) bool {
		return d != nil && d.Departure != nil && d.Departure.Status != "forked"
	}
	byBranch := map[branchKey]*EntryDTO{}
	parentBranchByKey := map[string]branchKey{}
	dtoFamily := make(map[*EntryDTO]string, len(all))
	familyDTOs := map[string][]*EntryDTO{}
	addDTOFamily := func(d *EntryDTO, fam string) {
		if d == nil || fam == "" {
			return
		}
		if dtoFamily[d] == "" {
			dtoFamily[d] = fam
		}
		if !slices.Contains(familyDTOs[fam], d) {
			familyDTOs[fam] = append(familyDTOs[fam], d)
		}
	}
	treeParentByFamily := map[string]treeParentEdge{}
	seenTreePaths := map[string]bool{}
	if inv != nil {
		for _, e := range inv.Entries {
			d := byFull[e.Machine+"\x00"+e.Session.Key.String()]
			if e.Lineage != nil && e.Lineage.Family != "" {
				addDTOFamily(d, e.Lineage.Family)
				if d != nil && e.Lineage.Branch != "" {
					bk := branchKey{e.Lineage.Family, e.Lineage.Branch}
					if prev := byBranch[bk]; prev == nil || (isMovedOutDTO(prev) && !isMovedOutDTO(d)) {
						byBranch[bk] = d
					}
					for _, br := range e.Lineage.Branches {
						if br.ID == e.Lineage.Branch && br.Parent != "" {
							parentBranchByKey[e.Machine+"\x00"+e.Session.Key.String()] = branchKey{e.Lineage.Family, br.Parent}
							break
						}
					}
				}
			}
			isLocal := e.Machine == app.LocalName()
			if !isLocal {
				if m := inv.Machine(e.Machine); m != nil && m.Local {
					isLocal = true
				}
			}
			if !e.Location.IsCloud() && isLocal && e.Session.Path != "" && !seenTreePaths[e.Session.Path] {
				seenTreePaths[e.Session.Path] = true
				if tm, err := lineage.ReadTree(host.LocalFS(), e.Session.Path); err == nil && tm != nil {
					for _, n := range tm.Nodes {
						if n.NodeFamily == "" {
							continue
						}
						for _, r := range n.Replicas {
							if r.ReplacedBy != nil || r.Key.Session == "" {
								continue
							}
							rd := byFull[e.Machine+"\x00"+r.Key.String()]
							if rd == nil {
								rd = byPair[e.Machine+"\x00"+string(r.Key.Agent)+"\x00"+string(r.Key.Session)]
							}
							addDTOFamily(rd, n.NodeFamily)
						}
						if n.ParentFamily != "" && n.ParentFamily != n.NodeFamily {
							var kind string
							switch n.Edge {
							case ir.EdgeFork:
								kind = "fork"
							case ir.EdgeSpawned:
								kind = "side-session"
							default:
								continue
							}
							if prev, ok := treeParentByFamily[n.NodeFamily]; !ok || !tm.UpdatedAt.Before(prev.updatedAt) {
								treeParentByFamily[n.NodeFamily] = treeParentEdge{
									parentFamily: n.ParentFamily,
									kind:         kind,
									updatedAt:    tm.UpdatedAt,
								}
							}
						}
					}
				}
			}
		}
	}

	bestFamilyReplica := func(fam string, child *EntryDTO) *EntryDTO {
		var best *EntryDTO
		bestScore := -1
		childProf := ""
		if child != nil && child.Profile != nil {
			childProf = child.Profile.ID
		}
		for _, c := range familyDTOs[fam] {
			if c == nil || c == child {
				continue
			}
			score := 0
			if !isMovedOutDTO(c) {
				score += 1000
			}
			if child != nil {
				if c.Machine == child.Machine {
					score += 100
				}
				if c.Agent == child.Agent {
					score += 50
				}
				cProf := ""
				if c.Profile != nil {
					cProf = c.Profile.ID
				}
				if cProf != "" && cProf == childProf {
					score += 20
				}
				if c.Store != "" && c.Store == child.Store {
					score += 10
				}
			}
			if score > bestScore {
				best = c
				bestScore = score
			}
		}
		return best
	}

	parentOf := make(map[*EntryDTO]*EntryDTO, len(all))
	parentKind := make(map[*EntryDTO]string, len(all))
	for _, d := range all {
		rawParentID := d.NativeParent
		kind := "fork"
		if rawParentID == "" {
			rawParentID = d.ParentSession
			kind = "side-session"
		}
		var parent *EntryDTO
		if rawParentID != "" {
			prof := ""
			if d.Profile != nil {
				prof = d.Profile.ID
			}
			parent = byTriple[d.Machine+"\x00"+string(d.Agent)+"\x00"+prof+"\x00"+rawParentID]
			if parent == nil {
				parent = byPair[d.Machine+"\x00"+string(d.Agent)+"\x00"+rawParentID]
			}
			if parent != nil && !isMovedOutDTO(d) && isMovedOutDTO(parent) {
				if pfam := dtoFamily[parent]; pfam != "" {
					if active := bestFamilyReplica(pfam, d); active != nil && !isMovedOutDTO(active) {
						parent = active
					}
				}
			}
		}
		if parent == nil {
			if fam := dtoFamily[d]; fam != "" {
				if tp, ok := treeParentByFamily[fam]; ok {
					parent = bestFamilyReplica(tp.parentFamily, d)
					kind = tp.kind
				}
			}
		}
		if parent == nil {
			if pb, ok := parentBranchByKey[d.Machine+"\x00"+d.Key]; ok {
				if cand := byBranch[pb]; cand != nil && cand.Agent == d.Agent && (!isMovedOutDTO(cand) || isMovedOutDTO(d)) {
					parent = cand
					kind = "fork"
				}
			}
		}
		if parent == nil || parent == d {
			continue
		}
		parentOf[d] = parent
		parentKind[d] = kind
		d.ParentMachine = parent.Machine
		d.ParentKey = parent.Key
		d.ParentTitle = parent.Title
		d.ParentEdge = kind
	}
	seenDest := map[string]bool{}
	for _, d := range all {
		parent := parentOf[d]
		if parent == nil {
			continue
		}
		if isMovedOutDTO(d) && !isMovedOutDTO(parent) {
			if fam := dtoFamily[d]; fam != "" && slices.ContainsFunc(familyDTOs[fam], func(c *EntryDTO) bool {
				return !isMovedOutDTO(c) && parentOf[c] == parent
			}) {
				continue
			}
		}
		kind := parentKind[d]
		edgeKey := parent.Machine + "\x00" + parent.Key + "\x00" + d.Machine + "\x00" + d.Key
		if !seenDest[edgeKey] {
			seenDest[edgeKey] = true
			if kind == "fork" {
				parent.Forks++
			}
			parent.ForkDestinations = append(parent.ForkDestinations, ForkDestDTO{
				Machine:    d.Machine,
				Key:        d.Key,
				Title:      d.Title,
				Agent:      d.Agent,
				AgentName:  d.AgentName,
				Store:      d.Store,
				StoreLabel: d.StoreLabel,
				Kind:       kind,
			})
		}
	}
	for _, d := range all {
		if d.Subagents == 0 && d.Forks == 0 && len(d.ForkDestinations) == 0 && d.ParentKey == "" {
			continue
		}
		cur := d
		seen := map[*EntryDTO]bool{cur: true}
		for parentOf[cur] != nil {
			next := parentOf[cur]
			if seen[next] {
				break
			}
			seen[next] = true
			cur = next
		}
		d.TreeID = app.EntryIdentity(cur.Machine, cur.Key)
	}
}

// continueTargets are the agents on this machine that can take a converted session.
func continueTargets(core *app.App, inv *app.Inventory) []AgentOpt {
	here := inv.Local()
	if here == nil {
		return nil
	}
	var out []AgentOpt
	seen := map[agent.ID]bool{}
	for _, st := range here.Agents {
		m, ok := core.Module(st.Agent)
		if seen[st.Agent] || !ok || !st.Install.Present || !agent.Has(m, agent.CapWrite) {
			continue
		}
		seen[st.Agent] = true
		out = append(out, AgentOpt{ID: st.Agent, Name: st.Name, Experimental: m.Spec().Stability == agent.Experimental})
	}
	return out
}

// titleOf is a session's title for people (titleFor, without the running agent's name).
func titleOf(s agent.Summary) string {
	t, _ := titleFor(s, "")
	return t
}

// titleFor is a session's title for people and where it comes from, without asking a
// model: the title it was given (custom), else the name the running agent gives it (live:
// the Claude app names sessions), else the agent's own title (generated: Claude Code's
// AI title, a legacy summary, Codex's thread name), else its first real prompt (prompt) or
// first reply (reply), clipped to 80 characters, else "Untitled · folder (branch)".
func titleFor(s agent.Summary, liveName string) (string, string) {
	t := strings.TrimSpace(s.Title)
	if t != "" && s.TitleSource == "custom" {
		return t, "custom"
	}
	if n := strings.TrimSpace(liveName); n != "" {
		return n, "live"
	}
	switch {
	case t != "" && (s.TitleSource == "prompt" || s.TitleSource == "reply"):
		return clipWords(t, 80), s.TitleSource
	case t != "":
		return t, nonEmpty(s.TitleSource, "generated")
	}
	if p, _, _ := strings.Cut(strings.TrimSpace(s.LastPrompt), "\n"); strings.TrimSpace(p) != "" {
		return clipWords(strings.TrimSpace(p), 80), "prompt"
	}
	untitled := "Untitled"
	if dir := strings.TrimRight(strings.ReplaceAll(s.CWD, "\\", "/"), "/"); dir != "" {
		untitled += " · " + dir[strings.LastIndex(dir, "/")+1:]
		if s.GitBranch != "" {
			untitled += " (" + s.GitBranch + ")"
		}
	}
	return untitled, "none"
}

// clipWords shortens text to at most n characters, at a word boundary when there is one
// in its second half, with "…".
func clipWords(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := string(r[:n-1])
	if i := strings.LastIndex(cut, " "); i > len(cut)/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,;:.-") + "…"
}

func entryDTO(core *app.App, inv *app.Inventory, it app.Item, targets []AgentOpt) EntryDTO {
	e, s := it.Entry, it.Entry.Session
	e.Cached = e.Cached || inv.Discovering
	title, source := titleFor(s, e.Live.Name)
	d := EntryDTO{Cached: e.Cached, ObservedAt: e.ObservedAt, Returns: e.Returns, Movement: e.Movement, Departure: e.Departure, Arrival: e.Arrival, Guard: guardFor(core, e, inv), Profile: e.Profile, Machine: e.Machine, Agent: e.Agent, AgentName: e.AgentName, Key: s.Key.String(), Title: title, TitleSource: source,
		Session: string(s.Key.Session), Path: s.Path, AgentVersion: s.AgentVersion, CanRename: core.CanRename(e), CanChangeDir: core.CanChangeDir(inv, e), Places: []PlaceDTO{},
		Status: statusWords(core, e), Live: e.Live.State == agent.Live, LastActive: s.LastActivity.Format(time.RFC3339),
		ContextOverflow: s.ContextOverflow, LastPrompt: s.LastPrompt, CWD: s.CWD, ContinueIn: []AgentOpt{},
		Needs:   e.Live.State == agent.Live && strings.HasPrefix(e.Live.Status, "waiting"),
		Journey: journey(e.Lineage), LineageError: e.LineageError, CanArchiveLineage: e.CanArchiveLineage, History: history(core, e.Lineage), Location: string(e.Location.Kind), Cloud: cloudEntryDTO(core, e), Mirror: mirrorDTO(s.Mirror), Subagents: s.Subagents, NativeParent: string(s.NativeParent), ParentSession: string(s.ParentSession), Owner: inv.Logins().OwnerOf(e)}
	if mod, ok := core.Module(e.Agent); ok {
		d.Store, d.StoreLabel, d.Stores = storeInfo(inv, e.Machine, mod, s)
	}
	if d.Arrival != nil && (d.Arrival.StoreLabel == "" || d.Arrival.ProfileLabel == "") {
		ar := *d.Arrival
		for _, r := range e.Returns {
			if r.Agent == ar.Agent && (r.Machine == ar.Machine || (r.Local && ar.Machine == e.Machine)) {
				if ar.StoreLabel == "" {
					ar.StoreLabel = r.StoreLabel
				}
				if ar.ProfileLabel == "" {
					ar.ProfileLabel = r.ProfileLabel
				}
				break
			}
		}
		d.Arrival = &ar
	}
	if e.SizeUnit == app.SizeMessages {
		d.Messages = s.Size
	} else {
		d.SizeKB = s.Size / 1024
	}
	if e.Machine == app.LocalName() && !e.Location.IsCloud() {
		if mod, ok := core.Module(e.Agent); ok && agent.Has(mod, agent.CapApp) {
			d.CanApp = true
			if e.Profile != nil && !e.Profile.Default {
				d.CanApp = false
				d.AppWhy = "Desktop opening cannot select this account profile; use a terminal"
			}
			if checker, ok := mod.(agent.AppChecker); ok {
				d.CanApp = false
				d.AppWhy = "Scan this machine to check the desktop installation"
				if machine := inv.Machine(e.Machine); machine != nil {
					if install, ok := machine.InstallProfile(e.Agent, e.Session.Key.Profile); ok {
						d.CanApp, d.AppWhy = true, ""
						if err := checker.CheckApp(install, e.Session.Key, agent.ResumeOptions{App: true, AppRunning: e.Live.State == agent.Live && e.Live.App}); err != nil {
							d.CanApp = false
							d.AppWhy = err.Error()
						}
					}
				}
			}
		}
	}

	if e.Live.State == agent.Live && e.Live.App {
		d.App = appName(core, inv.Machine(e.Machine), e)
	}
	d.Kinds = kindsOf(core, e)
	if e.Live.State == agent.Live {
		d.RemoteControl, d.RemoteURL = e.Live.RemoteControl, e.Live.RemoteURL
	}
	if m, ok := core.Module(e.Agent); ok && !e.Location.IsCloud() {
		_, d.CanPreview = m.(agent.Previewer)
	}
	d.Handoff, d.Hop = core.HandoffTargets(inv, e), core.HopTargets(inv, e)
	if d.Handoff == nil {
		d.Handoff = []app.HandoffTarget{}
	}
	if d.Hop == nil {
		d.Hop = []app.HandoffTarget{}
	}
	if m := inv.Machine(e.Machine); m != nil && len(it.Copies) <= 1 {
		d.HereNewest = m.Local
	}
	for _, c := range it.Copies {
		d.Copies = append(d.Copies, CopyDTO{Profile: c.Profile, Machine: c.Machine, Agent: c.Agent, AgentName: c.AgentName, Key: c.Key.String(), Local: c.Local, LeftBehind: c.LeftBehind, Newest: c.Newest})
		switch {
		case c.Local && c.Newest:
			d.HereNewest = true
		case c.Local:
			d.StaleHere = true
		}
	}
	if g := e.Git; g != nil && g.IsRepo {
		d.Branch, d.MainBranch = g.Branch, g.MainBranch
		switch {
		case g.AgentWorktree:
			d.Worktree = "agent worktree"
		case g.LinkedWorktree:
			d.Worktree = "worktree"
		}
		d.Unpushed, d.Dirty = g.LeftBehind()
	}
	if src, ok := core.Module(e.Agent); ok && agent.Has(src, agent.CapRead) {
		for _, t := range targets {
			if t.ID != e.Agent {
				d.ContinueIn = append(d.ContinueIn, t)
			}
		}
	} else if ok && e.Location.IsCloud() && !agent.Has(src, agent.CapWrite) && writesText(src, e.Location.Name) {
		def := core.BringTarget(inv, e)
		for _, t := range targets {
			if t.ID == def {
				d.BringIn = &t
			} else {
				d.ContinueIn = append(d.ContinueIn, t)
			}
		}
	}
	return d
}

// writesText reports whether a cloud's sessions come back with words to write here as a
// session: its messages as text, or a code cloud's task summary.
func writesText(m agent.Module, cloud string) bool {
	cl, ok := m.Spec().FindCloud(cloud)
	return ok && (cl.Down == agent.FidText || cl.Down == agent.FidNative || cl.Down == agent.FidCode && cl.Summary)
}

// history tells a session's hops from its lineage, oldest first.
// cloudTitleOf is a cloud's title by its name ("" when loc isn't a cloud's).
func cloudTitleOf(core *app.App, loc string) string {
	if _, cl, ok := core.CloudModule(loc); ok {
		return cl.Title
	}
	return ""
}

// statusWords is an entry's state in words, a cloud named by its title: an old title label
// that named a cloud by its location ("continued in Codex on codex-cloud") reads
// "continued in Codex cloud" too.
func statusWords(core *app.App, e app.Entry) string {
	st := e.Status()
	if l := e.Session.LegacyLabel; l != nil && e.Departure == nil && e.Lineage == nil && l.Kind == agent.LabelContinued {
		if t := cloudTitleOf(core, l.Location); t != "" {
			st = "continued in " + t
		}
	}
	if strings.HasPrefix(st, "continued ") {
		st = "previously " + st
	}
	return st
}

func journey(m *lineage.Manifest) *lineage.Journey {
	if m == nil {
		return nil
	}
	j := m.Journey()
	return &j
}

func history(core *app.App, m *lineage.Manifest) []HopDTO {
	out := []HopDTO{}
	if m == nil {
		return out
	}
	name := func(id agent.ID) string {
		if mod, ok := core.Reg.Get(id); ok {
			return mod.Spec().Name
		}
		return string(id)
	}
	// A cloud is named by its title ("Claude Code cloud"), and is where its agent runs.
	place := func(loc string) string { return nonEmptyStr(cloudTitleOf(core, loc), loc) }
	in := func(id agent.ID, loc string) string {
		if t := cloudTitleOf(core, loc); t != "" {
			return t
		}
		return name(id) + " on " + loc
	}
	hops := m.OrderedHops()
	for _, h := range hops {
		if h.Line != m.Branch {
			continue
		}
		if !m.HasReplica(h.From) || !m.HasReplica(h.To) {
			continue
		}
		from, to := m.Replica(h.From), m.Replica(h.To)
		if len(out) == 0 {
			out = append(out, HopDTO{When: from.Time.Format(time.RFC3339), What: "In " + in(from.Key.Agent, from.Location)})
		}
		what := "Moved to " + place(to.Location)
		switch {
		case h.Kind == lineage.HopFetch:
			what = fmt.Sprintf("Brought from %s to %s", place(from.Location), place(to.Location))
		case h.Kind == lineage.HopHandoff:
			what = "Handed off to " + place(to.Location)
		}
		if h.Kind == lineage.HopContinue {
			what = "Continued in " + in(to.Key.Agent, to.Location)
		} else if h.Backup {
			what = fmt.Sprintf("The %s copy kept on %s too", name(to.Key.Agent), place(to.Location)) // the native copy
		}
		if h.Rollover != nil {
			what += " · bounded continuation; original retained"
		}
		if h.Fork {
			what += " (separate conversation)"
		}
		for _, c := range m.Compensations {
			if c.Operation == h.ID {
				what += " · undone"
			}
		}
		out = append(out, HopDTO{When: h.Time.Format(time.RFC3339), What: what, Operation: h.ID, Branch: h.Line, Loss: m.State(h.Target).Loss})
	}
	return out
}

// find returns a scanned session (callers hold a.mu).
func (a *App) find(machine, key string) (app.Entry, error) {
	if a.inv == nil {
		return app.Entry{}, errors.New("scan first")
	}
	for _, e := range a.inv.Entries {
		if e.Machine == machine && e.Session.Key.String() == key {
			return e, nil
		}
	}
	return app.Entry{}, errors.New("session not found; refresh")
}

// OptsDTO are the choices on the plan screen.
type OptsDTO struct {
	Bounded       bool   `json:"bounded"`
	NewReplica    bool   `json:"newReplica"`
	TargetProfile string `json:"targetProfile"`
	TargetStore   string `json:"targetStore,omitempty"`
	OperationID   string `json:"operationId"`
	TargetSession string `json:"targetSession"`
	TargetDir     string `json:"targetDir"`
	Clone         bool   `json:"clone"`
	ReposDir      string `json:"reposDir"`
	Worktree      string `json:"worktree"`
	Fork          bool   `json:"fork"`
	RemoteControl bool   `json:"remoteControl"`
	Notify        bool   `json:"notify"`
	Redact        bool   `json:"redact"`
	SyncCode      bool   `json:"syncCode"`
	Push          bool   `json:"push"`
	StopLocal     bool   `json:"stopLocal"`
	Conflict      string `json:"conflict"` // "", "replace" or "keep-both"
	App           bool   `json:"app"`
	// Continuing in another agent.
	Fidelity   string   `json:"fidelity"` // history | note
	Native     bool     `json:"native"`
	Note       string   `json:"note"`
	Go         bool     `json:"go"`
	CarryRules bool     `json:"carryRules"`
	RuleFiles  []string `json:"ruleFiles"`
	Via        string   `json:"via"` // "" or "import"
	// This transfer only: a lower context budget (0: the setting) and how older history
	// is carried ("": the setting).
	ContextBudget int    `json:"contextBudget"`
	Older         string `json:"older"`
	// Bringing a session from a cloud: the branch only; add its work to the session it was
	// handed off from.
	CodeOnly bool `json:"codeOnly"`
	Append   bool `json:"append"`
	// Session tree transfer controls.
	WithChildren *bool    `json:"withChildren,omitempty"`
	WithForks    bool     `json:"withForks,omitempty"`
	SkipLive     bool     `json:"skipLive,omitempty"`
	OnlyChildren []string `json:"onlyChildren,omitempty"`
	// IncludeMissingCWD: see move.Options.IncludeMissingCWD.
	IncludeMissingCWD bool `json:"includeMissingCwd,omitempty"`
}

func (o OptsDTO) options(d move.Options) move.Options {
	d.Bounded = o.Bounded
	d.NewReplica = o.NewReplica
	d.TargetDir, d.Clone, d.Worktree = o.TargetDir, o.Clone, move.WorktreeMode(nonEmpty(o.Worktree, string(move.WorktreeAuto)))
	if o.ReposDir != "" {
		d.ReposDir = o.ReposDir
	}
	d.Fork, d.RemoteControl, d.Notify, d.Redact, d.App = o.Fork, o.RemoteControl, o.Notify, o.Redact, o.App
	d.OperationID, d.TargetSession = o.OperationID, o.TargetSession
	d.TargetProfile = o.TargetProfile
	d.TargetStore = o.TargetStore
	d.SyncCode, d.Push, d.StopLocal, d.Conflict = o.SyncCode, o.Push, o.StopLocal, o.Conflict
	d.Fidelity, d.Native, d.Note, d.Go = convert.Fidelity(nonEmpty(o.Fidelity, string(convert.History))), o.Native, strings.TrimSpace(o.Note), o.Go
	d.RuleFiles = o.RuleFiles
	d.CarryRules, d.CodeOnly, d.AppendOriginal = o.CarryRules, o.CodeOnly, o.Append
	d.WithChildren, d.WithForks, d.SkipLive, d.OnlyChildren = o.WithChildren, o.WithForks, o.SkipLive, o.OnlyChildren
	d.IncludeMissingCWD = o.IncludeMissingCWD
	if o.Via == move.ViaImport {
		d.Via = move.ViaImport
	}
	if o.ContextBudget > 0 {
		d.Limits.ContextBudget = o.ContextBudget
	}
	if o.Older == ir.OlderExtract || o.Older == ir.OlderRecent {
		d.Limits.Older = o.Older
	}
	d.Limits = d.Limits.Normalize()
	return d
}

// CanDTO is what the receiving agent can do, for the options shown.
type CanDTO struct {
	AppWhy        string `json:"appWhy,omitempty"`
	Fork          bool   `json:"fork"`
	RemoteControl bool   `json:"remoteControl"`
	App           bool   `json:"app"`
	Native        bool   `json:"native"`
	Import        bool   `json:"import"`
}

// ContinueDTO is the conversion part of a plan.
type ContinueDTO struct {
	Comparison   *move.Comparison         `json:"comparison,omitempty"`
	Instructions []move.InstructionSource `json:"instructions"`
	From         string                   `json:"from"`
	Fidelity     string                   `json:"fidelity"`
	Relation     string                   `json:"relation"`
	AppendTo     string                   `json:"appendTo,omitempty"` // the title of the copy here that gets the new work
	Report       convert.Report           `json:"report"`
	Briefing     string                   `json:"briefing"`
	Via          string                   `json:"via,omitempty"`
}

// PlanDTO is a plan as the window shows it.
type PlanDTO struct {
	EndDestinationToken string `json:"endDestinationToken,omitempty"`
	ReviewNewSession    bool   `json:"reviewNewSession,omitempty"`

	SourceEntry      *EntryDTO           `json:"sourceEntry,omitempty"`
	SourceProfile    string              `json:"sourceProfile,omitempty"`
	TargetProfile    string              `json:"targetProfile,omitempty"`
	SourceStore      string              `json:"sourceStore,omitempty"`
	SourceStoreLabel string              `json:"sourceStoreLabel,omitempty"`
	TargetStore      string              `json:"targetStore,omitempty"`
	TargetStoreLabel string              `json:"targetStoreLabel,omitempty"`
	TargetStores     []agent.StoreOption `json:"targetStores,omitempty"`
	CanLaunch        bool                `json:"canLaunch"`
	ResumeHere       bool                `json:"resumeHere,omitempty"` // already here: continue it where it is
	NoWork           bool                `json:"noWork"`
	Destinations     []agent.Summary     `json:"destinations,omitempty"`
	Kind             string              `json:"kind"` // move | continue
	Title            string              `json:"title"`
	Agent            string              `json:"agent"`     // the agent it lands in
	FromAgent        string              `json:"fromAgent"` // the agent it comes from
	SourceHost       string              `json:"sourceHost"`
	SourceOS         string              `json:"sourceOs"`
	SourceCWD        string              `json:"sourceCwd"`
	TargetCWD        string              `json:"targetCwd"`
	Live             bool                `json:"live"`
	Repo             move.RepoPlan       `json:"repo"`
	Mappings         []agent.Mapping     `json:"mappings"`
	Files            int                 `json:"files"`
	Bytes            int64               `json:"bytes"`
	Sync             string              `json:"sync"`
	FromSource       bool                `json:"syncFromSource"`
	Push             bool                `json:"push"`
	StopHere         bool                `json:"stopHere"`
	Conflict         string              `json:"conflict"`
	// HistoryChanged: the session's own history no longer matches what hopsesh recorded
	// (the reason); the sheet offers to continue it as a separate conversation.
	HistoryChanged string   `json:"historyChanged,omitempty"`
	Warnings       []string `json:"warnings"`
	Blockers       []string `json:"blockers"`
	// CannotProtect says why the original can't be blocked or warned on its machine: the
	// sheet shows that option off, with these reasons and the fixes.
	CannotProtect []string         `json:"cannotProtect,omitempty"`
	NewName       string           `json:"newName"`
	OtherAcct     bool             `json:"otherAccount"`
	Continue      *ContinueDTO     `json:"continue,omitempty"`
	NativeCopy    *move.NativeCopy `json:"nativeCopy,omitempty"`
	Can           CanDTO           `json:"can"`
	SetAside      int              `json:"setAside"`
	Options       move.Options     `json:"-"`
	SessionKey    agent.SessionKey `json:"-"`
	SourceAgent   agent.ID         `json:"sourceAgent"`
	Machine       string           `json:"machine,omitempty"` // a push: the machine it goes to
	Fetch         *move.FetchPlan  `json:"fetch,omitempty"`   // bringing it from a cloud
	Subagents     int              `json:"subagents,omitempty"`
	Graph         *move.GraphPlan  `json:"graph,omitempty"`
}

// Plan works out how a session comes here: in its own agent (target "") or continued in
// another. Nothing changes.
func (a *App) Plan(machine, key, target string, o OptsDTO) (*PlanDTO, error) {
	doneSelection := a.beginSelection()
	defer doneSelection()
	core, generation, err := a.reviewSnapshot()
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	e, err := a.find(machine, key)
	inv := a.inv
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if err := refuseOldCopy(core, e); err != nil {
		return nil, err
	}
	return a.planEntry(core, generation, inv, e, target, o)
}

// CancelPlan cancels any active plan computation in the window.
func (a *App) CancelPlan() {
	a.mu.Lock()
	cancel := a.planCancel
	a.planCancel = nil
	a.planCancelSeq++
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// CancelApply cancels an active transfer if one is running.
func (a *App) CancelApply() {
	a.mu.Lock()
	cancel := a.applyCancel
	a.applyCancel = nil
	a.applyCancelSeq++
	a.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// planEntry plans a session (a row, or a cloud session not listed) and keeps the plan for
// Apply.
func (a *App) planEntry(core *app.App, generation uint64, inv *app.Inventory, e app.Entry, target string, o OptsDTO) (*PlanDTO, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	a.mu.Lock()
	if a.planCancel != nil {
		a.planCancel()
	}
	a.planCancelSeq++
	seq := a.planCancelSeq
	a.planCancel = cancel
	a.mu.Unlock()
	defer func() {
		cancel()
		a.mu.Lock()
		if a.planCancelSeq == seq {
			a.planCancel = nil
		}
		a.mu.Unlock()
	}()
	ctx = move.WithProgressDetail(ctx, func(u move.ProgressUpdate) { a.emit(ProgressDetailEvent, u) })
	a.emit(ProgressDetailEvent, move.ProgressUpdate{Label: "reading session…", Phase: "plan", Percent: 5})
	inv, e, err := a.selectionInventory(ctx, core, inv, e, generation)
	if err != nil {
		return nil, err
	}
	opts := o.options(core.DefaultOptions())
	if e.Location.IsCloud() {
		opts.TargetDir = nonEmpty(o.TargetDir, e.Checkout) // the repository's checkout here
	}
	p, in, err := core.Plan(ctx, inv, e, agent.ID(target), opts)
	if err != nil {
		return nil, err
	}
	if err := a.publishReview(generation, p, in); err != nil {
		return nil, err
	}
	a.mu.Lock()
	if err := a.checkReviewLocked(generation); err != nil || a.plan != p {
		a.mu.Unlock()
		return nil, errReviewChanged
	}
	if move.CanEndDestination(p, in) {
		a.endDestinationToken = rand.Text()
		a.endDestinationPlan = p
	}
	endToken := a.endDestinationToken
	a.mu.Unlock()
	if p.Kind == move.KindFetch {
		d := fetchPlanDTO(p, e)
		freshEntry := entryDTO(core, inv, app.Item{Entry: e}, continueTargets(core, inv))
		d.SourceEntry = &freshEntry
		return d, nil
	}
	d := planDTO(p, e, in.Target.Module)
	fillPlanStoreDetails(core, d, in.Source.Module, in.Target.Module, in.Source.Install, in.Target.Install, e.Session)
	d.EndDestinationToken = endToken
	freshEntry := entryDTO(core, inv, app.Item{Entry: e}, continueTargets(core, inv))
	d.SourceEntry = &freshEntry
	if checker, ok := in.Target.Module.(agent.AppChecker); ok {
		if err := checker.CheckApp(in.Target.Install, p.Placement.Key, agent.ResumeOptions{App: true}); err != nil {
			d.Can.App = false
			d.Can.AppWhy = err.Error()
		}
	}
	return d, nil
}

// EndReturnDestination consumes a review's one-use token. Invalidate the old
// plan before stopping, even on failure: an agent may save work as it exits.
// The window must request a fresh plan; this action cannot apply a transfer.
func (a *App) EndReturnDestination(token string) error {
	core := a.snapshot()
	a.mu.Lock()
	if token == "" || token != a.endDestinationToken || a.plan == nil || a.plan != a.endDestinationPlan {
		a.mu.Unlock()
		return errors.New("return review changed; review the plan again before ending the original")
	}
	if err := a.checkReviewLocked(a.planGeneration); err != nil {
		a.mu.Unlock()
		return err
	}
	p, in := a.plan, a.input
	generation := a.planGeneration
	a.actionRunning = true
	a.endDestinationToken, a.plan = "", nil
	a.endDestinationPlan = nil
	a.mu.Unlock()
	defer a.finishAction(generation, p, nil)
	doneSelection := a.beginSelection()
	defer doneSelection()
	// Exiting can flush transcript records. The next review must refresh both
	// sides instead of reusing the browsing inventory's old live/cursor evidence.
	defer a.invalidateReturnSelection(p)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return core.EndDestination(ctx, p, in)
}

func (a *App) invalidateReturnSelection(p *move.Plan) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inv == nil {
		return
	}
	for i := range a.inv.Entries {
		e := &a.inv.Entries[i]
		if e.Machine == p.Source.Location && e.Session.Key == p.Key || e.Machine == p.Target.Location && e.Session.Key == p.Placement.Key {
			e.Cached = true
			e.Live.State = agent.Unknown
		}
	}
}

func planDTO(p *move.Plan, e app.Entry, tm agent.Module) *PlanDTO {
	d := &PlanDTO{CannotProtect: p.CannotProtect, SourceProfile: p.Source.ProfileName, TargetProfile: p.Target.ProfileName, TargetStore: p.Placement.TargetStore, CanLaunch: len(p.Resume.Argv) > 0, NoWork: p.NoWork, ResumeHere: p.ResumeHere, Destinations: p.Destinations, Kind: p.Kind, Title: p.Title, Agent: p.Agent, FromAgent: e.AgentName, SourceHost: p.Source.Location,
		SourceOS: p.Source.OS, SourceCWD: p.Source.CWD, TargetCWD: p.Target.CWD, Live: p.Live, Repo: p.Repo,
		Mappings: p.Placement.Mappings, Files: len(p.Files.Files), Bytes: p.Bytes, Sync: p.Sync,
		FromSource: p.SyncFromSource, Push: p.Push, StopHere: p.StopHere, Conflict: p.Conflict, HistoryChanged: p.HistoryChanged,
		Warnings: p.Warnings, Blockers: p.Blockers, NewName: p.NewName, OtherAcct: p.Placement.OtherAccount, ReviewNewSession: p.ReviewNewSession,
		SetAside: len(p.SetAside), NativeCopy: p.NativeCopy, Options: p.Options, SessionKey: p.Key, SourceAgent: e.Agent, Subagents: e.Session.Subagents, Graph: p.Graph,
		Can: CanDTO{Fork: agent.Has(tm, agent.CapFork), RemoteControl: agent.Has(tm, agent.CapRemoteControl),
			App: agent.Has(tm, agent.CapApp), Native: !p.Options.OtherAccount && agent.Has(tm, agent.CapNativeReplay),
			Import: !p.Options.OtherAccount && importsFrom(tm, e.Agent)}}
	if c := p.Continue; c != nil {
		d.Continue = &ContinueDTO{Comparison: c.Comparison, Instructions: c.Instructions, From: c.From, Fidelity: string(c.Fidelity), Relation: c.Relation, Report: c.Report, Briefing: c.Briefing, Via: c.Via}
		if c.AppendTo != nil {
			d.Continue.AppendTo = c.AppendTo.Title
		}
	}
	if d.Mappings == nil {
		d.Mappings = []agent.Mapping{}
	}
	if sel, ok := tm.(agent.StoreSelector); ok {
		d.TargetStores = sel.StoreOptions(agent.Install{})
		if d.TargetStore == "" {
			d.TargetStore = sel.TargetStoreFor(agent.Install{}, p.Options.App, p.Options.TargetStore)
		}
		d.TargetStoreLabel = storeOptionName(d.TargetStores, d.TargetStore)
	}
	return d
}

func storeInfo(inv *app.Inventory, machine string, mod agent.Module, s agent.Summary) (string, string, []agent.StoreOption) {
	sel, ok := mod.(agent.StoreSelector)
	if !ok {
		return "", "", nil
	}
	var in agent.Install
	if inv != nil {
		if m := inv.Machine(machine); m != nil {
			in, _ = m.InstallProfile(s.Key.Agent, s.Key.Profile)
		}
	}
	opts := sel.StoreOptions(in)
	id := sel.SessionStoreOf(s)
	return id, storeOptionName(opts, id), opts
}

func storeOptionName(opts []agent.StoreOption, id string) string {
	for _, opt := range opts {
		if opt.ID == id {
			return opt.Name
		}
	}
	return id
}

func fillPlanStoreDetails(core *app.App, d *PlanDTO, sm, tm agent.Module, sin, tin agent.Install, s agent.Summary) {
	if d == nil {
		return
	}
	if sm == nil && core != nil {
		sm, _ = core.Module(s.Key.Agent)
	}
	if sel, ok := sm.(agent.StoreSelector); ok {
		d.SourceStore = sel.SessionStoreOf(s)
		d.SourceStoreLabel = storeOptionName(sel.StoreOptions(sin), d.SourceStore)
	}
	if sel, ok := tm.(agent.StoreSelector); ok {
		d.TargetStores = sel.StoreOptions(tin)
		if d.TargetStore == "" {
			d.TargetStore = sel.TargetStoreFor(tin, d.Options.App, d.Options.TargetStore)
		}
		d.TargetStoreLabel = storeOptionName(d.TargetStores, d.TargetStore)
	}
}

// importsFrom reports whether a module's own importer reads the source agent's sessions.
func importsFrom(m agent.Module, from agent.ID) bool {
	imp, ok := m.(agent.Importer)
	return ok && imp.CanImport(from)
}

// DoneDTO reports a finished move or continuation.
type DoneDTO struct {
	NoWork     bool     `json:"noWork"`
	Kind       string   `json:"kind"`
	Title      string   `json:"title"`
	Agent      string   `json:"agent"`
	Command    string   `json:"command"`
	Files      int      `json:"files"`
	Bytes      string   `json:"bytes"`
	Paths      int      `json:"paths"`
	Secrets    int      `json:"secrets"`
	Redacted   bool     `json:"redacted"`
	Cloned     bool     `json:"cloned"`
	Worktree   string   `json:"worktree"`
	Journal    string   `json:"journal"`
	SourceHost string   `json:"sourceHost"`
	Stopped    bool     `json:"stopped"`
	Pushed     string   `json:"pushed"`
	PushError  string   `json:"pushError"`
	SyncNote   string   `json:"syncNote"`
	SyncState  string   `json:"syncState"`
	Notice     string   `json:"notice"`
	Warnings   []string `json:"warnings"`
	InApp      bool     `json:"inApp"` // it opens in the agent's desktop app
	// RestartsService: opening it now would restart the agent's background service
	// (decision D2), so OpenResult asks first (its error starts with restartAsk).
	RestartsService bool `json:"restartsService,omitempty"`
	// RemoteControlInApp: Remote Control was asked for, and the desktop app can't start
	// it; Key is the session the window then checks.
	RemoteControlInApp bool   `json:"remoteControlInApp,omitempty"`
	Key                string `json:"key,omitempty"`
	ContinuationHint   string `json:"continuationHint,omitempty"`
	Machine            string `json:"machine,omitempty"` // a push: where it went (start it there)
	// RemoteKey is the pushed copy's session there (to open it there, in a tab here).
	RemoteKey string `json:"remoteKey,omitempty"`
	// RemoteLogin: hopsesh runs in the login session there, so it can run it.
	RemoteLogin bool   `json:"remoteLogin,omitempty"`
	AuditDir    string `json:"auditDir"`
	// Fetch is a session brought from a cloud: waiting for the user's terminal, or the
	// code only.
	Fetch            *BroughtDTO       `json:"fetch,omitempty"`
	Graph            *move.GraphResult `json:"graph,omitempty"`
	TargetStore      string            `json:"targetStore,omitempty"`
	TargetStoreLabel string            `json:"targetStoreLabel,omitempty"`
}

// Apply carries out the last plan, sending each step to the window.
func (a *App) Apply() (*DoneDTO, error) {
	core, p, in, release, err := a.beginPlanAction("")
	if err != nil {
		return nil, err
	}
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	a.mu.Lock()
	a.applyCancelSeq++
	seq := a.applyCancelSeq
	a.applyCancel = cancel
	a.mu.Unlock()
	defer func() {
		cancel()
		a.mu.Lock()
		if a.applyCancelSeq == seq {
			a.applyCancel = nil
		}
		a.mu.Unlock()
	}()
	ctx = move.WithProgressDetail(ctx, func(u move.ProgressUpdate) { a.emit(ProgressDetailEvent, u) })
	res, err := core.Apply(ctx, p, in, func(step string) { a.emit(ProgressEvent, step) })
	if err != nil {
		var ge *repos.GitError
		if errors.As(err, &ge) && p.Repo.Action == move.RepoClone {
			return nil, fmt.Errorf("%w. Clone it yourself, then choose it with “I already have it…”", err)
		}
		return nil, err
	}
	a.mu.Lock()
	a.res = res
	a.mu.Unlock()
	d := &DoneDTO{NoWork: p.NoWork, Kind: p.Kind, Title: p.Title, Agent: p.Agent, Command: res.Command, Files: res.Files, Bytes: move.Human(res.Bytes),
		Secrets: res.Secrets.Total, Redacted: p.Options.Redact, Cloned: res.Cloned, Worktree: res.Worktree, Journal: res.Journal,
		SourceHost: p.Source.Location, Stopped: res.Stopped, Pushed: res.Pushed, PushError: res.PushError, SyncNote: res.SyncNote,
		Notice: res.Notice, Warnings: res.Warnings, InApp: p.Options.App, RestartsService: res.RestartsService, RemoteControlInApp: p.RemoteControlInApp, Key: p.Placement.Key.String(),
		AuditDir: filepath.Join(config.StateDir(), "log"), ContinuationHint: p.ContinuationHint(), Graph: res.Graph, TargetStore: p.Placement.TargetStore}
	if sel, ok := in.Target.Module.(agent.StoreSelector); ok {
		d.TargetStoreLabel = storeOptionName(sel.StoreOptions(in.Target.Install), p.Placement.TargetStore)
	}
	if p.NoWork && p.SyncTo != nil && p.SyncTo.Title != "" {
		d.Title = p.SyncTo.Title
	}
	if c := p.Continue; c != nil && c.AppendTo != nil && c.AppendTo.Title != "" {
		d.Title = c.AppendTo.Title // the session it went back into
	}
	for _, n := range res.Rewrite.Replacements {
		d.Paths += n
	}
	if res.Sync != nil {
		d.SyncState = res.Sync.State
	}
	if p.Kind == move.KindFetch {
		b := BroughtDTO{Journal: res.Journal, Cloud: p.Fetch.Cloud, CloudTitle: p.Fetch.CloudTitle, Session: string(p.Fetch.Session), URL: p.Fetch.URL,
			Title: p.Title, Agent: p.Agent, Worktree: res.Worktree, Outcome: res.Fetch.Outcome, Branch: res.Fetch.Branch, Command: res.Command}
		if f, err := move.LoadFetch(core.StateDir, res.Journal); err == nil {
			b = core.Brought(f)
		}
		d.Fetch = &b
	}
	return d, nil
}

// OpenResult starts the session that was just moved or continued: in the agent's desktop
// app when that was chosen, otherwise in a tab of the hopsesh Terminal window or the user's
// terminal app (where as for ResumeSession). A bring-back still waiting for the agent's own
// command (claude --teleport) runs that command, in a tab unless the user chose their
// terminal app.
func (a *App) OpenResult(where string) (*OpenedDTO, error) {
	a.mu.Lock()
	p, res := a.plan, a.res
	setting := a.core.Cfg.AppResume()
	a.mu.Unlock()
	if p == nil || res == nil {
		return nil, errors.New("nothing was moved")
	}
	if a.Terms != nil {
		if _, err := a.Terms.sessionTabRoute(app.LocalName(), p.Placement.Key.String()); err != nil {
			return nil, err
		}
	}
	if p.Options.App {
		return &OpenedDTO{Where: "app"}, start(p.Resume)
	}
	run := res.Run
	if res.RestartsService {
		// Opening it would restart the agent's background service: made again now, with
		// the person's yes when the window asked (decision D2).
		key := p.Placement.Key
		e := app.Entry{Cached: true, Location: agent.MachineLocation(app.LocalName()), Machine: app.LocalName(), Agent: key.Agent, Session: agent.Summary{Key: key}}
		a.mu.Lock()
		inv := a.inv
		a.mu.Unlock()
		if inv == nil {
			inv = &app.Inventory{}
		}
		c, err := a.snapshot().Resume(inv, e, a.resumeOptions(app.LocalName(), key.String(), p.ResumeOptions()))
		if err != nil {
			return nil, askRestart(err)
		}
		run = c
	}
	if res.Command == "" || len(run.Argv) == 0 {
		return nil, errors.New("there is nothing to open")
	}
	l := app.Launch{Kind: termapp.KindSession, Run: run, Key: p.Placement.Key,
		Labels: termapp.Labels{Title: p.Title, Agent: p.Agent, Machine: app.LocalName()}}
	if p.Kind == move.KindFetch && res.Fetch != nil {
		if res.Fetch.Outcome == move.FetchWaiting {
			// The agent's own command that brings the session (claude --teleport).
			l.Kind, l.Key, l.Labels.Agent = termapp.KindStep, agent.SessionKey{}, p.Fetch.CloudTitle
			return a.bringTab(l, res.Journal, p.Fetch.Cloud, p.Fetch.CloudTitle, p.Agent, p.Title, where)
		}
		l.Key, _ = agent.ParseKey(res.Fetch.Key)
	}
	key := l.Key.String()
	if a.Terms != nil {
		id, err := a.Terms.sessionTabRoute(app.LocalName(), key)
		if err != nil {
			return nil, err
		}
		if id != "" {
			a.Terms.Focus(id)
			return &OpenedDTO{Where: WhereShown, Tab: id}, nil
		}
	}
	switch route(where, setting) {
	case WhereTerminal:
		return &OpenedDTO{Where: WhereTerminal}, a.openLaunch(l)
	}
	return a.sessionTab(run, l, TabMeta{Kind: TabSession, Agent: p.Agent, Machine: app.LocalName(), Key: key}, p.Title, a.resumeAgain(l.Key.Agent, app.LocalName(), key))
}

// AllowResultRestart is AllowServiceRestart for the session just moved or continued: the
// next OpenResult opens it even though that restarts the agent's background service.
func (a *App) AllowResultRestart() error {
	a.mu.Lock()
	p := a.plan
	a.mu.Unlock()
	if p == nil {
		return errors.New("nothing was moved")
	}
	a.AllowServiceRestart(app.LocalName(), p.Placement.Key.String())
	return nil
}

// bringTab runs a bring-back's command (claude --teleport, which saves the copy only once
// the user sends a message in it) in a tab with that said, or in the user's terminal app.
func (a *App) bringTab(l app.Launch, journal, cloud, cloudTitle, agentName, title, where string) (*OpenedDTO, error) {
	a.mu.Lock()
	setting := a.core.Cfg.AppResume()
	a.mu.Unlock()
	if a.Terms == nil || route(where, setting) == WhereTerminal {
		return &OpenedDTO{Where: WhereTerminal}, a.openLaunch(l)
	}
	spec, err := a.tabSpec(l.Run, tabTitle("Bring here", title, strings.TrimSuffix(filepath.Base(l.Run.Argv[0]), ".exe")))
	if err == nil {
		var info pty.Info
		info, err = a.Terms.Open(spec, TabSetup{
			Meta: TabMeta{Kind: TabBring, Command: displayCommand(l.Run.Argv), Agent: agentName, Cloud: cloud, CloudTitle: cloudTitle,
				Journal: journal, External: true},
			External: func(id string) error { return a.moveOut(id, l) },
		})
		if err == nil {
			return &OpenedDTO{Where: WhereHere, Tab: info.ID}, nil
		}
	}
	if oerr := a.openLaunch(l); oerr != nil {
		return nil, fmt.Errorf("%v; and %w", err, oerr)
	}
	return &OpenedDTO{Where: WhereTerminal, Notice: a.fellBack(err)}, nil
}

// ResumeEntry continues a session that is already on this machine, in a terminal or (inApp)
// the agent's desktop app.
func (a *App) ResumeEntry(machine, key string, inApp bool) error {
	doneSelection := a.beginSelection()
	defer doneSelection()
	core := a.snapshot()
	a.mu.Lock()
	e, err := a.find(machine, key)
	inv := a.inv
	a.mu.Unlock()
	if err != nil {
		return err
	}
	if a.Terms != nil {
		id, err := a.Terms.sessionTabRoute(machine, key)
		if err != nil {
			return err
		}
		if id != "" {
			return fmt.Errorf("%w in the hopsesh Terminal window: show that tab instead", app.ErrOpenElsewhere)
		}
	}
	preflight, done := context.WithTimeout(context.Background(), time.Minute)
	defer done()
	inv, e, err = a.selectionInventory(preflight, core, inv, e)
	if err != nil {
		return err
	}
	c, err := core.Resume(inv, e, a.resumeOptions(machine, key, agent.ResumeOptions{App: inApp}))
	if err != nil {
		return askRestart(err)
	}
	// One live tab per session: never a second copy writing to the same conversation.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := core.OpenElsewhere(ctx, e.Session.Key, e.Live); err != nil {
		return err
	}
	if inApp {
		return start(c)
	}
	return a.openLaunch(app.Launch{Kind: termapp.KindSession, Run: c, Key: e.Session.Key,
		Labels: termapp.Labels{Title: titleOf(e.Session), Agent: e.AgentName, Machine: e.Machine}})
}

// restartWindow is how long the person's agreement to restart an agent's background
// service for a session (AllowServiceRestart) holds: the resume asked right after.
const restartWindow = 2 * time.Minute

// AllowServiceRestart records that the person agreed to restart the agent's background
// service to resume this session, which no program of the service's version can open
// here (decision D2: OpenCode's service is shared with its desktop app and other windows,
// whose turns stop). It holds for the next resume of the session, within two minutes.
func (a *App) AllowServiceRestart(machine, key string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.restartOK == nil {
		a.restartOK = map[string]time.Time{}
	}
	a.restartOK[machine+"\x00"+key] = time.Now()
}

// restartAsk starts the error of a resume that would restart the agent's background
// service: the window asks (term.js), then calls AllowServiceRestart and resumes again.
const restartAsk = "restart-service: "

// askRestart marks a resume that would restart the agent's background service, so the
// window asks instead of showing the error.
func askRestart(err error) error {
	if errors.Is(err, agent.ErrRestartsService) {
		return fmt.Errorf("%s%w", restartAsk, err)
	}
	return err
}

// AllowNewSessionRestart is AllowServiceRestart for a new session of an agent on a
// machine, in its account folder profile ("" the default folder): the next NewSessionOn
// for it, within two minutes.
func (a *App) AllowNewSessionRestart(machine string, id agent.ID, profile string) {
	if machine == "" {
		machine = app.LocalName()
	}
	a.AllowServiceRestart(machine, newSessionKey(id, profile))
}

// newSessionKey names a new session of an agent in a folder among the sessions the
// person agreed to restart the service for (no session key looks like it).
func newSessionKey(id agent.ID, profile string) string {
	return "new\x00" + string(id) + "\x00" + profile
}

// unmarked is err without askRestart's marker, for a place that does not ask.
func unmarked(err error) error {
	if err != nil && strings.HasPrefix(err.Error(), restartAsk) {
		if inner := errors.Unwrap(err); inner != nil {
			return inner
		}
	}
	return err
}

// resumeOptions are o with the person's agreement to restart the service, taken (once)
// when AllowServiceRestart recorded it for this session.
func (a *App) resumeOptions(machine, key string, o agent.ResumeOptions) agent.ResumeOptions {
	o.RestartService = a.takeRestart(machine, key)
	return o
}

// takeRestart reports, once, whether the person agreed to restart the service for key
// on machine within restartWindow.
func (a *App) takeRestart(machine, key string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	k := machine + "\x00" + key
	at, ok := a.restartOK[k]
	if ok {
		delete(a.restartOK, k)
	}
	return ok && time.Since(at) < restartWindow
}

// Undo reverses a move or continuation by its journal id; force undoes it even when the
// session was used since.
func (a *App) Undo(journal string, force bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	_, err := a.snapshot().Undo(ctx, journal, force)
	return err
}

// start runs an agent command without a terminal (it opens the agent's own window).
func start(c agent.Command) error {
	if len(c.Argv) == 0 {
		return errors.New("no command")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	if c.TTY {
		defer cancel()
		return startDesktopTTY(ctx, c)
	}
	if !c.Wait {
		cancel()
		ctx = context.Background()
	}
	defer cancel()
	cmd := proc.CommandContext(ctx, c.Argv[0], c.Argv[1:]...)
	cmd.Dir = c.Dir
	cmd.Env = append(host.Without(os.Environ(), c.Unset), c.Env...)
	if c.Wait {
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("opening desktop app: %w: %s", err, strings.TrimSpace(string(output)))
		}
		return nil
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func nonEmpty(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func (a *App) ArchiveLineage(machine, key string) error {
	done := a.beginSelection()
	defer done()
	core := a.snapshot()
	a.mu.Lock()
	e, err := a.find(machine, key)
	inv := a.inv
	a.mu.Unlock()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	inv, e, err = a.selectionInventory(ctx, core, inv, e)
	if err != nil {
		return err
	}
	_, err = core.ArchiveLineage(ctx, inv, e)
	return err
}

// Claude's desktop launcher rejects redirected stdin/stdout. Reuse the app's
// cross-platform PTY backend without publishing a terminal tab or sending input.
func startDesktopTTY(ctx context.Context, c agent.Command) error {
	mgr := pty.NewManager(pty.Options{MaxTabs: 1, Scrollback: 32 << 10})
	defer mgr.CloseAll()
	s, err := mgr.Start(pty.Spec{Argv: c.Argv, Dir: c.Dir,
		Env: pty.Env{Unset: c.Unset, Set: c.Env}, Capture: pty.CaptureStep})
	if err != nil {
		return fmt.Errorf("opening desktop app: %w", err)
	}
	code, err := s.Wait(ctx)
	if err != nil {
		return fmt.Errorf("opening desktop app: %w", err)
	}
	output, _ := s.StepOutput()
	if code != 0 {
		return fmt.Errorf("opening desktop app (exit %d): %s", code, strings.TrimSpace(output.Text))
	}
	return nil
}
