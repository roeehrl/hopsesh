package ir

import (
	"fmt"
	"slices"
)

// EdgeKind classifies how a child or sibling session relates to its parent in a
// SessionGraph.
type EdgeKind string

const (
	EdgeSubagent EdgeKind = "subagent" // delegated subagent (e.g. Claude subagents/, Codex thread_spawn, Antigravity invoke_subagent)
	EdgeSpawned  EdgeKind = "spawned"  // spawned nested/side session (e.g. Claude Desktop start_session)
	EdgeFork     EdgeKind = "fork"     // branched copy from a prefix of another session
	EdgeTeammate EdgeKind = "teammate" // teammate / swarm worker session
)

// WorkspaceRef describes a session node's working directories, repository worktree, and
// branch state.
type WorkspaceRef struct {
	CWD          string   `json:"cwd,omitempty"`
	OriginCWD    string   `json:"originCwd,omitempty"`
	AddedDirs    []string `json:"addedDirs,omitempty"`
	GitBranch    string   `json:"gitBranch,omitempty"`
	WorktreeRoot string   `json:"worktreeRoot,omitempty"`
	Isolation    string   `json:"isolation,omitempty"` // inherit | branch | share | worktree
}

// SharedArtifact is a portable file shared across nodes in a session graph (such as
// Claude Desktop side-session-notes or team task lists).
type SharedArtifact struct {
	Name    string `json:"name"`
	RelPath string `json:"relPath"`
	Content []byte `json:"content,omitempty"`
}

// SubagentLink summarizes a child, side-session, or fork in a root's roster or in a
// child's parent pointer.
type SubagentLink struct {
	ID          string   `json:"id"`
	SourceID    string   `json:"sourceId,omitempty"`
	Name        string   `json:"name,omitempty"`
	Title       string   `json:"title,omitempty"`
	Role        string   `json:"role,omitempty"`
	TypeName    string   `json:"typeName,omitempty"`
	Edge        EdgeKind `json:"edge"`
	Status      string   `json:"status,omitempty"`
	CWD         string   `json:"cwd,omitempty"`
	GitBranch   string   `json:"gitBranch,omitempty"`
	ArchivePath string   `json:"archivePath,omitempty"`
}

// SessionNode is one conversation in a SessionGraph.
type SessionNode struct {
	ID           string       `json:"id"`
	ParentID     string       `json:"parentId,omitempty"`
	RootID       string       `json:"rootId,omitempty"`
	Edge         EdgeKind     `json:"edge,omitempty"`
	Depth        int          `json:"depth,omitempty"`
	Name         string       `json:"name,omitempty"`
	Title        string       `json:"title,omitempty"`
	Role         string       `json:"role,omitempty"`
	TypeName     string       `json:"typeName,omitempty"`
	Status       string       `json:"status,omitempty"`
	StatusDetail string       `json:"statusDetail,omitempty"`
	SpawnCallID  string       `json:"spawnCallId,omitempty"`
	ForkPoint    *NodeID      `json:"forkPoint,omitempty"`
	Workspace    WorkspaceRef `json:"workspace"`
	Segment      Segment      `json:"segment"`
}

// SessionGraph is a complete session tree (root plus its subagents, spawned
// sub-sessions, teammates, and optional forks).
type SessionGraph struct {
	RootID      string           `json:"rootId"`
	Nodes       []SessionNode    `json:"nodes"`
	Notes       []SharedArtifact `json:"notes,omitempty"`
	SharedTasks []PlanEntry      `json:"sharedTasks,omitempty"`
}

// GraphProfile describes how an agent stores and updates a session graph.
type GraphProfile struct {
	NativeSubagents   bool `json:"nativeSubagents,omitempty"`
	WakeableSubagents bool `json:"wakeableSubagents,omitempty"`
	NativeForks       bool `json:"nativeForks,omitempty"`
	PerChildAppend    bool `json:"perChildAppend,omitempty"`
	ParentFirst       bool `json:"parentFirst,omitempty"` // true when parent must be created before child (e.g. SQLite FK)
	MaxDepth          int  `json:"maxDepth,omitempty"`
}

// FindNode returns the node with id, if present.
func (g SessionGraph) FindNode(id string) (*SessionNode, bool) {
	for i := range g.Nodes {
		if g.Nodes[i].ID == id {
			return &g.Nodes[i], true
		}
	}
	return nil, false
}

// ChildrenOf returns direct children of parentID in graph order.
func (g SessionGraph) ChildrenOf(parentID string) []SessionNode {
	var out []SessionNode
	for _, n := range g.Nodes {
		if n.ParentID == parentID {
			out = append(out, n)
		}
	}
	return out
}

// Validate checks that nodes have unique non-empty IDs, a single root matching RootID,
// valid parent references, and no cycles.
func (g SessionGraph) Validate() error {
	if g.RootID == "" {
		return fmt.Errorf("session graph has no rootId")
	}
	byID := make(map[string]SessionNode, len(g.Nodes))
	for _, n := range g.Nodes {
		if n.ID == "" {
			return fmt.Errorf("session graph node has empty id")
		}
		if _, dup := byID[n.ID]; dup {
			return fmt.Errorf("duplicate session graph node %q", n.ID)
		}
		byID[n.ID] = n
	}
	root, ok := byID[g.RootID]
	if !ok {
		return fmt.Errorf("session graph root %q not in nodes", g.RootID)
	}
	if root.ParentID != "" {
		return fmt.Errorf("session graph root %q must not have parent %q", g.RootID, root.ParentID)
	}
	for _, n := range g.Nodes {
		if n.ID == g.RootID {
			continue
		}
		if n.ParentID == "" {
			return fmt.Errorf("non-root session graph node %q has empty parentId", n.ID)
		}
		if _, has := byID[n.ParentID]; !has {
			return fmt.Errorf("session graph node %q references missing parent %q", n.ID, n.ParentID)
		}
	}
	// Detect cycles by walking to root from every node.
	for _, n := range g.Nodes {
		seen := map[string]bool{n.ID: true}
		cur := n.ParentID
		for cur != "" {
			if seen[cur] {
				return fmt.Errorf("cycle in session graph at %q", cur)
			}
			seen[cur] = true
			cur = byID[cur].ParentID
		}
	}
	return nil
}

// TopologicalRootFirst returns nodes ordered so every parent appears before its children.
func (g SessionGraph) TopologicalRootFirst() ([]SessionNode, error) {
	if err := g.Validate(); err != nil {
		return nil, err
	}
	byID := make(map[string]SessionNode, len(g.Nodes))
	children := make(map[string][]string, len(g.Nodes))
	for _, n := range g.Nodes {
		byID[n.ID] = n
		if n.ParentID != "" {
			children[n.ParentID] = append(children[n.ParentID], n.ID)
		}
	}
	out := make([]SessionNode, 0, len(g.Nodes))
	queue := []string{g.RootID}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		out = append(out, byID[id])
		queue = append(queue, children[id]...)
	}
	if len(out) != len(g.Nodes) {
		return nil, fmt.Errorf("session graph contains disconnected nodes (%d of %d reachable)", len(out), len(g.Nodes))
	}
	return out, nil
}

// TopologicalChildrenFirst returns nodes ordered deepest-children first and root last.
func (g SessionGraph) TopologicalChildrenFirst() ([]SessionNode, error) {
	out, err := g.TopologicalRootFirst()
	if err != nil {
		return nil, err
	}
	slices.Reverse(out)
	return out, nil
}
