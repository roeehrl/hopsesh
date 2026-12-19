package agent

import (
	"context"

	"github.com/roeehrl/hopsesh/sdk/ir"
)

// GraphOptions selects which descendant nodes of a session tree to discover or read.
type GraphOptions struct {
	IncludeChildren bool                          `json:"includeChildren,omitempty"`
	IncludeForks    bool                          `json:"includeForks,omitempty"`
	MaxDepth        int                           `json:"maxDepth,omitempty"` // 0: no fixed depth limit
	OnlyChildren    []string                      `json:"onlyChildren,omitempty"`
	Summary         *GraphSummary                 `json:"-"` // optional pre-discovered graph summary for ReadGraph
	Skip            map[string]bool               `json:"-"` // optional node IDs to skip reading (never skips root)
	Progress        func(done, total int, label string) `json:"-"` // optional per-node read progress callback
}

// DefaultGraphOptions enables child sub-sessions/subagents while keeping user forks opt-in.
func DefaultGraphOptions() GraphOptions {
	return GraphOptions{IncludeChildren: true}
}

// GraphNodeSummary describes one discovered node in a session graph without requiring a
// full transcript read.
type GraphNodeSummary struct {
	Key          SessionKey      `json:"key"`
	ParentID     SessionID       `json:"parentId,omitempty"`
	RootID       SessionID       `json:"rootId,omitempty"`
	Edge         ir.EdgeKind     `json:"edge,omitempty"`
	Depth        int             `json:"depth,omitempty"`
	Name         string          `json:"name,omitempty"`
	Title        string          `json:"title,omitempty"`
	Role         string          `json:"role,omitempty"`
	TypeName     string          `json:"typeName,omitempty"`
	Status       string          `json:"status,omitempty"`
	StatusDetail string          `json:"statusDetail,omitempty"`
	SpawnCallID  string          `json:"spawnCallId,omitempty"`
	DesktopID    string          `json:"desktopId,omitempty"`
	Workspace    ir.WorkspaceRef `json:"workspace"`
	Summary      Summary         `json:"summary"`
	Live         LiveInfo        `json:"live"`
}

// GraphSummary holds lightweight tree discovery output for listing and planning.
type GraphSummary struct {
	Root      SessionKey         `json:"root"`
	Nodes     []GraphNodeSummary `json:"nodes"`
	NotePaths []string           `json:"notePaths,omitempty"`
}

// WrittenChild describes one child/fork session written into a target agent during a
// tree transfer.
type WrittenChild struct {
	SourceID    SessionID      `json:"sourceId"`
	TargetID    SessionID      `json:"targetId"`
	ParentID    SessionID      `json:"parentId"`
	Edge        ir.EdgeKind    `json:"edge"`
	Name        string         `json:"name,omitempty"`
	Title       string         `json:"title,omitempty"`
	Role        string         `json:"role,omitempty"`
	TypeName    string         `json:"typeName,omitempty"`
	CWD         string         `json:"cwd,omitempty"`
	GitBranch   string         `json:"gitBranch,omitempty"`
	Path        string         `json:"path,omitempty"`
	ArchivePath string         `json:"archivePath,omitempty"`
	Unchanged   bool           `json:"unchanged,omitempty"`
	Result      ir.WriteResult `json:"result"`
}

// GraphDiscoverer discovers child subagents, spawned sub-sessions, teammates, and forks
// attached to a root session.
type GraphDiscoverer interface {
	DiscoverGraph(ctx context.Context, h Host, in Install, root Summary, opts GraphOptions) (GraphSummary, error)
}

// GraphReader lifts an entire session graph into IR, reading each node from its own cursor.
type GraphReader interface {
	ReadGraph(ctx context.Context, h Host, in Install, root Summary, cursors map[SessionID]ir.Cursor, opts GraphOptions) (ir.SessionGraph, error)
}

// GraphWriter writes child/fork sessions and finalizes tree metadata (such as parent
// subagent sidecars and shared notes).
type GraphWriter interface {
	GraphProfile(in Install) ir.GraphProfile
	WriteChild(ctx context.Context, h Host, in Install, req ir.WriteRequest) (ir.WriteResult, error)
	FinalizeGraph(ctx context.Context, h Host, in Install, rootKey SessionKey, children []WrittenChild, notes []ir.SharedArtifact) error
}
