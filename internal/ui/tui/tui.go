// Package tui is hopsesh's interactive terminal UI: sessions of every agent grouped by
// repository, then plan, confirm and move (or continue in another agent), ending with the
// command to continue.
package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/launch"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// Exit is what the TUI asks its caller to do after it closes.
type Exit struct {
	Account string // refresh this profile after vendor sign-in completes
	Desktop bool
	Env     []string
	RunDir  string   // start the agent here...
	RunArgv []string // ...with these arguments
	Prompt  string   // a file holding the last argument, if any
	// Unset are variables the program runs without (a cloud driver's).
	Unset []string
	// Adopt is a fetch (its journal) the program brings a session for: once it ends, the
	// caller adopts what it wrote and opens the TUI again on what came back (Deps.Adopted).
	Adopt string
	// Hop is the hop (its journal) whose first leg the program is: once it ends, the caller
	// adopts the copy, takes the hop on, and opens the TUI on it (Deps.Hop).
	Hop string
	// Key, Title and Agent name the session a resume runs (Key empty: a driver's
	// command), for the tab's labels and hopsesh's record of where it runs.
	Key   agent.SessionKey
	Title string
	Agent string
}

// Deps are what the TUI needs from the CLI.
type Deps struct {
	App      *app.App
	Describe func(app.Entry) string // branch/worktree line
	// Adopted is a fetch (its journal) to show first: what came back from a cloud.
	Adopted string
	// Hop is a hop (its journal) to show first.
	Hop string
}

type mode int

const (
	modeLoading mode = iota
	modeBrowse
	modePlan
	modeApplying
	modeDone
	modeError
	modeBrought // what came back from a cloud
	modeJourney
	modeTree
	modeAccounts
	modeReturns
	modeMachines // what hopsesh can do on each machine (m)
)

type row struct {
	relationship app.Relationship
	groupKey     string
	header       string
	item         *app.Item
}

type model struct {
	// unblockArmed is the entry whose block U removes on a second press (after the warning).
	unblockArmed   string
	guardNote      string // the result of U, under the selected session
	emitScan       func(uint64, *app.Inventory)
	scanGeneration uint64
	scanning       bool
	scanCancel     context.CancelFunc
	collapsed      map[string]bool
	returnCursor   int
	returnTo       *app.ReturnCandidate
	returnPush     *app.Push
	accts          accountView
	machines       machinesView
	deps           Deps
	copied         bool // the resume command was copied on the done screen
	// restartAsk: the done screen asks whether to restart the agent's background service
	// to open the session (move.Result.RestartsService, decision D2).
	restartAsk     bool
	mode           mode
	width          int
	height         int
	inv            *app.Inventory
	rows           []row
	cursor         int
	offset         int
	filter         string
	editing        bool
	opts           move.Options
	target         agent.ID // the agent to continue in ("" = the session's own)
	plan           *move.Plan
	planOffset     int
	planGeneration uint64
	destinations   []agent.Summary
	journeyOffset  int
	treeEntry        app.Entry
	treeSummary      *agent.GraphSummary
	treeLoading      bool
	treeErr          error
	treeOffset       int
	treeIncludeForks bool
	planning       bool // a new plan is being worked out; the one shown is out of date
	input          move.Input
	sel            row
	result         *move.Result
	err            error
	exit           *Exit
	started        time.Time
	// Clouds: a session planned from a pasted link or the vendor's picker (not a row), what
	// came back from a cloud, and the link being pasted.
	picked  *app.Entry
	brought *app.Brought
	pasting bool
	paste   string
	notice  string
	// ho is a hand-off to a cloud being chosen or planned.
	ho handoff
	// stepPaste asks for the link of a session a terminal step did not show.
	stepPaste *stepPaste
	// steps receives what the hand-off sends the program (tests: no program runs).
	steps chan tea.Msg
}

type scanDone struct {
	inv        *app.Inventory
	generation uint64
}
type discoveryRequested struct{}
type scanPartial struct {
	inv        *app.Inventory
	generation uint64
}
type planDone struct {
	inv   *app.Inventory
	plan  *move.Plan
	input move.Input
	err   error
}
type reviewedPlanDone struct {
	generation uint64
	msg        tea.Msg
}
type applyDone struct {
	res *move.Result
	err error
}

// Run starts the TUI and returns what to do afterwards (nil = nothing).
func Run(d Deps) (*Exit, error) {
	opts := d.App.DefaultOptions()
	opts.Worktree = move.WorktreeAuto
	m := &model{deps: d, mode: modeLoading, started: time.Now(), opts: opts}
	defer m.closeReturnPush()
	prog := tea.NewProgram(m)
	m.emitScan = func(gen uint64, inv *app.Inventory) { prog.Send(scanPartial{inv, gen}) }
	watchCtx, stopWatch := context.WithCancel(context.Background())
	defer stopWatch()
	watchCore := *d.App
	watchCore.Cfg = d.App.Cfg.Clone()
	go watchCore.WatchSessions(watchCtx, func() { prog.Send(discoveryRequested{}) }, app.WatchOptions{})
	defer func() {
		if m.scanCancel != nil {
			m.scanCancel()
		}
	}()
	// A hand-off whose driver needs a terminal gets this one, the UI paused meanwhile.
	prev := d.App.Steps
	d.App.Steps = stepper(prog.Send)
	defer func() { d.App.Steps = prev }()
	final, err := prog.Run()
	if err != nil {
		return nil, err
	}
	fm := final.(*model)
	if fm.inv != nil {
		fm.inv.Close()
	}
	return fm.exit, nil
}

func (m *model) Init() tea.Cmd { return m.discover(app.ScanOptions{}) }
func (m *model) discover(options app.ScanOptions) tea.Cmd {
	core := *m.deps.App
	core.Cfg = m.deps.App.Cfg.Clone()
	a := &core
	m.scanning = true
	m.scanGeneration++
	generation := m.scanGeneration
	if m.inv != nil {
		m.mode = modeBrowse
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	if m.scanCancel != nil {
		m.scanCancel()
	}
	m.scanCancel = cancel
	emit := m.emitScan
	return func() tea.Msg {
		defer cancel()
		partial := a.CachedInventory()
		partial.Discovering = true
		if emit != nil {
			emit(generation, partial)
		}
		last := time.Time{}
		opts := options
		if emit != nil {
			opts.Progress = func(u app.ScanUpdate) {
				partial = app.MergeDiscovery(partial, u)
				if time.Since(last) >= 150*time.Millisecond || u.Complete {
					last = time.Now()
					b, _ := json.Marshal(partial)
					display := &app.Inventory{}
					_ = json.Unmarshal(b, display)
					emit(generation, display)
				}
			}
		}
		fresh := a.Scan(ctx, opts)
		if len(opts.Hosts) > 0 {
			merged := a.CachedInventory()
			for _, source := range fresh.Machines {
				var es []app.Entry
				for _, e := range fresh.Entries {
					if e.Machine == source.Name {
						es = append(es, e)
					}
				}
				merged = app.MergeDiscovery(merged, app.ScanUpdate{Machine: source, Entries: es, Complete: true})
			}
			merged.Discovering = false
			fresh = merged
		}
		return scanDone{fresh, generation}
	}
}

func (m *model) buildRows() {
	m.rows = m.rows[:0]
	if m.collapsed == nil {
		m.collapsed = map[string]bool{}
		for _, key := range m.deps.App.Cfg.List.Collapsed {
			if strings.HasPrefix(key, "family:") {
				m.collapsed[strings.TrimPrefix(key, "family:")] = true
			}
		}
	}
	// Browse publications use discovered metadata; checkout discovery belongs to planning.
	groups := m.inv.Groups(nil)
	if m.deps.App.Cfg.List.GroupBy == "family" {
		groups = m.inv.FamilyGroups()
	}
	if m.deps.App.Cfg.List.GroupBy == "account" {
		groups = m.inv.AccountGroups()
	}
	f := strings.ToLower(m.filter)
	relations := m.inv.Relationships()
	for _, g := range groups {
		var rows []row
		for i := range g.Items {
			it := &g.Items[i]
			e := it.Entry
			s := e.Session
			text := s.Title + " " + s.LastPrompt + " " + app.OwnerLabel(m.inv.Logins().OwnerOf(e)) + " " + s.CWD + " " + g.Name + " " + e.Machine + " " + e.AgentName
			if e.Git != nil {
				text += " " + e.Git.Branch
			}
			if f != "" && !strings.Contains(strings.ToLower(text), f) {
				continue
			}
			rows = append(rows, row{item: it, groupKey: g.Identity, relationship: relations[app.EntryIdentity(e.Machine, s.Key.String())]})
		}
		if len(rows) == 0 {
			continue
		}
		h := g.Name
		if m.deps.App.Cfg.List.GroupBy == "family" {
			if name := m.deps.App.Cfg.FamilyNames[g.Identity]; name != "" {
				h = name
			}
			h += fmt.Sprintf(" · %d branches", len(g.Items))
		}
		if g.Remote != "" {
			h += "  " + g.Remote
		}
		if g.Local != "" {
			h += "  · here: " + g.Local
		} else if m.deps.App.Cfg.List.GroupBy == "repository" && g.Identity != "" && !strings.HasPrefix(g.Identity, "local:") {
			h += "  · not cloned here"
		}
		m.rows = append(m.rows, row{header: h, groupKey: g.Identity})
		if !m.collapsed[g.Identity] {
			m.rows = append(m.rows, rows...)
		}
	}
	m.cursor = m.nextSelectable(0, 1)
	m.offset = 0
}

func (m *model) nextSelectable(from, dir int) int {
	for i := from; i >= 0 && i < len(m.rows); i += dir {
		if m.rows[i].item != nil || m.deps.App.Cfg.List.GroupBy == "family" || m.deps.App.Cfg.List.GroupBy == "account" {
			return i
		}
	}
	return m.cursor
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case machinesDone:
		if msg.gen == m.machines.gen {
			m.machines.list, m.machines.loading = msg.list, false
			m.machines.cursor = min(m.machines.cursor, max(0, len(msg.list)-1))
		}
		return m, nil
	case reviewedPlanDone:
		if msg.generation != m.planGeneration {
			switch done := msg.msg.(type) {
			case planDone:
				if done.inv != nil {
					done.inv.Close()
				}
			case returnPlanDone:
				if done.push != nil {
					done.push.Close()
				}
			}
			return m, nil
		}
		return m.Update(msg.msg)
	case returnPlanDone:
		m.returnPush = msg.push
		if msg.err != nil {
			return m.Update(planDone{err: msg.err})
		}
		return m.Update(planDone{plan: msg.push.Plan})
	case accountsDone:
		if msg.inv != nil {
			if m.inv != nil {
				m.inv.Close()
			}
			m.inv = msg.inv
			m.buildRows()
		}
		m.accts.busy = false
		if msg.err != nil {
			m.accts.problem = msg.err.Error()
			return m, nil
		}
		m.accts.problem = ""
		m.accts.rows = msg.rows
		if m.accts.choosing {
			m.accts.rows = nil
			if local := m.inv.Local(); local != nil && local.Host() != nil {
				for _, p := range msg.rows {
					if p.Endpoint == local.Host().Facts.Endpoint {
						m.accts.rows = append(m.accts.rows, p)
					}
				}
			}
		}
		if q := strings.ToLower(m.accts.filter); q != "" {
			filtered := m.accts.rows[:0]
			for _, p := range m.accts.rows {
				label := p.Name + " " + p.Machine + " " + string(p.Agent) + " " + strings.Join(p.Tags, " ")
				if p.Account != nil {
					label += " " + p.Account.Email
				}
				if q == "@untagged" && len(p.Tags) == 0 || q != "@untagged" && strings.Contains(strings.ToLower(label), q) {
					filtered = append(filtered, p)
				}
			}
			m.accts.rows = filtered
		}
		m.accts.rebuild()
	case accountLoginReady:
		c := msg.command
		m.exit = &Exit{Account: msg.profile, RunDir: c.Dir, RunArgv: c.Argv, Env: c.Env, Unset: c.Unset}
		return m, tea.Quit
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case discoveryRequested:
		if m.mode == modeBrowse && !m.planning && !m.scanning {
			return m, m.discover(app.ScanOptions{Hosts: []string{app.LocalName()}})
		}
		return m, nil
	case scanPartial:
		if msg.generation != m.scanGeneration {
			return m, nil
		}
		if m.planning || m.mode != modeLoading && m.mode != modeBrowse {
			return m, nil
		}
		identity := ""
		if m.cursor < len(m.rows) && m.rows[m.cursor].item != nil {
			e := m.rows[m.cursor].item.Entry
			identity = app.EntryIdentity(e.Machine, e.Session.Key.String())
		}
		m.inv = msg.inv
		m.mode = modeBrowse
		m.buildRows()
		for i, r := range m.rows {
			if r.item != nil && app.EntryIdentity(r.item.Entry.Machine, r.item.Entry.Session.Key.String()) == identity {
				m.cursor = i
				break
			}
		}
	case scanDone:
		if msg.generation != 0 && msg.generation != m.scanGeneration {
			msg.inv.Close()
			return m, nil
		}
		m.scanning = false
		if m.planning || m.mode != modeLoading && m.mode != modeBrowse {
			msg.inv.Close()
			return m, nil
		}
		identity := ""
		if m.cursor < len(m.rows) && m.rows[m.cursor].item != nil {
			e := m.rows[m.cursor].item.Entry
			identity = app.EntryIdentity(e.Machine, e.Session.Key.String())
		}
		if m.inv != nil {
			m.inv.Close()
		}
		m.inv = msg.inv
		m.mode = modeBrowse
		m.buildRows()
		for i, r := range m.rows {
			if r.item != nil && app.EntryIdentity(r.item.Entry.Machine, r.item.Entry.Session.Key.String()) == identity {
				m.cursor = i
				break
			}
		}
		if j := m.deps.Hop; j != "" {
			m.deps.Hop = ""
			m.showHop(j)
		} else if j := m.deps.Adopted; j != "" {
			m.deps.Adopted = ""
			if f, err := m.deps.App.Adopt(context.Background(), j, false); err == nil {
				b := m.deps.App.Brought(f)
				m.brought, m.mode = &b, modeBrought
			}
		}
	case pickedDone:
		e := msg.entry
		m.picked = &e
		return m.Update(msg.plan)
	case undoDone:
		if msg.err != nil {
			m.err, m.mode = msg.err, modeError
			return m, nil
		}
		m.brought, m.notice, m.mode = nil, "", modeLoading
		return m, m.Init()
	case treeDone:
		m.treeLoading = false
		m.treeErr = msg.err
		if msg.err == nil {
			gs := msg.summary
			m.treeSummary = &gs
		}
		return m, nil
	case planDone:
		m.planOffset = 0
		if msg.inv != nil {
			if m.inv != nil {
				m.inv.Close()
			}
			m.inv = msg.inv
		}
		m.planning = false
		if msg.err != nil {
			m.err, m.mode = msg.err, modeError
		} else {
			m.plan, m.input, m.mode = msg.plan, msg.input, modePlan
			if len(msg.plan.Destinations) > 0 || m.opts.TargetSession == "" {
				m.destinations = msg.plan.Destinations
			}
		}
	case briefEdited:
		return m.briefDone(msg)
	case stepRun:
		return m.runStep(msg)
	case stepRan:
		return m.stepDone(msg)
	case tea.PasteMsg:
		if m.stepPaste != nil {
			m.stepPaste.text += strings.TrimSpace(msg.Content)
		}
	case applyDone:
		if msg.res != nil && msg.res.Hop != nil {
			m.result, m.mode = msg.res, modeDone // waiting, done, or stopped: the hop's view says
			return m, nil
		}
		if msg.res != nil && msg.res.Handoff != nil {
			m.result, m.mode = msg.res, modeDone // a failed step is shown with the steps
			return m, nil
		}
		if msg.err != nil {
			m.err, m.mode = msg.err, modeError
			break
		}
		m.result, m.mode = msg.res, modeDone
		if f := msg.res.Fetch; f != nil && f.Outcome == move.FetchComplete {
			// Written here at once (no terminal step): show what came back.
			if rec, err := m.deps.App.Adopt(context.Background(), msg.res.Journal, false); err == nil {
				b := m.deps.App.Brought(rec)
				m.brought, m.mode = &b, modeBrought
			}
		}
	case tea.KeyPressMsg:
		return m.key(msg.String())
	}
	return m, nil
}

func (m *model) key(k string) (tea.Model, tea.Cmd) {
	if m.stepPaste != nil {
		return m.stepPasteKey(k)
	}
	if k == "ctrl+c" {
		return m, tea.Quit
	}
	if m.mode == modeAccounts {
		return m.accountKeys(k)
	}
	if m.mode == modeMachines {
		return m.machineKeys(k)
	}
	if m.pasting {
		return m.pasteKey(k)
	}
	if m.mode == modeBrought {
		return m.broughtKeys(k)
	}
	if m.ho.picking {
		return m.pickKeys(k)
	}
	if m.mode == modePlan && m.plan.Kind == move.KindHandoff {
		return m.handoffKeys(k)
	}
	if m.mode == modePlan && m.plan.Kind == move.KindHop {
		return m.hopKeys(k)
	}
	if m.mode == modeDone && m.plan.Kind == move.KindHop {
		return m.hopDoneKeys(k)
	}
	if m.mode == modeDone && m.plan.Kind == move.KindHandoff {
		return m.handoffDoneKeys(k)
	}
	if m.editing {
		switch k {
		case "enter", "esc":
			m.editing = false
		case "backspace":
			if len(m.filter) > 0 {
				m.filter = m.filter[:len(m.filter)-1]
			}
			m.buildRows()
		default:
			if len(k) == 1 {
				m.filter += k
				m.buildRows()
			} else if k == "space" {
				m.filter += " "
				m.buildRows()
			}
		}
		return m, nil
	}
	switch m.mode {
	case modeReturns:
		return m.returnKeys(k)
	case modeTree:
		return m.treeKeys(k)
	case modeJourney:
		switch k {
		case "q", "esc", "h":
			m.mode = modeBrowse
		case "up", "k":
			m.journeyOffset = max(0, m.journeyOffset-1)
		case "down", "j":
			m.journeyOffset = min(max(0, len(m.journeyLines())-max(1, m.height-5)), m.journeyOffset+1)
		case "pgdown":
			m.journeyOffset = min(max(0, len(m.journeyLines())-max(1, m.height-5)), m.journeyOffset+max(1, m.height-5))
		case "pgup":
			m.journeyOffset = max(0, m.journeyOffset-max(1, m.height-5))
		}
	case modeBrowse:
		if k != "U" {
			m.unblockArmed = ""
		}
		switch k {
		case "U":
			if m.cursor < len(m.rows) && m.rows[m.cursor].item != nil {
				e := m.rows[m.cursor].item.Entry
				ro := m.deps.App.Role(e)
				if ro == nil || e.Departure == nil || e.Machine != app.LocalName() {
					break
				}
				id := e.Machine + "\x00" + e.Session.Key.String()
				switch {
				case ro.Word == "Unblocked":
					var err error
					var count int
					if e.Session.Subagents > 0 {
						keys, rerr := m.deps.App.RestoreTreeBlock(context.Background(), m.inv, e)
						err, count = rerr, len(keys)
					} else {
						err = m.deps.App.RestoreBlock(e.Session.Key)
					}
					if err != nil {
						m.guardNote = "could not block again: " + err.Error()
					} else if count > 0 {
						m.guardNote = fmt.Sprintf("Blocked %d session(s) in tree until you move it back.", count)
					} else {
						m.guardNote = "Blocked again until you move it back."
					}
				case ro.Kind != "blocked":
				case m.unblockArmed != id:
					m.unblockArmed = id
				default:
					m.unblockArmed = ""
					var err error
					var count int
					if e.Session.Subagents > 0 {
						keys, rerr := m.deps.App.ReleaseTree(context.Background(), m.inv, e)
						err, count = rerr, len(keys)
					} else {
						err = m.deps.App.ReleaseOriginal(e.Session.Key, e.Departure.Operation)
					}
					if err != nil {
						m.guardNote = "could not remove the block: " + err.Error()
					} else if count > 0 {
						m.guardNote = fmt.Sprintf("Removed block across %d session(s) in tree. Continuing here makes copies diverge; U blocks again.", count)
					} else {
						m.guardNote = "Block removed. Continuing here makes the copies diverge; U blocks it again."
					}
				}
			}
		case "R":
			m.openReturns()
		case "m":
			m.mode = modeMachines
			return m, m.loadMachines(false)
		case "D":
			if m.cursor < len(m.rows) && m.rows[m.cursor].item != nil {
				c, err := m.deps.App.Resume(m.inv, m.rows[m.cursor].item.Entry, agent.ResumeOptions{App: true})
				if err != nil {
					m.err = err
					m.mode = modeError
					return m, nil
				}
				m.exit = &Exit{Desktop: true, RunArgv: c.Argv, RunDir: c.Dir, Env: c.Env, Unset: c.Unset}
				return m, tea.Quit
			}
		case "a":
			m.mode = modeAccounts
			m.accts = accountView{}
			return m, m.loadAccounts()
		case "A":
			if m.cursor < len(m.rows) && m.rows[m.cursor].item != nil {
				m.sel = m.rows[m.cursor]
				m.mode = modeAccounts
				m.accts = accountView{choosing: true}
				m.opts = m.deps.App.DefaultOptions()
				return m, m.loadAccounts()
			}
		case "t":
			if m.cursor < len(m.rows) && m.rows[m.cursor].item != nil && m.rows[m.cursor].item.Entry.Cloud == nil {
				m.sel = m.rows[m.cursor]
				m.openTree(m.rows[m.cursor].item.Entry)
				return m, m.discoverTreeCmd()
			}
		case "h":
			if m.cursor < len(m.rows) && m.rows[m.cursor].item != nil && m.rows[m.cursor].item.Entry.Lineage != nil {
				m.sel, m.mode, m.journeyOffset = m.rows[m.cursor], modeJourney, 0
			}
		case "q", "esc":
			return m, tea.Quit
		case "up", "k":
			m.cursor = m.nextSelectable(m.cursor-1, -1)
		case "down", "j":
			m.cursor = m.nextSelectable(m.cursor+1, 1)
		case "pgdown":
			m.cursor = m.nextSelectable(min(m.cursor+m.listHeight(), len(m.rows)-1), -1)
		case "pgup":
			m.cursor = m.nextSelectable(max(m.cursor-m.listHeight(), 0), 1)
		case "/":
			m.editing = true
		case "left", "right":
			if m.cursor < len(m.rows) && (m.deps.App.Cfg.List.GroupBy == "family" || m.deps.App.Cfg.List.GroupBy == "account") {
				groupKey := m.rows[m.cursor].groupKey
				if m.collapsed == nil {
					m.collapsed = map[string]bool{}
				}
				m.collapsed[groupKey] = k == "left"
				m.saveFamilyGrouping()
				m.buildRows()
				for i, r := range m.rows {
					if r.groupKey == groupKey {
						m.cursor = i
						break
					}
				}
			}
		case "g":
			switch m.deps.App.Cfg.List.GroupBy {
			case "family":
				m.deps.App.Cfg.List.GroupBy = "account"
			case "account":
				m.deps.App.Cfg.List.GroupBy = "repository"
			default:
				m.deps.App.Cfg.List.GroupBy = "family"
			}
			m.saveFamilyGrouping()
			m.buildRows()
		case "r":
			m.mode = modeLoading
			return m, m.Init()
		case "enter":
			if m.cursor < len(m.rows) && m.rows[m.cursor].item == nil && m.deps.App.Cfg.List.GroupBy == "family" {
				group := m.rows[m.cursor].groupKey
				m.collapsed[group] = !m.collapsed[group]
				m.saveFamilyGrouping()
				m.buildRows()
				for i, row := range m.rows {
					if row.groupKey == group {
						m.cursor = i
						break
					}
				}
				return m, nil
			}
			if m.cursor < len(m.rows) && m.rows[m.cursor].item != nil {
				m.returnTo = nil
				m.resetPlanTreeOpts()
				m.opts.Bounded = false
				m.sel, m.target, m.picked, m.ho = m.rows[m.cursor], "", nil, handoff{}
				m.opts.TargetSession, m.destinations = "", nil
				return m, m.planCmd()
			}
		case "c":
			m.openHandoff()
		case "b":
			if m.cursor < len(m.rows) && m.rows[m.cursor].item != nil {
				e := m.rows[m.cursor].item.Entry
				if e.Cloud != nil || !m.continues(e.Agent) {
					break
				}
				m.sel, m.target, m.picked, m.ho = m.rows[m.cursor], "", nil, handoff{}
				m.returnTo = nil
				m.opts = m.deps.App.DefaultOptions()
				m.resetPlanTreeOpts()
				m.opts.Bounded = true
				if e.Machine == app.LocalName() && e.Profile != nil {
					m.opts.TargetProfile = e.Profile.ID
				}
				return m, m.planCmd()
			}
		case "i":
			if m.cursor < len(m.rows) && m.rows[m.cursor].item != nil {
				m.returnTo = nil
				m.resetPlanTreeOpts()
				m.opts.Bounded = false
				m.sel, m.target, m.picked, m.ho = m.rows[m.cursor], "", nil, handoff{}
				m.opts.TargetSession, m.destinations = "", nil
				if m.target = m.nextAgent(); m.target != "" {
					return m, m.planCmd()
				}
			}
		case "p":
			if m.partialCloud() != nil {
				m.pasting, m.paste = true, ""
			}
		case "f":
			if c := m.partialCloud(); c != nil {
				m.target = ""
				return m, m.fetchCmd(c.Name, "")
			}
		}
	case modePlan:
		if k == "R" && (m.planning || m.returnTo != nil || m.plan.Kind == move.KindContinue || m.plan.Continue != nil) {
			return m, nil
		}
		if m.returnTo != nil && (k == "a" || k == "A" || k == "d" || k == "R") {
			return m, nil
		}
		if m.plan.Kind == move.KindFetch && !m.planning {
			if mm, cmd, ok := m.fetchKeys(k); ok {
				return mm, cmd
			}
		}
		switch k {
		case "down", "up", "pgdown", "pgup", "home", "end":
			if m.plan.Continue != nil && m.plan.Continue.Comparison != nil {
				switch k {
				case "down":
					m.planOffset++
				case "up":
					m.planOffset = max(0, m.planOffset-1)
				case "pgdown":
					m.planOffset += max(1, m.height/2)
				case "pgup":
					m.planOffset = max(0, m.planOffset-max(1, m.height/2))
				case "home":
					m.planOffset = 0
				case "end":
					var body strings.Builder
					m.viewPlanBody(&body)
					m.planOffset = strings.Count(ansi.Wrap(body.String(), max(20, m.width), ""), "\n")
				}
			}
		case "esc", "q":
			m.closeReturnPush()
			m.planGeneration++
			m.planning = false
			m.returnTo = nil
			m.opts.Conflict = ""
			m.mode = modeBrowse
		case "y", "enter":
			if !m.planning && m.canConfirmPlan() { // never the plan being replaced
				m.mode = modeApplying
				return m, m.applyCmd()
			}
		case "d":
			if !m.planning && m.cycleDestination() {
				return m, m.planCmd()
			}
		case "N":
			if !m.planning && m.plan.ReviewNewSession {
				m.opts.TargetSession, m.opts.Conflict = "", ""
				m.opts.NewReplica, m.opts.Fork = true, false
				return m, m.planCmd()
			}
		case "c":
			m.opts.Clone = !m.opts.Clone
			return m, m.planCmd()
		case "A":
			m.mode = modeAccounts
			m.accts = accountView{choosing: true}
			return m, m.loadAccounts()
		case "D":
			m.opts.App = !m.opts.App
			return m, m.planCmd()
		case "a":
			m.opts.TargetProfile = ""
			m.target = m.nextAgent()
			m.opts.TargetSession, m.destinations = "", nil
			return m, m.planCmd()
		case "w":
			m.opts.Worktree = map[move.WorktreeMode]move.WorktreeMode{move.WorktreeAuto: move.WorktreeCreate,
				move.WorktreeCreate: move.WorktreeMain, move.WorktreeMain: move.WorktreeAuto}[m.opts.Worktree]
			return m, m.planCmd()
		case "r":
			m.opts.RemoteControl = !m.opts.RemoteControl
			return m, m.planCmd()
		case "n":
			m.opts.Notify = !m.opts.Notify
			return m, m.planCmd()
		case "f":
			m.opts.Fork = !m.opts.Fork
			return m, m.planCmd()
		case "x":
			m.opts.Redact = !m.opts.Redact
			return m, m.planCmd()
		case "s":
			m.opts.SyncCode = !m.opts.SyncCode
			return m, m.planCmd()
		case "p":
			m.opts.Push = !m.opts.Push
			return m, m.planCmd()
		case "k":
			m.opts.StopLocal = !m.opts.StopLocal
			return m, m.planCmd()
		case "o":
			m.opts.Limits.Older = map[bool]string{true: ir.OlderExtract, false: ir.OlderRecent}[m.opts.Limits.Normalize().Older == ir.OlderRecent]
			return m, m.planCmd()
		case "b":
			m.opts.Limits.ContextBudget = nextBudget(m.opts.Limits.ContextBudget)
			return m, m.planCmd()
		case "R":
			m.opts.Conflict = map[bool]string{true: "", false: move.ConflictReplace}[m.opts.Conflict == move.ConflictReplace]
			return m, m.planCmd()
		case "B":
			if m.planning || m.plan.Conflict == "" && m.plan.HistoryChanged == "" && m.opts.Conflict == "" {
				return m, nil
			}
			m.opts.Conflict = move.ConflictKeepBoth
			return m, m.planCmd()
		case "C":
			if !m.planning && m.hasPlanGraphControls() {
				next := !m.opts.IncludeChildren()
				m.opts.WithChildren = &next
				return m, m.planCmd()
			}
		case "F":
			if !m.planning && m.hasPlanGraphControls() {
				m.opts.WithForks = !m.opts.WithForks
				return m, m.planCmd()
			}
		case "L":
			if !m.planning && m.hasPlanGraphControls() {
				m.opts.SkipLive = !m.opts.SkipLive
				return m, m.planCmd()
			}
		}
	case modeDone:
		if m.returnTo != nil && !m.returnTo.Local && k == "enter" {
			return m, nil
		}
		if m.plan.Kind == move.KindFetch {
			switch k {
			case "enter":
				if m.result.Fetch.Outcome == move.FetchWaiting {
					r := m.plan.Fetch.Run
					m.exit = &Exit{RunDir: r.Dir, RunArgv: r.Argv, Env: r.Env, Unset: r.Unset, Adopt: m.result.Journal}
					return m, tea.Quit
				}
			case "c":
				m.copied = true
				return m, tea.SetClipboard(m.result.Command)
			case "u":
				return m, m.undoCmd(m.result.Journal)
			case "q", "esc":
				return m, tea.Quit
			}
			return m, nil
		}
		if m.restartAsk {
			m.restartAsk = false
			if k != "y" && k != "Y" {
				return m, nil
			}
			c, err := m.restartResume()
			if err != nil {
				m.err, m.mode = err, modeError
				return m, nil
			}
			m.exit = &Exit{RunDir: c.Dir, RunArgv: c.Argv, Env: c.Env, Unset: c.Unset, Key: m.plan.Placement.Key, Title: m.plan.Title, Agent: m.plan.Agent}
			return m, tea.Quit
		}
		switch k {
		case "enter":
			if len(m.plan.Resume.Argv) == 0 && m.result.RestartsService && (m.returnTo == nil || m.returnTo.Local) {
				m.restartAsk = true // opening it would restart the agent's background service: ask
				return m, nil
			}
			if len(m.plan.Resume.Argv) == 0 {
				return m, tea.Quit // the target refused its resume command (a warning says why)
			}
			m.exit = &Exit{Desktop: m.opts.App, RunDir: m.plan.Resume.Dir, RunArgv: m.plan.Resume.Argv, Prompt: m.result.PromptFile,
				Env: m.plan.Resume.Env, Unset: m.plan.Resume.Unset, Key: m.plan.Placement.Key, Title: m.plan.Title, Agent: m.plan.Agent}
			return m, tea.Quit
		case "c":
			m.copied = true
			return m, tea.SetClipboard(m.result.Command)
		case "q", "esc":
			return m, tea.Quit
		}
	case modeError:
		switch k {
		case "q":
			return m, tea.Quit
		default:
			m.closeReturnPush()
			m.returnTo = nil
			m.err, m.mode = nil, modeBrowse
		}
	case modeLoading, modeApplying:
		if k == "q" {
			return m, tea.Quit
		}
	}
	m.scroll()
	return m, nil
}

func (m *model) planCmd() tea.Cmd {
	if m.returnTo != nil && !m.returnTo.Local {
		return m.trackPlan(m.returnPushPlanCmd())
	}
	if m.ho.cloud != "" {
		return m.handoffPlanCmd()
	}
	if m.picked != nil {
		return m.trackPlan(m.replan())
	}
	m.planning = true
	a, inv, e, target, opts := m.deps.App, m.inv, m.sel.item.Entry, m.target, m.opts
	return m.trackPlan(func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		var owned *app.Inventory
		if e.Cached || inv.Discovering {
			fresh, entry, err := a.FreshSelection(ctx, e)
			if err != nil {
				return planDone{err: err}
			}
			inv, e, owned = fresh, entry, fresh
		}
		p, in, err := a.Plan(ctx, inv, e, target, opts)
		return planDone{plan: p, input: in, err: err, inv: owned}
	})
}

func (m *model) trackPlan(cmd tea.Cmd) tea.Cmd {
	m.planGeneration++
	generation := m.planGeneration
	return func() tea.Msg { return reviewedPlanDone{generation, cmd()} }
}

func (m *model) canConfirmPlan() bool {
	p := m.plan
	if len(p.Blockers) != 0 {
		return false
	}
	if p.Conflict != "" && (p.Kind == move.KindContinue || p.Continue != nil || m.returnTo != nil) {
		return m.opts.Conflict == move.ConflictKeepBoth && p.Options.Conflict == move.ConflictKeepBoth
	}
	return true
}

func (m *model) applyCmd() tea.Cmd {
	if push := m.returnPush; push != nil {
		m.returnPush = nil
		return func() tea.Msg {
			defer push.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
			defer cancel()
			res, err := push.Commit(ctx)
			if err != nil {
				return applyDone{err: err}
			}
			res.Result.Journal = res.Journal
			return applyDone{res: res.Result}
		}
	}
	a, p, in := m.deps.App, m.plan, m.input
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		res, err := a.Apply(ctx, p, in, nil)
		if err == nil && p.Handoff != nil && a.RememberEnv(p) {
			_ = config.Save(a.Cfg)
		}
		return applyDone{res, err}
	}
}

// nextAgent cycles the agent to continue in: the session's own, then each other agent
// installed here that can take a conversation.
func (m *model) nextAgent() agent.ID {
	here := m.inv.Local()
	if here == nil {
		return ""
	}
	own := m.sel.item.Entry.Agent
	var cands []agent.ID
	seen := map[agent.ID]bool{}
	for _, a := range here.Agents {
		mod, ok := m.deps.App.Module(a.Agent)
		if seen[a.Agent] || a.Agent == own || !a.Install.Present || !ok || !agent.Has(mod, agent.CapWrite) {
			continue
		}
		seen[a.Agent] = true
		cands = append(cands, a.Agent)
	}
	cur := m.target
	if om, ok := m.deps.App.Module(own); ok && !agent.Has(om, agent.CapWrite) {
		// A cloud-only agent keeps nothing here: its text goes into one of the others, the
		// plan's (its default) first.
		if cur == "" && m.plan != nil && m.plan.Fetch != nil {
			cur = m.plan.Fetch.ContinueIn
		}
		for i, id := range cands {
			if id == cur {
				return cands[(i+1)%len(cands)]
			}
		}
		if len(cands) > 0 {
			return cands[0]
		}
		return ""
	}
	if cur == "" {
		cur = own
	}
	all := append([]agent.ID{own}, cands...)
	for i, id := range all {
		if id == cur {
			next := all[(i+1)%len(all)]
			if next == own {
				return ""
			}
			return next
		}
	}
	return ""
}

func (m *model) listHeight() int {
	h := m.height - 12
	if m.inv != nil {
		// Reserve the selected detail and help as actually rendered, including
		// movement/return lines and wrapping in a small terminal.
		var detail strings.Builder
		w := max(m.width, 80)
		m.viewBrowseDetail(&detail, w)
		lines := 0
		for _, line := range strings.Split(strings.TrimSuffix(detail.String(), "\n"), "\n") {
			lines += max(1, (lipgloss.Width(line)+w-1)/w)
		}
		h = m.height - 3 - lines // title, machine summary, filter
	}
	return max(1, h)
}

func (m *model) scroll() {
	h := m.listHeight()
	if m.cursor < m.offset {
		m.offset = m.cursor
		if m.offset > 0 && m.rows[m.offset-1].header != "" {
			m.offset--
		}
	}
	if m.cursor >= m.offset+h {
		m.offset = m.cursor - h + 1
	}
}

var (
	accent   = lipgloss.Color("#2bb3a3")
	dim      = lipgloss.NewStyle().Foreground(lipgloss.Color("#8a8778"))
	bold     = lipgloss.NewStyle().Bold(true)
	headerSt = lipgloss.NewStyle().Foreground(accent).Bold(true)
	selSt    = lipgloss.NewStyle().Background(lipgloss.Color("#0b6b62")).Foreground(lipgloss.Color("#ffffff"))
	warnSt   = lipgloss.NewStyle().Foreground(lipgloss.Color("#e3b341"))
	errSt    = lipgloss.NewStyle().Foreground(lipgloss.Color("#e0605a"))
	okSt     = lipgloss.NewStyle().Foreground(lipgloss.Color("#5cb85c"))
	liveSt   = lipgloss.NewStyle().Foreground(lipgloss.Color("#8fd19e"))
)

func (m *model) View() tea.View {
	var b strings.Builder
	title := bold.Render("hopsesh") + dim.Render("  coding-agent sessions on your machines")
	b.WriteString(title + "\n")
	switch m.mode {
	case modeLoading:
		fmt.Fprintf(&b, "\n  Scanning this machine and %d allowed machine(s)… %s\n", countAllowed(m.deps.App), dim.Render(time.Since(m.started).Truncate(time.Second).String()))
	case modeBrowse:
		if m.scanning {
			fmt.Fprintf(&b, "  %d sessions found · checking for changes…\n", len(m.inv.Entries))
		}
		m.viewBrowse(&b)
	case modeReturns:
		m.viewReturns(&b)
	case modeAccounts:
		m.viewAccounts(&b)
	case modeMachines:
		b.WriteString(renderMachines(m.machines, m.width))
	case modeJourney:
		m.viewJourney(&b)
	case modeTree:
		m.viewTree(&b)
	case modePlan:
		switch m.plan.Kind {
		case move.KindFetch:
			m.viewFetchPlan(&b)
		case move.KindHandoff:
			m.viewHandoffPlan(&b)
		case move.KindHop:
			m.viewHopPlan(&b)
		default:
			if m.plan.Continue != nil && m.plan.Continue.Comparison != nil {
				m.viewComparisonPlan(&b)
			} else {
				m.viewPlan(&b)
			}
		}
	case modeApplying:
		switch m.plan.Kind {
		case move.KindHandoff:
			if m.stepPaste != nil {
				m.viewStepPaste(&b)
				break
			}
			fmt.Fprintf(&b, "\n  Handing %q off to %s… (snapshot, push, start the cloud session)\n", m.plan.Title, m.plan.Handoff.CloudTitle)
			if t := m.plan.Handoff.Terminal; t != "" {
				b.WriteString("  " + dim.Render(t) + "\n")
			}
		case move.KindFetch:
			fmt.Fprintf(&b, "\n  Preparing a worktree for %q…\n", m.plan.Title)
		case move.KindHop:
			if m.stepPaste != nil {
				m.viewStepPaste(&b)
				break
			}
			fmt.Fprintf(&b, "\n  Handing %q on to %s: bringing it here first…\n", m.plan.Title, m.plan.Hop.ToTitle)
		default:
			fmt.Fprintf(&b, "\n  Moving %q… (copying or converting, rewriting, verifying)\n", m.plan.Title)
		}
	case modeDone:
		switch m.plan.Kind {
		case move.KindHop:
			m.viewHopDone(&b)
		case move.KindHandoff:
			m.viewHandoffDone(&b)
		case move.KindFetch:
			m.viewFetchDone(&b)
		default:
			m.viewDone(&b)
		}
	case modeBrought:
		m.viewBrought(&b)
	case modeError:
		fmt.Fprintf(&b, "\n  %s\n\n  %s\n", errSt.Render("Error"), m.err)
		b.WriteString(dim.Render("\n  any key: back · q: quit\n"))
	}
	v := tea.NewView(b.String())
	v.AltScreen = true
	return v
}

func countAllowed(a *app.App) int {
	n := 0
	for _, h := range a.Cfg.Hosts {
		if h.Allowed {
			n++
		}
	}
	return n
}

func (m *model) viewBrowse(b *strings.Builder) {
	var mach []string
	newest := app.NewestHopsesh(m.inv)
	for _, mc := range m.inv.Machines {
		n := 0
		for _, e := range m.inv.Entries {
			if e.Machine == mc.Name {
				n++
			}
		}
		if mc.Status == app.StatusOK {
			v := mc.HopseshVersion()
			mark := hopMark(v != "", m.deps.App.Receiving(mc), app.Behind(v, newest))
			if mark != "" {
				mark = " " + mark
			}
			mach = append(mach, okSt.Render("●")+" "+mc.Name+mark+fmt.Sprintf(" %d", n))
		} else {
			mach = append(mach, errSt.Render("●")+" "+mc.Name+" "+mc.Status)
		}
	}
	for _, c := range m.shownClouds() {
		mach = append(mach, cloudHeader(c))
	}
	b.WriteString(dim.Render(fmt.Sprintf("%d sessions · ", len(m.inv.Entries))) + strings.Join(mach, "   ") + "\n")
	switch pc := m.partialCloud(); {
	case m.pasting:
		b.WriteString("  paste a link: " + m.paste + "▏" + dim.Render("  (enter: plan it · esc: cancel)") + "\n")
	case m.editing || m.filter != "":
		cur := ""
		if m.editing {
			cur = "▏"
		}
		b.WriteString("  / " + m.filter + cur + "\n")
	case pc != nil:
		b.WriteString(dim.Render(truncate(fmt.Sprintf("  %s: the sessions hopsesh started or brought here, and Remote Control mirrors · %s shows the rest: f find in %s · p paste a link",
			pc.Name, pc.AgentName, pc.AgentName), max(m.width, 80)-1)) + "\n")
	default:
		b.WriteString("\n")
	}
	h := m.listHeight()
	end := min(len(m.rows), m.offset+h)
	w := max(m.width, 80)
	for i := m.offset; i < end; i++ {
		r := m.rows[i]
		if r.header != "" {
			label := headerSt.Render(truncate(map[bool]string{true: "▸ ", false: "▾ "}[m.collapsed[r.groupKey]]+r.header, w-2))
			if i == m.cursor {
				label = selSt.Render(padRight(label, w-1))
			}
			b.WriteString(label + "\n")
			continue
		}
		e := r.item.Entry
		s := e.Session
		status := e.Status()
		if strings.HasPrefix(status, "continued ") {
			status = "previously " + status
		}
		if ro := m.deps.App.Role(e); ro != nil && e.Departure != nil {
			status = ro.Glyph + " " + ro.Word + " · " + ro.Line
		}
		switch {
		case e.Live.State == agent.Live:
			status = liveSt.Render(status)
		case e.Cloud != nil:
			status = cloudSt.Render(status)
		}
		if mr := s.Mirror; mr != nil {
			status += dim.Render(" · " + mirrorWords(mr))
		}
		if s.Subagents > 0 {
			status += dim.Render(fmt.Sprintf(" (+%d sub)", s.Subagents))
		}
		title := s.Title
		if m.deps.App != nil && m.deps.App.Cfg.List.GroupBy == "family" {
			relation := r.relationship
			if relation.Depth > 0 {
				title = strings.Repeat("  ", min(3, relation.Depth)) + "↳ " + title
			}
		}
		line := fmt.Sprintf("  %-12s %-11s %-40s %-9s %s", truncate(e.Machine, 12), truncate(e.AgentName, 11), truncate(title, 40), ago(s.LastActivity), status)
		line = truncate(line, w-1)
		if i == m.cursor {
			line = selSt.Render(padRight(truncate(line, w-1), w-1))
		}
		b.WriteString(line + "\n")
	}
	for i := end - m.offset; i < h; i++ {
		b.WriteString("\n")
	}
	m.viewBrowseDetail(b, w)
}

func (m *model) viewBrowseDetail(b *strings.Builder, w int) {
	if m.cursor < len(m.rows) && m.rows[m.cursor].item != nil {
		it := m.rows[m.cursor].item
		e := it.Entry
		s := e.Session
		b.WriteString(dim.Render(strings.Repeat("─", min(w, 120))) + "\n")
		fmt.Fprintf(b, "  %s  %s\n", bold.Render(truncate(s.Title, w-24)), dim.Render(s.Key.String()))
		if e.Profile != nil {
			fmt.Fprintf(b, "  %s\n", app.OwnerLine(m.inv.Logins().OwnerOf(e), e.Profile))
		}
		if c := e.Cloud; c != nil {
			head := e.Location.Name + " · " + e.AgentName + " · " + e.Status() + "  "
			fmt.Fprintf(b, "  %s%s\n", cloudSt.Render(head), link(c.URL, truncate(c.URL, w-6-len([]rune(head)))))
			var bits []string
			if c.Repo != "" {
				bits = append(bits, c.Repo)
			}
			if c.Branch != "" {
				bits = append(bits, "branch "+c.Branch)
			}
			if e.Checkout != "" {
				bits = append(bits, "here at "+e.Checkout)
			}
			if len(bits) > 0 {
				fmt.Fprintf(b, "  %s\n", dim.Render(truncate(strings.Join(bits, " · "), w-4)))
			}
			fmt.Fprintf(b, "  %s\n", dim.Render("enter: bring it here · i: and continue in another agent · c: hand it on to another cloud"))
			if m.ho.picking {
				m.viewPicker(b)
				return
			}
			b.WriteString(dim.Render("\n  ↑↓ move · enter bring here · i bring and continue in · c hand on · / search · g family/repository · r refresh · q quit\n"))
			return
		}
		fmt.Fprintf(b, "  %s  %s %s  %s\n", e.Machine, e.AgentName, s.AgentVersion, s.CWD)
		if ro := m.deps.App.Role(e); ro != nil {
			fmt.Fprintf(b, "  %s %s · %s\n", ro.Glyph, ro.Word, truncate(ro.Line, w-20))
			if e.Machine == app.LocalName() {
				switch {
				case m.unblockArmed == e.Machine+"\x00"+e.Session.Key.String():
					fmt.Fprintf(b, "  %s\n", warnSt.Render("Remove the block? If you continue here the copies diverge, and moving back needs a comparison instead of a clean return. Press U again to remove it; any other key keeps it."))
				case ro.Kind == "blocked" && e.Session.Subagents > 0:
					fmt.Fprintf(b, "  %s\n", dim.Render("[U] remove block across tree…"))
				case ro.Kind == "blocked":
					fmt.Fprintf(b, "  %s\n", dim.Render("[U] remove block…"))
				case ro.Word == "Unblocked" && e.Session.Subagents > 0:
					fmt.Fprintf(b, "  %s\n", dim.Render("[U] block tree again"))
				case ro.Word == "Unblocked":
					fmt.Fprintf(b, "  %s\n", dim.Render("[U] block again"))
				}
			}
		}
		if m.guardNote != "" {
			fmt.Fprintf(b, "  %s\n", dim.Render(m.guardNote))
		}
		if s.Subagents > 0 {
			fmt.Fprintf(b, "  %s\n", dim.Render(fmt.Sprintf("sub-sessions: %d · [t] view tree", s.Subagents)))
		}
		if len(e.Returns) > 0 {
			fmt.Fprintf(b, "  [R] move back / show destination (%d choices; same branch)\n", len(e.Returns))
		}
		if m.deps.Describe != nil {
			if d := m.deps.Describe(e); d != "" {
				fmt.Fprintf(b, "  %s\n", d)
			}
		}
		fmt.Fprintf(b, "  %s\n", dim.Render(truncate("last prompt: “"+s.LastPrompt+"”", w-4)))
		if e.Lineage != nil {
			j := e.Lineage.Journey()
			fork := ""
			if j.Fork {
				fork = " · separate conversation"
			}
			fmt.Fprintf(b, "  %d transfers · %d round trips to origin · %d returns%s\n", j.Transfers, j.RoundTrips, j.Returns, fork)
			fmt.Fprintf(b, "  %d machine transfers · %d machine round trips\n", j.MachineTransfers, j.MachineRoundTrips)
		}
		if e.LineageError != "" {
			fmt.Fprintf(b, "  lineage unavailable: %s\n", e.LineageError)
		}
		if len(it.Copies) > 1 {
			var parts []string
			for _, c := range it.Copies {
				p := c.Machine + " " + c.AgentName
				switch {
				case c.Newest:
					p += " (newest)"
				case c.LeftBehind:
					p += " (moved on)"
				default:
					p += " (older)"
				}
				parts = append(parts, p)
			}
			fmt.Fprintf(b, "  %s\n", warnSt.Render(truncate("copies: "+strings.Join(parts, ", "), w-4)))
		}
	}
	if m.ho.picking {
		m.viewPicker(b)
		return
	}
	hint := "\n  ↑↓ move · enter bring here · i continue in · b bounded copy · t tree · c hand off · h journey · a accounts · A move account · m machines · / search · g family/repository/account · r refresh · q quit"
	if m.partialCloud() != nil {
		hint = "\n  ↑↓ move · enter resume/bring · i continue in · b bounded copy · t tree · c hand off · p paste a cloud link · f find in a cloud · m machines · / search · g family/repository/account · r refresh · q quit"
	}
	b.WriteString(dim.Render(hint) + "\n")
}

func (m *model) viewPlan(b *strings.Builder) {
	m.viewPlanBody(b)
	m.viewPlanFooter(b)
}

// Comparisons can exceed a small terminal. Keep the explicit choice and cancel
// outcome visible while scrolling evidence and repository/options details.
func (m *model) viewComparisonPlan(b *strings.Builder) {
	var body, footer strings.Builder
	m.viewPlanBody(&body)
	m.viewPlanFooter(&footer)
	width := max(20, m.width)
	lines := strings.Split(strings.TrimSuffix(ansi.Wrap(body.String(), width, ""), "\n"), "\n")
	foot := ansi.Wrap(footer.String(), width, "")
	if !strings.HasSuffix(foot, "\n") {
		foot += "\n"
	}
	height := max(1, m.height-1-strings.Count(foot, "\n")-1)
	m.planOffset = min(m.planOffset, max(0, len(lines)-height))
	b.WriteString(strings.Join(lines[m.planOffset:min(len(lines), m.planOffset+height)], "\n") + "\n")
	b.WriteString(dim.Render("  ↑↓ / pgup/pgdown scroll review") + "\n")
	b.WriteString(foot)
}

func (m *model) viewPlanBody(b *strings.Builder) {
	p := m.plan
	verb := "Move"
	if p.Kind == move.KindContinue {
		verb = "Continue in " + p.Agent
	}
	if p.NoWork {
		verb = "Sync lineage receipts for"
	}
	fmt.Fprintf(b, "\n  %s %q\n", bold.Render(verb), p.Title)
	if len(m.destinations) > 0 {
		b.WriteString("  [d] choose destination session:\n")
		for _, destination := range m.destinations {
			selected := "  "
			if m.opts.TargetSession == destination.Key.String() {
				selected = "→ "
			}
			fmt.Fprintf(b, "    %s%s · %s\n", selected, destination.Title, destination.Key.String())
		}
	}
	if m.planning {
		b.WriteString("  updating the plan…\n")
	}
	fmt.Fprintf(b, "  from  %s  %s (%s)\n  to    %s  %s\n", p.Source.Location, p.Source.CWD, p.Key.Agent, p.Target.Location, p.Target.CWD)
	if p.Continue != nil {
		m.viewComparison(b, p.Continue.Comparison)
	}
	r := p.Repo
	switch r.Action {
	case move.RepoUse:
		fmt.Fprintf(b, "  repo  %s at %s (on %s)\n", r.Identity, r.LocalPath, r.LocalBranch)
	case move.RepoClone:
		fmt.Fprintf(b, "  repo  %s → will clone into %s\n", r.Identity, r.LocalPath)
	case move.RepoNeedsClone:
		fmt.Fprintf(b, "  repo  %s is not here — press c to clone into %s\n", r.Identity, r.LocalPath)
	case move.RepoNone:
		if r.NoRemote {
			b.WriteString("  dir   a git repository without a remote\n")
		} else {
			b.WriteString("  dir   not a git repository\n")
		}
	case move.RepoWorkspace:
		fmt.Fprintf(b, "  dir   %s, a folder of %d repositories\n", r.LocalPath, len(r.Members))
		for _, mb := range r.Members {
			switch mb.Action {
			case move.RepoUse:
				fmt.Fprintf(b, "  repo  %s at %s\n", mb.Name(), mb.LocalPath)
			case move.RepoClone:
				fmt.Fprintf(b, "  repo  %s → will clone into %s\n", mb.Name(), mb.LocalPath)
			default:
				fmt.Fprintf(b, "  repo  %s is not here — press c to clone into %s\n", mb.Name(), mb.LocalPath)
			}
		}
	}
	if r.Worktree != "" {
		fmt.Fprintf(b, "  worktree → %s\n", r.Worktree)
	}
	if p.NoWork {
		fmt.Fprintf(b, "  existing session %s · 0 new messages, 0 transfers\n", p.Placement.Key)
	} else if c := p.Continue; c != nil {
		if c.Relation == move.RelationAppend {
			fmt.Fprintf(b, "  adds the new work to %s here\n", c.AppendTo.Key)
		}
		fmt.Fprintf(b, "  carries %s\n", c.Report.Summary)
		fmt.Fprintf(b, "  capacity %s\n", c.Report.ContextSummary())
		if c.Report.Archive != "" {
			fmt.Fprintf(b, "  archive %s · %d record(s) preserved\n", c.Report.Archive, c.Report.ArchiveRecords)
		}
		if c.Report.OldestIncluded != "" && (c.Report.Summarised > 0 || c.Report.Omitted > 0) {
			fmt.Fprintf(b, "  context starts at %q\n", c.Report.OldestIncluded)
		}
		budget := "auto"
		if l := m.opts.Limits.Normalize(); l.ContextBudget > 0 {
			budget = fmt.Sprintf("≤%dk", l.ContextBudget/1000)
		}
		fmt.Fprintf(b, "  [b] context budget %s  [o] older history: %s\n", budget, map[string]string{ir.OlderExtract: "extract + recent", ir.OlderRecent: "recent turns only"}[m.opts.Limits.Normalize().Older])
	} else {
		fmt.Fprintf(b, "  files %d (%s) · %d path mapping(s)\n", len(p.Files.Files), move.Human(p.Bytes), len(p.Placement.Mappings))
	}
	if p.StopHere {
		b.WriteString("  first quit the copy open here\n")
	}
	if p.Push {
		fmt.Fprintf(b, "  push  %d unpushed commit(s) on %s first\n", p.Repo.Unpushed, p.Source.Location)
	}
	if p.Sync != "" {
		fmt.Fprintf(b, "  code  %s\n", p.Sync)
	}
	for _, w := range p.Warnings {
		b.WriteString("  " + warnSt.Render("! "+w) + "\n")
	}
	for _, bl := range p.Blockers {
		b.WriteString("  " + errSt.Render("✗ "+bl) + "\n")
	}
	on := func(v bool) string {
		if v {
			return okSt.Render("on ")
		}
		return dim.Render("off")
	}
	m.viewPlanTree(b, on)
	if m.returnTo != nil {
		if m.opts.NewReplica && !m.opts.Fork {
			fmt.Fprintf(b, "  Move back account: %s → %s · new session on the same lineage branch; original preserved\n", p.Source.ProfileName, p.Target.ProfileName)
		} else {
			fmt.Fprintf(b, "  Move back account: %s → %s · exact session %s\n", p.Source.ProfileName, p.Target.ProfileName, m.opts.TargetSession)
		}
	} else {
		fmt.Fprintf(b, "  Account: %s → %s [A] change account · [D] desktop app %s\n", p.Source.ProfileName, p.Target.ProfileName, on(m.opts.App))
	}
	target := p.Agent
	agentLabel := "[a] agent"
	if m.returnTo != nil {
		agentLabel = "destination agent"
	}
	fmt.Fprintf(b, "\n  %s %s  [c] clone %s  [w] worktree %s  [r] remote control %s  [n] protect original %s  [f] fork %s  [x] redact %s\n",
		agentLabel, target, on(m.opts.Clone), string(m.opts.Worktree), on(m.opts.RemoteControl), on(m.opts.Notify), on(m.opts.Fork), on(m.opts.Redact))
	fmt.Fprintf(b, "  [s] sync code %s  [p] push on %s %s  [k] quit copy open here %s\n",
		on(m.opts.SyncCode), p.Source.Location, on(m.opts.Push), on(m.opts.StopLocal))
}

func (m *model) viewPlanFooter(b *strings.Builder) {
	p := m.plan
	if p.HistoryChanged != "" && p.Conflict == "" && m.opts.Conflict == "" {
		b.WriteString("  [B] continue it as a separate conversation; the copies made before stay as they are\n")
	}
	if p.Conflict != "" || m.opts.Conflict != "" {
		if m.returnTo == nil && p.Kind != move.KindContinue && p.Continue == nil {
			fmt.Fprintf(b, "  [R] replace the one here (selected: %t)\n", m.opts.Conflict == move.ConflictReplace)
		}
		fmt.Fprintf(b, "  [B] review separate %s session; both originals preserved\n", comparisonLine(p.Agent, 120))
		if m.opts.Conflict == move.ConflictKeepBoth {
			b.WriteString("  Separate session selected; destination-only work is not combined.\n")
		}
	}
	if m.planning {
		b.WriteString("  Updating review; wait to confirm · esc: cancel; changes neither original\n")
		return
	}
	if m.canConfirmPlan() {
		if m.opts.Conflict == move.ConflictKeepBoth {
			fmt.Fprintf(b, "  enter: confirm separate %s session · esc: cancel; changes neither original\n", comparisonLine(p.Agent, 120))
		} else {
			b.WriteString(dim.Render("\n  y/enter: go · esc: cancel; changes neither original\n"))
		}
	} else {
		if p.ReviewNewSession {
			b.WriteString("\n  This does not mean you changed accounts. Native compatibility across these profiles is unverified.\n  [N] review a new session on the same lineage branch; both originals stay.\n")
		}
		b.WriteString(dim.Render("\n  resolve the ✗ first · esc: cancel; changes neither original\n"))
	}
}

func (m *model) viewComparison(b *strings.Builder, c *move.Comparison) {
	if c == nil {
		return
	}
	if c.Verified {
		fmt.Fprintf(b, "  Conversation: %s · %d shared revisions\n", comparisonLine(c.Reason, 160), c.SharedRevisions)
	} else {
		fmt.Fprintf(b, "  Comparison unavailable: %s\n", comparisonLine(c.Reason, 160))
	}
	for _, side := range []struct {
		label string
		data  move.ComparisonSide
	}{{"source", c.Source}, {"destination", c.Destination}} {
		s, id := side.data, side.data.Identity
		name := id.AgentName
		if name == "" {
			name = string(id.Agent)
		}
		profile := id.ProfileName
		if profile == "" {
			profile = id.Profile
		}
		if profile == "" {
			profile = "Default account"
		}
		machine := id.Machine
		if machine == "" {
			machine = id.MachineID
		}
		fmt.Fprintf(b, "  %s: %s · %s on %s · %q\n    %s\n", side.label, comparisonLine(name, 120), comparisonLine(profile, 120), comparisonLine(machine, 120), comparisonLine(id.Title, 120), comparisonLine(id.Key.String(), 0))
		if id.MachineID != "" && id.MachineID != machine {
			fmt.Fprintf(b, "    endpoint %s\n", comparisonLine(id.MachineID, 0))
		}
		if !c.Verified || !s.ExclusiveKnown {
			fmt.Fprintf(b, "    unique work unknown · %s\n", comparisonLine(s.Reason, 160))
			if s.PreviewBasis != "saved-history" {
				continue
			}
		} else {
			fmt.Fprintf(b, "    unique: %d revisions · %d records · %d messages (%d user, %d assistant) · %d tools · %d other\n", s.Revisions, s.Counts.Nodes, s.Counts.Messages, s.Counts.UserMessages, s.Counts.AssistantMessages, s.Counts.Tools, s.Counts.Other)
		}
		if s.PreviewBasis == "saved-history" {
			b.WriteString("    Recent saved messages; relationship unverified, not proof of unique work\n")
		}
		shown, shortened := 0, s.Truncated || s.PreviewOmitted > 0
		for _, sample := range s.Preview {
			if sample.Role != "user" && sample.Role != "assistant" || sample.Text == "" {
				continue
			}
			if shown == 2 {
				shortened = true
				break
			}
			text := comparisonLine(sample.Text, max(24, min(120, m.width-18)))
			shortened = shortened || sample.Truncated || text != comparisonLine(sample.Text, 0)
			fmt.Fprintf(b, "    %s: %s\n", sample.Role, text)
			shown++
		}
		if shortened || s.Counts.Messages > shown {
			if s.PreviewBasis == "saved-history" {
				b.WriteString("    saved history excerpts shortened or omitted; unique work remains unknown\n")
			} else {
				b.WriteString("    excerpts shortened or omitted; counts are exact\n")
			}
		}
	}
}

func comparisonLine(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if limit > 0 {
		runes := []rune(s)
		if len(runes) > limit {
			s = string(runes[:limit-1]) + "…"
		}
	}
	return s
}

// restartResume is the resume command of the session just moved or continued, made again
// with the person's yes to restart the agent's background service (decision D2).
func (m *model) restartResume() (agent.Command, error) {
	key := m.plan.Placement.Key
	o := m.plan.ResumeOptions()
	o.RestartService = true
	inv := m.inv
	if inv == nil {
		inv = &app.Inventory{}
	}
	return m.deps.App.Resume(inv, app.Entry{Cached: true, Location: agent.MachineLocation(app.LocalName()), Machine: app.LocalName(), Agent: key.Agent, Session: agent.Summary{Key: key}}, o)
}

func (m *model) viewDone(b *strings.Builder) {
	p, res := m.plan, m.result
	if p.NoWork {
		fmt.Fprintf(b, "\n  %s %q already synchronized · 0 new messages, 0 transfers.\n", okSt.Render("✓"), p.Title)
	} else if p.Kind == move.KindContinue {
		fmt.Fprintf(b, "\n  %s %q is prepared for %s.\n", okSt.Render("✓"), p.Title, p.Agent)
		for _, line := range strings.Split(lipgloss.NewStyle().Width(max(m.width-4, 20)).Render(p.ContinuationHint()), "\n") {
			fmt.Fprintf(b, "  %s\n", line)
		}
	} else {
		fmt.Fprintf(b, "\n  %s %q is prepared on %s: %d file(s), %s.\n", okSt.Render("✓"), p.Title, p.Target.Location, res.Files, move.Human(res.Bytes))
	}
	if res.Graph != nil && len(res.Graph.Nodes) > 1 {
		line := fmt.Sprintf("tree: %d node(s) written", len(res.Graph.Nodes))
		if len(res.Graph.NotePaths) > 0 {
			line += fmt.Sprintf(" · %d shared note(s)", len(res.Graph.NotePaths))
		}
		fmt.Fprintf(b, "  %s\n", line)
	}
	if res.Secrets.Total > 0 {
		fmt.Fprintf(b, "  %d likely secret(s)\n", res.Secrets.Total)
	}
	if res.PushError != "" {
		b.WriteString("  " + warnSt.Render("! could not push on "+p.Source.Location+": "+res.PushError) + "\n")
	} else if res.Pushed != "" {
		fmt.Fprintf(b, "  pushed %s on %s\n", p.Repo.SourceBranch, p.Source.Location)
	}
	if res.SyncNote != "" {
		fmt.Fprintf(b, "  code: %s\n", res.SyncNote)
	}
	if m.returnTo != nil && !m.returnTo.Local {
		fmt.Fprintf(b, "\n  Prepared on %s; run the following command there.\n", m.returnTo.Machine)
	}
	if res.Notice != "" {
		fmt.Fprintf(b, "\n  The original: %s\n", res.Notice)
	}
	b.WriteString("\n  Continue it:\n\n")
	family := launch.DefaultShell()
	for _, line := range wrapCommand(res.Command, max(m.width, 80)-4, family) {
		b.WriteString("  " + line + "\n")
	}
	if m.copied {
		b.WriteString(okSt.Render("\n  Copied to the clipboard.") + "\n")
	}
	held := res.RestartsService && (m.returnTo == nil || m.returnTo.Local)
	if held {
		for _, w := range res.Warnings {
			for _, line := range strings.Split(lipgloss.NewStyle().Width(max(m.width-6, 20)).Render(w), "\n") {
				b.WriteString("  " + warnSt.Render(line) + "\n")
			}
		}
	}
	if m.restartAsk {
		b.WriteString("\n  " + warnSt.Render("Restart "+p.Agent+"'s background service and open it? Its windows reconnect; a turn it is running now stops.") + "\n")
		b.WriteString(dim.Render("\n  y: restart it and open · any other key: not now\n"))
		return
	}
	if held {
		b.WriteString(dim.Render("\n  enter: open it (asks before restarting " + p.Agent + "'s background service) · c: copy the command · q: quit (undo with: hopsesh undo " + res.Journal + ")\n"))
		return
	}
	if m.returnTo != nil && !m.returnTo.Local {
		b.WriteString(dim.Render("\n  c: copy the command to run on destination · q: quit (undo with: hopsesh undo " + res.Journal + ")\n"))
	} else {
		b.WriteString(dim.Render("\n  enter: start it there now · c: copy the command · q: quit (undo with: hopsesh undo " + res.Journal + ")\n"))
	}
}

// wrapCommand breaks a long shell command at spaces outside quotes, ending each broken
// line with the shell's continuation character, so the command stays whole and
// copyable on a narrow terminal.
func wrapCommand(cmd string, width int, family string) []string {
	cont := " \\"
	if family == "powershell" {
		cont = " `"
	}
	var tokens []string
	var cur strings.Builder
	var quote rune
	depth := 0 // inside $( … )
	for _, r := range cmd {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
		case r == '(':
			depth++
		case r == ')' && depth > 0:
			depth--
		case r == ' ' && depth == 0:
			if cur.Len() > 0 {
				tokens = append(tokens, cur.String())
				cur.Reset()
			}
			continue
		}
		cur.WriteRune(r)
	}
	if cur.Len() > 0 {
		tokens = append(tokens, cur.String())
	}
	var lines []string
	line := ""
	for _, t := range tokens {
		switch {
		case line == "":
			line = t
		case len(line)+1+len(t)+len(cont) > width:
			lines = append(lines, line+cont)
			line = "    " + t
		default:
			line += " " + t
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

func ago(t time.Time) string {
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 7*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
	return t.Local().Format("2 Jan")
}

func truncate(s string, n int) string {
	r := []rune(s)
	if n <= 0 || len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

func padRight(s string, n int) string {
	if l := len([]rune(s)); l < n {
		return s + strings.Repeat(" ", n-l)
	}
	return s
}

func (m *model) saveFamilyGrouping() {
	c := &m.deps.App.Cfg
	c.List.Collapsed = slices.DeleteFunc(slices.Clone(c.List.Collapsed), func(k string) bool { return strings.HasPrefix(k, "family:") })
	for k, collapsed := range m.collapsed {
		if collapsed {
			c.List.Collapsed = append(c.List.Collapsed, "family:"+k)
		}
	}
	if err := config.Save(*c); err != nil {
		m.err = err
	}
}

// nextBudget cycles the plan's context budget through the settings' choices.
func nextBudget(cur int) int {
	choices := config.HistoryContextBudgets
	for i, v := range choices {
		if v == cur {
			return choices[(i+1)%len(choices)]
		}
	}
	return choices[0]
}

// continues reports whether a session of agent id can continue as a new copy of itself
// (a bounded continuation): its module reads and writes sessions.
func (m *model) continues(id agent.ID) bool {
	mod, ok := m.deps.App.Module(id)
	return ok && agent.Has(mod, agent.CapRead) && agent.Has(mod, agent.CapWrite)
}
