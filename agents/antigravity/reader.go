package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strconv"
	"strings"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// Read is the conversation's prompts and replies as IR, for hopsesh's lineage of a moved
// conversation: each node anchored to its step (step:<idx>), so a copy whose paths were
// rewritten is matched to its source step for step. It reads the database, else (a copy
// the core staged, or a peer's package where nothing reads databases) the conversation
// file. Its cursor counts steps, the same in both, and its head is the last node.
//
// It is the start of PR 5's Reader: tool calls, their results and reasoning are not lifted
// yet, so a conversation does not continue in another agent with them.
func (m *Module) Read(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary, from ir.Cursor) (ir.Segment, error) {
	rows, err := m.readSteps(ctx, h, in, s)
	if err != nil {
		return ir.Segment{}, err
	}
	return segment(h, s, rows, from)
}

// readSteps reads a conversation's rows from wherever they are: a file other than its
// anchor (a copy the core staged) is read as a file only.
func (m *Module) readSteps(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary) (map[string][][]any, error) {
	anchor := anchorOf(h, in, s.Key.Session)
	readFile := func(p string) (map[string][][]any, error) {
		fi, err := h.FS().Stat(p)
		if err != nil {
			return nil, err
		}
		data, err := h.FS().ReadFile(p, fi.Size()+1)
		if err != nil {
			return nil, err
		}
		c, err := parseConvFile(p, data)
		if err != nil {
			return nil, err
		}
		if err := checkRows(c.Rows); err != nil {
			return nil, &agent.FormatError{Path: p, Err: fmt.Errorf("%w (%v)", errFormat, err)}
		}
		return c.Rows, nil
	}
	if s.Path != "" && h.Path().Clean(s.Path) != h.Path().Clean(anchor) {
		return readFile(s.Path)
	}
	if _, err := sqlOf(h); err != nil {
		// Nothing reads databases here (a peer's package): the file hopsesh placed.
		rows, ferr := readFile(anchor)
		if errors.Is(ferr, fs.ErrNotExist) {
			return nil, err
		}
		return rows, ferr
	}
	st, err := locate(h, in, s.Key.Session)
	if err != nil {
		return nil, err
	}
	return readRows(ctx, h, st.db(h, string(s.Key.Session)))
}

// nativeFormat names agy 1.5.30's steps in the IR.
const nativeFormat = "antigravity.step"

// segment lifts the steps to IR and returns what follows from.
func segment(h agent.Host, s agent.Summary, rows map[string][][]any, from ir.Cursor) (ir.Segment, error) {
	seg := ir.Segment{Header: ir.Header{Agent: string(id), SessionID: string(s.Key.Session), Title: s.Title}}
	if tr := rows["trajectory_metadata_blob"]; len(tr) > 0 {
		if b, ok := tr[0][1].([]byte); ok {
			if t, err := pb.ReadTrajectory(b); err == nil {
				seg.Header.Created, seg.Header.GitBranch = t.CreatedAt, t.Branch
				if len(t.Workspaces) > 0 {
					seg.Header.CWD = uriPath(h, t.Workspaces[0])
				}
			}
		}
	}
	steps := rows["steps"]
	var (
		nodes []ir.Node
		owner []int // the step each node came from
	)
	for i, r := range steps {
		b, _ := r[col("steps", "step_payload")].([]byte)
		if b == nil {
			continue
		}
		st, err := pb.ReadStep(b)
		if err != nil {
			return ir.Segment{}, err
		}
		idx, _ := r[col("steps", "idx")].(int64)
		native := func(part string) *ir.Native {
			anchor := "step:" + strconv.FormatInt(idx, 10) + part
			payload, _ := json.Marshal(map[string]any{"idx": idx, "type": st.Type})
			return &ir.Native{Format: nativeFormat, Anchor: anchor, Payload: payload}
		}
		switch st.Type {
		case pb.StepUserInput:
			if t := promptText(st.UserText); strings.TrimSpace(t) != "" {
				nodes = append(nodes, ir.Node{Kind: ir.KindMessage, Actor: ir.User, Time: st.CreatedAt, Text: t, Native: native("")})
				owner = append(owner, i)
			}
		case pb.StepPlannerResponse:
			if strings.TrimSpace(st.Response) != "" {
				nodes = append(nodes, ir.Node{Kind: ir.KindMessage, Actor: ir.Agent, Time: st.CreatedAt, Text: st.Response, Native: native("")})
				owner = append(owner, i)
			}
		}
	}
	ir.Chain(nodes, "")
	seg.Cursor = ir.Cursor{Offset: int64(len(steps))}
	if len(nodes) > 0 {
		seg.Cursor.Head = nodes[len(nodes)-1].ID
	}
	if from.Offset == 0 && from.Head == "" {
		seg.Nodes = nodes
		return seg, nil
	}
	diverged := fmt.Errorf("%w: the Antigravity conversation %s no longer continues from the point read before", agent.ErrDiverged, s.Key.Session)
	if from.Offset == 0 {
		for i, n := range nodes {
			if n.ID == from.Head {
				seg.Nodes = nodes[i+1:]
				return seg, nil
			}
		}
		return ir.Segment{}, diverged
	}
	if from.Offset > int64(len(steps)) {
		return ir.Segment{}, diverged
	}
	start := len(nodes)
	var head ir.NodeID
	for i := range nodes {
		if int64(owner[i]) < from.Offset {
			head = nodes[i].ID
		} else {
			start = i
			break
		}
	}
	if head != from.Head {
		return ir.Segment{}, diverged
	}
	seg.Nodes = nodes[start:]
	return seg, nil
}
