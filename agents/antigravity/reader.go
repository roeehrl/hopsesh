package antigravity

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// Read is the conversation as IR (projection.go): prompts, replies, their reasoning, tool
// calls and their results, and subagents' answers, each node anchored to its step
// (step:<idx>), so a copy whose paths were rewritten is matched to its source step for
// step. It reads the database, else (a copy the core staged, or a peer's package where
// nothing reads databases) the conversation file. Its cursor counts steps, the same in
// both, and its head is the last node.
func (m *Module) Read(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary, from ir.Cursor) (ir.Segment, error) {
	r, err := m.readSteps(ctx, h, in, s)
	if err != nil {
		return ir.Segment{}, err
	}
	return segment(h, s, r.rows, r.projector(ctx, h, in, string(s.Key.Session)), from)
}

// read is a conversation's rows, and where they were read from: its store (nil when
// unknown), and SQL or the conversation file.
type read struct {
	rows  map[string][][]any
	store *store
	sql   bool
	file  string // the conversation file read, when not through SQL
}

// readSteps reads a conversation's rows from wherever they are: a file other than its
// anchor (a copy the core staged) is read as a file only.
func (m *Module) readSteps(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary) (read, error) {
	anchor := anchorOf(h, in, s.Key.Session)
	readFile := func(p string) (read, error) {
		c, err := readConvFile(h, p)
		if err != nil {
			return read{}, err
		}
		if err := checkRows(c.Rows); err != nil {
			return read{}, &agent.FormatError{Path: p, Err: fmt.Errorf("%w (%v)", errFormat, err)}
		}
		r := read{rows: c.Rows, file: p}
		if st, ok := stagedStoreOf(h, p, c.Header.Store); ok {
			r.store = &st
		} else if st, ok := storeOf(h, in, c.Header.Store); ok {
			r.store = &st
		}
		return r, nil
	}
	if s.Path != "" && h.Path().Clean(s.Path) != h.Path().Clean(anchor) {
		return readFile(s.Path)
	}
	if _, err := sqlOf(h); err != nil {
		// Nothing reads databases here (a peer's package): the file hopsesh placed.
		r, ferr := readFile(anchor)
		if errors.Is(ferr, fs.ErrNotExist) {
			return read{}, err
		}
		return r, ferr
	}
	st, err := locate(h, in, s.Key.Session)
	if err != nil {
		return read{}, err
	}
	rows, err := readRows(ctx, h, st.db(h, string(s.Key.Session)), historyRead, agent.HistorySQLLimits(ctx))
	return read{rows: rows, store: &st, sql: true}, agent.SQLTooLarge(ctx, err, ir.StageRead)
}

func stagedStoreOf(h agent.Host, p, storeName string) (store, bool) {
	if storeName == "" || !slicesHasStore(storeName) {
		return store{}, false
	}
	pa := h.Path()
	sessionsDir := pa.Dir(pa.Clean(p))
	agentDir := pa.Dir(sessionsDir)
	hopseshDir := pa.Dir(agentDir)
	root := pa.Dir(hopseshDir)
	if pa.Base(sessionsDir) != "sessions" || pa.Base(agentDir) != string(id) || pa.Base(hopseshDir) != "hopsesh" || root == "" || root == hopseshDir {
		return store{}, false
	}
	for _, s := range storeDirs {
		if s.name == storeName {
			return store{Dir: pa.Join(root, storeName), Kind: s.kind}, true
		}
	}
	return store{}, false
}

// readConvFile reads a conversation file.
func readConvFile(h agent.Host, p string) (convFile, error) {
	fi, err := h.FS().Stat(p)
	if err != nil {
		return convFile{}, err
	}
	data, err := h.FS().ReadFile(p, fi.Size()+1)
	if err != nil {
		return convFile{}, err
	}
	return parseConvFile(p, data)
}

// maxFullOutput bounds a tool's whole output read from agy's file of it.
const maxFullOutput = 1 << 20

// projector reads what the conversation cid's steps point to: agy's files of whole tool
// outputs in its brain/ folder, and its subagents' conversations, from where its rows
// were read.
func (r read) projector(ctx context.Context, h agent.Host, in agent.Install, cid string) projector {
	var pj projector
	if r.store != nil {
		st := *r.store
		pj.fullOutput = func(uri string) (string, bool) {
			u, err := url.Parse(uri)
			if err != nil || u.Scheme != "file" {
				return "", false
			}
			marker := "/brain/" + cid + "/"
			i := strings.Index(u.Path, marker)
			if i < 0 {
				return "", false
			}
			rel := u.Path[i+len(marker):]
			if rel == "" || path.Clean(rel) != rel || strings.HasPrefix(rel, "../") || path.IsAbs(rel) {
				return "", false
			}
			full := h.Path().Join(append([]string{st.Dir, "brain", cid}, strings.Split(rel, "/")...)...)
			fi, err := h.FS().Stat(full)
			if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxFullOutput {
				return "", false
			}
			b, err := h.FS().ReadFile(full, maxFullOutput)
			if err != nil || !utf8.Valid(b) {
				return "", false
			}
			return string(b), true
		}
	}
	pj.subagentAnswer = func(child string) (string, error) {
		var rows map[string][][]any
		if r.sql {
			st, err := locate(h, in, agent.SessionID(child))
			if err != nil {
				return "", err
			}
			if rows, err = readRows(ctx, h, st.db(h, child), answerRead, agent.HistorySQLLimits(ctx)); err != nil {
				return "", agent.SQLTooLarge(ctx, err, ir.StageRead)
			}
		} else {
			// Its file is beside the one read (childRel's form, for a staged copy too).
			c, err := readConvFile(h, h.Path().Join(h.Path().Dir(r.file), h.Path().Base(strings.TrimSuffix(r.file, ".jsonl"))+".children", child+".jsonl"))
			if err != nil {
				return "", err
			}
			rows = c.Rows
		}
		steps, _, err := decodeSteps(rows)
		if err != nil {
			return "", err
		}
		return lastAnswer(steps), nil
	}
	return pj
}

// nativeFormat names agy 1.5.30's steps in the IR.
const nativeFormat = "antigravity.step"

// decodeSteps reads the steps' payloads, with each one's idx.
func decodeSteps(rows map[string][][]any) ([]pb.Step, []int64, error) {
	var (
		steps []pb.Step
		idxs  []int64
	)
	for _, r := range rows["steps"] {
		idx, _ := r[col("steps", "idx")].(int64)
		b, _ := r[col("steps", "step_payload")].([]byte)
		var st pb.Step
		if b != nil {
			var err error
			if st, err = pb.ReadStep(b); err != nil {
				return nil, nil, err
			}
		}
		steps = append(steps, st)
		idxs = append(idxs, idx)
	}
	return steps, idxs, nil
}

// segment lifts the steps to IR and returns what follows from.
func segment(h agent.Host, s agent.Summary, rows map[string][][]any, pj projector, from ir.Cursor) (ir.Segment, error) {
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
	for _, r := range rows["gen_metadata"] {
		if b, ok := r[col("gen_metadata", "data")].([]byte); ok {
			if g, err := pb.ReadGeneration(b); err == nil && g.Model != "" {
				seg.Header.Model = g.Model
			}
		}
	}
	steps, idxs, err := decodeSteps(rows)
	if err != nil {
		return ir.Segment{}, err
	}
	p := pj.project(steps, idxs)
	nodes, owner := p.nodes, p.owner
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
