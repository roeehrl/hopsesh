package move

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/convert"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// portableWrite prepares cloud returns through the same complete-payload policy as
// local/SSH continuations. A capacity rollover preserves the original byte-for-byte.
func portableWrite(ctx context.Context, h agent.Host, m agent.Module, in agent.Install, original *agent.Summary, full []ir.Node, req ir.WriteRequest, r convert.Request) (ir.WriteRequest, convert.Result, bool, error) {
	if original != nil {
		reader, ok := m.(agent.Reader)
		if !ok {
			return req, convert.Result{}, false, fmt.Errorf("cannot preserve the original's portable history")
		}
		seg, err := reader.Read(ctx, h, in, *original, ir.Cursor{})
		if err != nil {
			return req, convert.Result{}, false, err
		}
		if seg.Cursor != req.Expect {
			return req, convert.Result{}, false, fmt.Errorf("original changed since planning; make a new plan")
		}
		full = append(append([]ir.Node(nil), seg.Nodes...), full...)
	}
	capacity, err := agent.CapacityFor(ctx, m, h, in, original)
	if err != nil {
		return req, convert.Result{}, false, err
	}
	rolled := original != nil && (capacity.Unknown || capacity.Allowance() < 4096)
	if rolled {
		capacity, err = agent.CapacityFor(ctx, m, h, in, nil)
		if err != nil {
			return req, convert.Result{}, false, err
		}
		req.Mode = ir.WriteNew
		req.SessionID = string(agent.NewSessionID(m, in, time.Now(), newID))
		req.Expect = ir.Cursor{}
		r.Nodes = full
	}
	allowance := capacity.Allowance()
	r.Limits = ir.LimitsFrom(ctx)
	r.Window = capacity.EffectiveWindow()
	r.Limit = &allowance
	if req.SessionID == "" || req.SessionID == "." || req.SessionID == ".." || strings.ContainsAny(req.SessionID, "/\\") {
		return req, convert.Result{}, rolled, fmt.Errorf("invalid session ID for portable archive")
	}
	path := h.Path().Join(in.Main(), "hopsesh", "archives", req.SessionID+".jsonl")
	r.Briefing.HistoryFile = path
	r.Briefing.TargetOS = h.Facts().OS
	sourceID := r.Briefing.SourceID
	if original != nil {
		sourceID = string(original.Key.Session)
	}
	archive, err := preservedArchive(h, m, in, sourceID, full, r)
	if err != nil {
		return req, convert.Result{}, rolled, err
	}
	r.Briefing.HistoryRecords = bytes.Count(archive, []byte{'\n'})
	rendered := convert.Render(r)
	rendered.Report.Capacity = capacity
	rendered.Report.Archive = path
	if rendered.Report.Blocked != "" {
		return req, rendered, rolled, fmt.Errorf("%s", rendered.Report.Blocked)
	}
	if err = capacity.Check(rendered.Items); err != nil {
		return req, rendered, rolled, err
	}
	if err = agent.CheckSpace(h.FS(), path, int64(len(archive))); err != nil {
		return req, rendered, rolled, err
	}
	if err = h.FS().WriteFile(path, archive, 0o600); err != nil {
		return req, rendered, rolled, fmt.Errorf("preserving portable history: %w", err)
	}
	req.Items = rendered.Items
	req.Capacity = &capacity
	return req, rendered, rolled, nil
}

// Archive lookup is deterministic under the selected agent/account root. Neither
// a model message nor an imported archive can nominate an arbitrary file to read.
// The prior archive is re-read record by record under the current redaction/mapping
// policy, then the new history is merged in, without holding several copies.
func preservedArchive(h agent.Host, m agent.Module, in agent.Install, id string, nodes []ir.Node, r convert.Request) ([]byte, error) {
	w := convert.NewArchiveWriter(r)
	if id != "" && !strings.ContainsAny(id, "/\\") && id != ".." {
		path := h.Path().Join(in.Main(), "hopsesh", "archives", id+".jsonl")
		f, err := h.FS().Open(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return nil, err
		default:
			err = w.AddArchive(f)
			f.Close()
			if err != nil {
				return nil, fmt.Errorf("reading the preserved archive: %w", err)
			}
		}
	}
	if err := w.AddNodes(nodes); err != nil {
		return nil, err
	}
	if err := w.AddBriefing(); err != nil {
		return nil, err
	}
	return w.Bytes(), nil
}

// activeCopies excludes a retained rollover replica only while its native cursor is
// unchanged. New work in the retained original remains visible as a conflict.
func activeCopies(ctx context.Context, in Input, opt Options) []Copy {
	if opt.TargetSession != "" {
		return in.Copies
	}
	manifests := []*lineage.Manifest{in.Lineage}
	for _, c := range in.Copies {
		manifests = append(manifests, c.Lineage)
	}
	undone := map[string]bool{}
	for _, m := range manifests {
		if m != nil {
			for _, c := range m.Compensations {
				undone[c.Operation] = true
			}
		}
	}
	present := func(r lineage.Replica) bool {
		if r.Key == in.Session.Key && r.Endpoint == in.Source.Machine.Facts.Endpoint {
			return true
		}
		for _, c := range in.Copies {
			if r.Key == c.Summary.Key && r.Endpoint == in.Target.Machine.Facts.Endpoint {
				return true
			}
		}
		return false
	}
	var out []Copy
	for _, c := range in.Copies {
		retired := false
		if c.Live.State != agent.Live {
			for _, m := range manifests {
				if m == nil {
					continue
				}
				for _, hop := range m.Hops {
					if hop.Rollover == nil || undone[hop.ID] || !present(m.Replica(hop.To)) {
						continue
					}
					old := m.Replica(hop.Rollover.Replica)
					if old.Key != c.Summary.Key || old.Endpoint != in.Target.Machine.Facts.Endpoint {
						continue
					}
					seg, err := readSegment(ctx, in.Target, c.Summary)
					if err == nil && seg.Cursor.Head != "" && seg.Cursor.Head == hop.Rollover.Cursor.Head {
						retired = true
					}
				}
			}
		}
		if !retired {
			out = append(out, c)
		}
	}
	return out
}

// verifyCapacity checks, before anything is written, that every session the plan writes
// still fits where it goes: the settings the window comes from are the same, and what is
// added fits what the destination takes now. It stops a transfer here rather than half way
// through; the writes then go by the plan's own capacities (ir.WriteRequest.Capacity).
func verifyCapacity(ctx context.Context, p *Plan, in Input, h agent.Host) error {
	cp, tgt := p.Continue, in.Target
	stale := func(planned ir.Capacity, s *agent.Summary, items []ir.Item) error {
		now, err := agent.CapacityFor(ctx, tgt.Module, h, tgt.Install, s)
		if err != nil {
			return err
		}
		if now.ConfigHash != planned.ConfigHash || now.Unknown != planned.Unknown {
			return fmt.Errorf("destination capacity changed since planning (the model settings differ); refresh the plan")
		}
		if err := now.Check(items); err != nil {
			return fmt.Errorf("destination capacity changed since planning; refresh the plan: %w", err)
		}
		return nil
	}
	if err := stale(cp.Report.Capacity, cp.AppendTo, cp.items); err != nil {
		return err
	}
	if p.Graph == nil {
		return nil
	}
	// The other new sessions share one measurement: the largest has to fit.
	var largest []ir.Item
	var fresh *ir.Capacity
	for i := range p.Graph.graph.Nodes {
		n := &p.Graph.graph.Nodes[i]
		conv, ok := p.Graph.converted.Nodes[n.ID]
		if n.ID == p.Graph.graph.RootID || !ok {
			continue
		}
		var pc *plannedChildLineage
		if p.Graph.rt != nil {
			pc = p.Graph.rt.children[n.ID]
		}
		planned, items := conv.Result.Report.Capacity, conv.Result.Items
		switch {
		case pc != nil && pc.relation == graphActionSame:
		case pc != nil && pc.relation == graphActionAppend:
			if err := stale(planned, &pc.targetSummary, items); err != nil {
				return fmt.Errorf("sub-session %q: %w", nonEmpty(n.Title, n.ID), err)
			}
		default:
			if fresh == nil || ir.ItemsCost(items) > ir.ItemsCost(largest) {
				fresh, largest = &planned, items
			}
		}
	}
	if fresh == nil {
		return nil
	}
	return stale(*fresh, nil, largest)
}
