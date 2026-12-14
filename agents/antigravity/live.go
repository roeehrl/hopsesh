package antigravity

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Live finds open conversations by their presence locks, presence/<id>.lock, which a
// program holds (flock, exclusive) while it has the conversation open; the file stays
// after it closes. The lock is never taken, even for a moment, where the machine can name
// the processes that have the file open (decision D5): a program opening the conversation
// just then would fail. Where it cannot, a momentary probe that takes no lock that is
// held is the fallback, and where neither can tell, an open conversation's state is
// unknown. The summaries cache says whether an open one is working.
func (m *Module) Live(ctx context.Context, h agent.Host, in agent.Install, ids []agent.SessionID) (map[agent.SessionID]agent.LiveInfo, error) {
	out := make(map[agent.SessionID]agent.LiveInfo, len(ids))
	want := map[string]bool{}
	for _, sid := range ids {
		out[sid] = agent.LiveInfo{State: agent.Ended}
		want[string(sid)] = true
	}
	type lock struct {
		sid agent.SessionID
		st  store
	}
	locks := map[string]lock{}
	var paths []string
	for _, s := range stores(h, in) {
		infos, err := h.FS().ReadDir(h.Path().Join(s.Dir, "presence"))
		if err != nil {
			continue // no presence folder: nothing of this store's is open
		}
		for _, fi := range infos {
			sid, ok := strings.CutSuffix(fi.Name(), ".lock")
			if !ok || !want[sid] {
				continue
			}
			p := s.presence(h, sid)
			locks[p] = lock{agent.SessionID(sid), s}
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return out, nil
	}
	sort.Strings(paths)
	held, known, err := lockOpeners(ctx, h, paths)
	if err != nil {
		return nil, err
	}
	statuses := map[string]map[string]summaryRow{}
	for _, p := range paths {
		l := locks[p]
		if !known[p] {
			out[l.sid] = agent.LiveInfo{State: agent.Unknown}
			continue
		}
		pids, open := held[p]
		if !open {
			continue
		}
		info := agent.LiveInfo{State: agent.Live, App: l.st.Kind != ""}
		for _, pid := range pids {
			info.Procs = append(info.Procs, agent.LiveProc{PID: pid, App: info.App})
		}
		if len(pids) > 0 {
			info.PID = pids[0]
		}
		if statuses[l.st.Dir] == nil {
			statuses[l.st.Dir] = summaries(ctx, h, l.st)
		}
		info.Status = runStatus(statuses[l.st.Dir][string(l.sid)].Status)
		out[l.sid] = info
	}
	return out, nil
}

// lockOpeners is which lock files are open (with the processes that have them, when the
// machine can name them) and which could be told at all. It asks the machine for each
// file's openers, which takes no lock; a machine that cannot tell is probed instead.
func lockOpeners(ctx context.Context, h agent.Host, paths []string) (open map[string][]int, known map[string]bool, err error) {
	known = map[string]bool{}
	if lo, ok := h.Locks().(agent.LockOpeners); ok {
		open, err = lo.Openers(ctx, paths)
		if err == nil {
			for _, p := range paths {
				known[p] = true
			}
			return open, known, nil
		}
		if !errors.Is(err, agent.ErrUnsupported) {
			return nil, nil, err
		}
	}
	states, err := h.Locks().Probe(ctx, paths)
	if err != nil {
		return nil, nil, err
	}
	open = map[string][]int{}
	var held []string
	for _, p := range paths {
		switch states[p] {
		case agent.LockHeld:
			known[p], open[p] = true, nil
			held = append(held, p)
		case agent.LockFree:
			known[p] = true
		}
	}
	if len(held) > 0 {
		if holders, err := h.Locks().Holders(ctx, held); err == nil {
			for _, p := range held {
				open[p] = holders[p]
			}
		}
	}
	return open, known, nil
}

// runStatus is an open conversation's state in the summaries cache, in hopsesh's words.
func runStatus(s string) string {
	switch strings.TrimPrefix(s, "CASCADE_RUN_STATUS_") {
	case "RUNNING", "BUSY", "CANCELING":
		return "working"
	case "IDLE":
		return "idle"
	}
	return ""
}
