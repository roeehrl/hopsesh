package convert

import (
	"bytes"
	"context"
	"fmt"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// GraphNodeSpec supplies target context and pre-allocated target IDs for converting one
// node of a SessionGraph.
type GraphNodeSpec struct {
	TargetID     string
	DesktopID    string
	TargetCWD    string
	TargetBranch string
	Window       int
	Limit        *int
	Capacity     ir.Capacity
	ArchivePath  string
	Mappings     []agent.Mapping
	ExtraRules   []Rules
	Missing      []string
	SkipConvert  bool
}

// GraphRequest configures GraphConvert over a full SessionGraph.
type GraphRequest struct {
	Graph            ir.SessionGraph
	From             string
	FromVersion      string
	To               string
	SourceLoc        string
	TargetLoc        string
	TargetOS         string
	Fidelity         Fidelity
	Native           bool
	IncludeGenerated bool
	Note             string
	ToolNames        string
	SubagentHint     string
	SharedNotes      []string
	Limits           ir.Limits
	Redact           func([]byte) ([]byte, int)
	Nodes            map[string]GraphNodeSpec // keyed by source SessionNode.ID
	Ctx              context.Context
	Progress         func(done, total int, label string)
}

// NodeConversion holds the rendered items, archive bytes, and report for one converted node.
type NodeConversion struct {
	SourceID string
	TargetID string
	Result   Result
	Archive  []byte
}

// NodeReport summarizes conversion metrics for one node in a GraphReport.
type NodeReport struct {
	SourceID string      `json:"sourceId"`
	TargetID string      `json:"targetId"`
	Edge     ir.EdgeKind `json:"edge,omitempty"`
	Title    string      `json:"title,omitempty"`
	Report   Report      `json:"report"`
}

// GraphReport aggregates reports across all nodes in a converted session graph.
type GraphReport struct {
	NodesTotal     int `json:"nodesTotal"`
	NodesConverted int `json:"nodesConverted"`
	TotalUsed      int `json:"totalUsedTokens"`
	TotalMessages  int `json:"totalMessages"`
	// PerNode is each converted node's report. A plan leaves it out of its JSON: the same
	// report is on each of its nodes (move.GraphNodePlan.Report).
	PerNode []NodeReport `json:"perNode,omitempty"`
}

// GraphResult holds every node's conversion output and the aggregate GraphReport.
type GraphResult struct {
	Nodes  map[string]NodeConversion // keyed by source SessionNode.ID
	Report GraphReport
}

// GraphConvert converts every node of req.Graph independently using Render and Archive,
// rewriting cross-session IDs using req.Nodes mappings and attaching a compact Sub-sessions
// & Forks Roster to the root's briefing.
func GraphConvert(req GraphRequest) (GraphResult, error) {
	if err := req.Graph.Validate(); err != nil {
		return GraphResult{}, err
	}
	ordered, err := req.Graph.TopologicalRootFirst()
	if err != nil {
		return GraphResult{}, err
	}
	idMappings := make([]agent.Mapping, 0, len(ordered)*2)
	for _, n := range ordered {
		spec := req.Nodes[n.ID]
		if spec.TargetID == "" || spec.TargetID == n.ID {
			if spec.DesktopID != "" && spec.TargetID != "" && spec.DesktopID != spec.TargetID {
				idMappings = append(idMappings, agent.Mapping{From: spec.DesktopID, To: spec.TargetID})
			}
			continue
		}
		idMappings = append(idMappings, agent.Mapping{From: n.ID, To: spec.TargetID})
		if spec.DesktopID != "" && spec.DesktopID != n.ID {
			idMappings = append(idMappings, agent.Mapping{From: spec.DesktopID, To: spec.TargetID})
		}
	}

	byID := make(map[string]ir.SessionNode, len(ordered))
	for _, n := range ordered {
		byID[n.ID] = n
	}

	roster := make([]ir.SubagentLink, 0, len(ordered)-1)
	directChildren := make(map[string][]ir.SubagentLink)
	for _, n := range ordered {
		if n.ID == req.Graph.RootID {
			continue
		}
		spec := req.Nodes[n.ID]
		tid := spec.TargetID
		if tid == "" {
			tid = n.ID
		}
		cwd := spec.TargetCWD
		if cwd == "" {
			cwd = n.Workspace.CWD
		}
		branch := spec.TargetBranch
		if branch == "" {
			branch = n.Workspace.GitBranch
		}
		link := ir.SubagentLink{
			ID:          tid,
			SourceID:    n.ID,
			Name:        n.Name,
			Title:       n.Title,
			Role:        n.Role,
			TypeName:    n.TypeName,
			Edge:        n.Edge,
			Status:      n.Status,
			CWD:         cwd,
			GitBranch:   branch,
			ArchivePath: spec.ArchivePath,
		}
		roster = append(roster, link)
		directChildren[n.ParentID] = append(directChildren[n.ParentID], link)
	}

	out := GraphResult{
		Nodes:  make(map[string]NodeConversion, len(ordered)),
		Report: GraphReport{NodesTotal: len(ordered)},
	}

	for idx, n := range ordered {
		if req.Ctx != nil {
			if err := req.Ctx.Err(); err != nil {
				return GraphResult{}, err
			}
		}
		if req.Progress != nil {
			label := n.Title
			if label == "" {
				label = n.Name
			}
			if label == "" {
				label = n.ID
			}
			req.Progress(idx+1, len(ordered), label)
		}
		spec := req.Nodes[n.ID]
		if spec.SkipConvert {
			continue
		}
		tid := spec.TargetID
		if tid == "" {
			tid = n.ID
		}
		maps := append([]agent.Mapping(nil), spec.Mappings...)
		maps = append(maps, idMappings...)

		bf := Briefing{
			FromVersion: req.FromVersion,
			SourceID:    n.ID,
			SourceLoc:   req.SourceLoc,
			TargetLoc:   req.TargetLoc,
			TargetOS:    req.TargetOS,
			Branch:      nonEmptyStr(spec.TargetBranch, n.Workspace.GitBranch, n.Segment.Header.GitBranch),
			ToolNames:   req.ToolNames,
			Rules:       spec.ExtraRules,
			Missing:     spec.Missing,
			HistoryFile: spec.ArchivePath,
			SharedNotes: req.SharedNotes,
			Title:       n.Title,
		}
		if n.ID == req.Graph.RootID {
			bf.Note = req.Note
			bf.Roster = roster
			bf.SubagentHint = req.SubagentHint
		} else {
			parentNode := byID[n.ParentID]
			parentSpec := req.Nodes[n.ParentID]
			parentTargetID := parentSpec.TargetID
			if parentTargetID == "" {
				parentTargetID = parentNode.ID
			}
			bf.ParentLink = &ir.SubagentLink{
				ID:          parentTargetID,
				SourceID:    parentNode.ID,
				Name:        parentNode.Name,
				Title:       parentNode.Title,
				Role:        parentNode.Role,
				TypeName:    parentNode.TypeName,
				Edge:        n.Edge,
				ArchivePath: parentSpec.ArchivePath,
			}
			if children := directChildren[n.ID]; len(children) > 0 {
				bf.Roster = children
				bf.SubagentHint = req.SubagentHint
			}
			if n.StatusDetail != "" || n.Role != "" {
				var parts []string
				if n.Role != "" {
					parts = append(parts, "Role: "+n.Role)
				}
				if n.Status != "" {
					parts = append(parts, "Status at transfer: "+n.Status)
				}
				if n.StatusDetail != "" {
					parts = append(parts, n.StatusDetail)
				}
				bf.Note = strings.Join(parts, ". ")
			}
		}

		win := spec.Window
		if win == 0 {
			win = ir.FallbackWindow
		}
		fid := req.Fidelity
		if fid == "" {
			fid = History
		}
		cr := Request{
			IncludeGenerated: req.IncludeGenerated,
			Nodes:            n.Segment.Nodes,
			From:             req.From,
			To:               req.To,
			Fidelity:         fid,
			Native:           req.Native,
			Limit:            spec.Limit,
			Window:           win,
			Mappings:         maps,
			Briefing:         bf,
			Redact:           req.Redact,
			Limits:           req.Limits,
		}
		archive, err := Archive(n.Segment.Nodes, cr)
		if err != nil {
			return GraphResult{}, fmt.Errorf("archive %s: %w", n.ID, err)
		}
		cr.Briefing.HistoryRecords = bytes.Count(archive, []byte{'\n'})
		rendered := Render(cr)
		rendered.Report.Capacity = spec.Capacity
		rendered.Report.Archive = spec.ArchivePath
		if rendered.Report.Blocked != "" {
			return GraphResult{}, fmt.Errorf("convert %s: %s", n.ID, rendered.Report.Blocked)
		}

		out.Nodes[n.ID] = NodeConversion{
			SourceID: n.ID,
			TargetID: tid,
			Result:   rendered,
			Archive:  archive,
		}
		out.Report.NodesConverted++
		out.Report.TotalUsed += rendered.Report.Used
		out.Report.TotalMessages += rendered.Report.Messages
		out.Report.PerNode = append(out.Report.PerNode, NodeReport{
			SourceID: n.ID,
			TargetID: tid,
			Edge:     n.Edge,
			Title:    n.Title,
			Report:   rendered.Report,
		})
	}
	return out, nil
}
