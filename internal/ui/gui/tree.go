package gui

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// TreeNodeDTO describes one node inside a session tree for the desktop window.
type TreeNodeDTO struct {
	ID        string   `json:"id"`
	Key       string   `json:"key,omitempty"`
	ParentID  string   `json:"parentId,omitempty"`
	Edge      string   `json:"edge,omitempty"`
	Depth     int      `json:"depth,omitempty"`
	Name      string   `json:"name,omitempty"`
	Title     string   `json:"title"`
	Role      string   `json:"role,omitempty"`
	TypeName  string   `json:"typeName,omitempty"`
	DesktopID string   `json:"desktopId,omitempty"`
	CWD       string   `json:"cwd,omitempty"`
	GitBranch string   `json:"gitBranch,omitempty"`
	AddedDirs []string `json:"addedDirs,omitempty"`
	Status    string   `json:"status,omitempty"`
	Live      bool     `json:"live,omitempty"`
}

// TreeDTO is the discovered session hierarchy rooted at one session.
type TreeDTO struct {
	Root      string        `json:"root"`
	Nodes     []TreeNodeDTO `json:"nodes"`
	NotePaths []string      `json:"notePaths,omitempty"`
}

// SessionTree discovers the sub-sessions, subagents, teammates, shared notes, and
// optional user forks attached to the session identified by machine and key.
func (a *App) SessionTree(machine, key string, includeForks bool) (*TreeDTO, error) {
	core := a.snapshot()
	a.mu.Lock()
	e, err := a.find(machine, key)
	a.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if e.Location.IsCloud() {
		return nil, errors.New("cloud sessions do not expose a local session tree")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	// Pass nil inventory so DiscoverTreeSelected owns a scoped fresh scan and cannot
	// race with background inventory replacement closing shared transports.
	gs, err := core.DiscoverTreeSelected(ctx, nil, e, agent.GraphOptions{
		IncludeChildren: true,
		IncludeForks:    includeForks,
	})
	if err != nil {
		return nil, err
	}
	depths := app.GraphNodeDepths(gs.Nodes)
	out := &TreeDTO{
		Root:      string(e.Session.Key.Session),
		Nodes:     make([]TreeNodeDTO, 0, len(gs.Nodes)),
		NotePaths: slices.Clone(gs.NotePaths),
	}
	for _, n := range gs.Nodes {
		title := titleOf(n.Summary)
		if n.Summary.Title == "" && n.Summary.LastPrompt == "" {
			title = nonEmptyStr(n.Title, nonEmptyStr(n.Name, string(n.Key.Session)))
		}
		nk := n.Key
		if nk.Agent == "" {
			nk.Agent = e.Agent
		}
		if nk.Profile == "" {
			nk.Profile = e.Session.Key.Profile
		}
		out.Nodes = append(out.Nodes, TreeNodeDTO{
			ID:        string(n.Key.Session),
			Key:       nk.String(),
			ParentID:  string(n.ParentID),
			Edge:      string(n.Edge),
			Depth:     depths[n.Key.Session],
			Name:      n.Name,
			Title:     title,
			Role:      n.Role,
			TypeName:  n.TypeName,
			DesktopID: n.DesktopID,
			CWD:       nonEmptyStr(n.Workspace.CWD, n.Summary.CWD),
			GitBranch: nonEmptyStr(n.Workspace.GitBranch, n.Summary.GitBranch),
			AddedDirs: slices.Clone(n.Workspace.AddedDirs),
			Status:    n.Status,
			Live:      n.Live.State == agent.Live,
		})
	}
	return out, nil
}
