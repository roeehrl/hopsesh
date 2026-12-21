package tui

import (
	"testing"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/repos"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func TestBrowseFilterMatchesGitBranch(t *testing.T) {
	core := &app.App{Cfg: config.Defaults()}
	inv := &app.Inventory{Machines: []*app.Machine{{Name: "here"}}, Entries: []app.Entry{
		{Machine: "here", Session: agent.Summary{Key: agent.SessionKey{Agent: "claude", Session: "checkout"}, Title: "Checkout work"}, Git: &repos.GitState{IsRepo: true, Branch: "feat/checkout"}},
		{Machine: "here", Session: agent.Summary{Key: agent.SessionKey{Agent: "claude", Session: "detached"}, Title: "Detached work"}},
		{Machine: "here", Session: agent.Summary{Key: agent.SessionKey{Agent: "claude", Session: "other"}, Title: "Other work"}, Git: &repos.GitState{IsRepo: true, Branch: "main"}},
	}}
	m := &model{deps: Deps{App: core}, inv: inv, mode: modeBrowse, filter: "feat/checkout"}
	m.buildRows()
	var titles []string
	for _, r := range m.rows {
		if r.item != nil {
			titles = append(titles, r.item.Entry.Session.Title)
		}
	}
	if len(titles) != 1 || titles[0] != "Checkout work" {
		t.Fatalf("filter %q showed %d sessions %v, want only the one on that branch", m.filter, len(titles), titles)
	}
}
