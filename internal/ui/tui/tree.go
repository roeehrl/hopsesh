package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

type treeDone struct {
	summary agent.GraphSummary
	err     error
}

func (m *model) openTree(e app.Entry) {
	m.treeEntry = e
	m.treeSummary = nil
	m.treeErr = nil
	m.treeOffset = 0
	m.treeIncludeForks = true
	m.treeLoading = true
	m.mode = modeTree
}

func (m *model) discoverTreeCmd() tea.Cmd {
	a, inv, e, incForks := m.deps.App, m.inv, m.treeEntry, m.treeIncludeForks
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		gs, err := a.DiscoverTreeSelected(ctx, inv, e, agent.GraphOptions{
			IncludeChildren: true,
			IncludeForks:    incForks,
		})
		return treeDone{summary: gs, err: err}
	}
}

func (m *model) resetPlanTreeOpts() {
	m.opts.WithChildren = nil
	m.opts.WithForks = false
	m.opts.SkipLive = false
	m.opts.OnlyChildren = nil
}

func (m *model) hasPlanGraphControls() bool {
	if m.plan == nil {
		return false
	}
	if m.plan.Graph != nil {
		return true
	}
	if m.opts.WithChildren != nil && !*m.opts.WithChildren {
		return true
	}
	if m.opts.WithForks || m.opts.SkipLive {
		return true
	}
	return m.sel.item != nil && m.sel.item.Entry.Session.Subagents > 0
}

func (m *model) treeLines() []string {
	var lines []string
	e := m.treeEntry
	lines = append(lines, fmt.Sprintf("%s  (%s on %s)", bold.Render(nonEmpty(e.Session.Title, string(e.Session.Key.Session))), e.AgentName, e.Machine))
	lines = append(lines, dim.Render("key: "+e.Session.Key.String()))
	lines = append(lines, "")
	if m.treeLoading {
		lines = append(lines, "Discovering sub-sessions, subagents, shared notes, and forks…")
		return lines
	}
	if m.treeErr != nil {
		lines = append(lines, errSt.Render("Error reading tree: "+m.treeErr.Error()))
		return lines
	}
	if m.treeSummary == nil || len(m.treeSummary.Nodes) == 0 {
		lines = append(lines, dim.Render("No child sub-sessions found."))
		return lines
	}
	depths := app.GraphNodeDepths(m.treeSummary.Nodes)
	for i, n := range m.treeSummary.Nodes {
		d := depths[n.Key.Session]
		indent := strings.Repeat("  ", min(d, 4))
		badge := "[root]"
		if i > 0 || n.Edge != "" {
			edge := string(n.Edge)
			if edge == "" {
				edge = "child"
			}
			badge = "[" + edge + "]"
		}
		title := nonEmpty(n.Title, nonEmpty(n.Summary.Title, nonEmpty(n.Name, string(n.Key.Session))))
		cwd := nonEmpty(n.Workspace.CWD, n.Summary.CWD)
		branch := nonEmpty(n.Workspace.GitBranch, n.Summary.GitBranch)
		live := ""
		if n.Live.State == agent.Live {
			live = " " + liveSt.Render("LIVE")
		}
		line := fmt.Sprintf("%s%s %s  (%s)%s", indent, badge, truncate(title, 48), n.Key.Session, live)
		lines = append(lines, line)
		var meta []string
		if cwd != "" {
			meta = append(meta, cwd)
		}
		if branch != "" {
			meta = append(meta, branch)
		}
		if len(meta) > 0 {
			lines = append(lines, indent+"  "+dim.Render(strings.Join(meta, " · ")))
		}
	}
	if len(m.treeSummary.NotePaths) > 0 {
		lines = append(lines, "")
		lines = append(lines, fmt.Sprintf("Shared notes (%d):", len(m.treeSummary.NotePaths)))
		for _, np := range m.treeSummary.NotePaths {
			lines = append(lines, "  • "+np)
		}
	}
	return lines
}

func (m *model) viewTree(b *strings.Builder) {
	lines := m.treeLines()
	h := max(1, m.height-5)
	end := min(len(lines), m.treeOffset+h)
	for i := m.treeOffset; i < end; i++ {
		b.WriteString("  " + lines[i] + "\n")
	}
	forksState := dim.Render("off")
	if m.treeIncludeForks {
		forksState = okSt.Render("on")
	}
	b.WriteString(dim.Render("\n  ↑↓ scroll · f forks "+forksState+" · enter move/continue · i continue in next agent · t/esc back\n"))
}

func (m *model) treeKeys(k string) (tea.Model, tea.Cmd) {
	switch k {
	case "q", "esc", "t":
		m.mode = modeBrowse
	case "f":
		m.treeIncludeForks = !m.treeIncludeForks
		m.treeLoading = true
		m.treeOffset = 0
		return m, m.discoverTreeCmd()
	case "enter":
		if m.sel.item != nil {
			m.returnTo = nil
			m.opts = m.deps.App.DefaultOptions()
			m.resetPlanTreeOpts()
			m.target, m.picked, m.ho = "", nil, handoff{}
			m.opts.TargetSession, m.destinations = "", nil
			return m, m.planCmd()
		}
	case "i":
		if m.sel.item != nil {
			m.returnTo = nil
			m.opts = m.deps.App.DefaultOptions()
			m.resetPlanTreeOpts()
			m.picked, m.ho = nil, handoff{}
			m.opts.TargetSession, m.destinations = "", nil
			if m.target = m.nextAgent(); m.target != "" {
				return m, m.planCmd()
			}
		}
	case "up", "k":
		m.treeOffset = max(0, m.treeOffset-1)
	case "down", "j":
		m.treeOffset = min(max(0, len(m.treeLines())-max(1, m.height-5)), m.treeOffset+1)
	case "pgdown":
		m.treeOffset = min(max(0, len(m.treeLines())-max(1, m.height-5)), m.treeOffset+max(1, m.height-5))
	case "pgup":
		m.treeOffset = max(0, m.treeOffset-max(1, m.height-5))
	}
	return m, nil
}

func (m *model) viewPlanTree(b *strings.Builder, on func(bool) string) {
	p := m.plan
	if p == nil {
		return
	}
	if p.Graph != nil {
		noteSuffix := ""
		if len(p.Graph.SharedNotes) > 0 {
			noteSuffix = fmt.Sprintf(" · %d shared note(s)", len(p.Graph.SharedNotes))
		}
		fmt.Fprintf(b, "  tree  %d node(s)%s\n", len(p.Graph.Nodes), noteSuffix)
		for i, n := range p.Graph.Nodes {
			indent := strings.Repeat("  ", min(n.Depth, 4))
			badge := "root"
			if i > 0 && n.Edge != "" {
				badge = string(n.Edge)
			}
			title := nonEmpty(n.Title, nonEmpty(n.Name, string(n.SourceID)))
			action := nonEmpty(n.Action, "new")
			state := action
			if n.Skipped {
				state = "skipped: " + nonEmpty(n.SkipReason, "excluded")
			}
			live := ""
			if n.Live {
				live = " " + warnSt.Render("LIVE")
			}
			fmt.Fprintf(b, "    %s[%s] %s (%s)%s\n", indent, badge, truncate(title, 42), state, live)
		}
	} else if m.opts.WithChildren != nil && !*m.opts.WithChildren {
		b.WriteString("  tree  root only (sub-sessions excluded)\n")
	}
	if m.hasPlanGraphControls() && (p.Kind == move.KindContinue || p.Graph != nil) {
		fmt.Fprintf(b, "  [C] include sub-sessions %s  [F] user forks %s  [L] skip live %s\n",
			on(m.opts.IncludeChildren()), on(m.opts.WithForks), on(m.opts.SkipLive))
	}
}
