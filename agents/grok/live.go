package grok

import (
	"context"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Live checks whether any Grok Build daemon/app process holds a session's SQLite DB or
// WAL file open (never locking the file and ignoring hopsesh's own watcher descriptors).
func (m *Module) Live(ctx context.Context, h agent.Host, in agent.Install, ids []agent.SessionID) (map[agent.SessionID]agent.LiveInfo, error) {
	out := make(map[agent.SessionID]agent.LiveInfo, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	for _, sid := range ids {
		out[sid] = agent.LiveInfo{State: agent.Ended}
	}
	if h.Locks() == nil {
		return out, nil
	}
	var paths []string
	ownerByPath := map[string]agent.SessionID{}
	for _, sid := range ids {
		if !validSessionID(string(sid)) {
			continue
		}
		db := sessionDBPath(h, in, string(sid))
		wal := db + "-wal"
		shm := db + "-shm"
		paths = append(paths, db, wal, shm)
		ownerByPath[db] = sid
		ownerByPath[wal] = sid
		ownerByPath[shm] = sid
	}
	if len(paths) == 0 {
		return out, nil
	}
	lo, ok := h.Locks().(agent.LockOpeners)
	if !ok {
		for _, sid := range ids {
			out[sid] = agent.LiveInfo{State: agent.Unknown}
		}
		return out, nil
	}
	held, err := lo.Openers(ctx, paths)
	if err != nil {
		// Fall back to unknown if opener inspection is unavailable; never probe flock
		// on an active SQLite database file.
		for _, sid := range ids {
			out[sid] = agent.LiveInfo{State: agent.Unknown}
		}
		return out, nil
	}
	var allPIDs []int
	seenPID := map[int]bool{}
	for _, pids := range held {
		for _, pid := range pids {
			if !seenPID[pid] {
				seenPID[pid] = true
				allPIDs = append(allPIDs, pid)
			}
		}
	}
	var names, commands map[int]string
	if len(allPIDs) > 0 && h.Procs() != nil {
		names, _ = h.Procs().Names(ctx, allPIDs)
		if pc, ok := h.Procs().(agent.ProcCommands); ok {
			commands, _ = pc.Commands(ctx, allPIDs)
		}
	}
	var daemonIdx *daemonIndex
	for _, p := range paths {
		sid := ownerByPath[p]
		pids := held[p]
		if len(pids) == 0 {
			continue
		}
		var livePIDs []int
		for _, pid := range pids {
			if isHopseshProcess(names[pid], commands[pid]) {
				continue
			}
			livePIDs = append(livePIDs, pid)
		}
		if len(livePIDs) == 0 {
			continue
		}
		info := out[sid]
		info.State = agent.Live
		info.App = true
		seenOnSid := map[int]bool{}
		for _, pr := range info.Procs {
			seenOnSid[pr.PID] = true
		}
		for _, pid := range livePIDs {
			if seenOnSid[pid] {
				continue
			}
			seenOnSid[pid] = true
			info.Procs = append(info.Procs, agent.LiveProc{PID: pid, App: true})
		}
		if info.PID == 0 && len(info.Procs) > 0 {
			info.PID = info.Procs[0].PID
		}
		if info.Status == "" {
			if daemonIdx == nil {
				di := readDaemonIndex(ctx, h, in)
				daemonIdx = &di
			}
			if _, _, heldTurn, err := readSessionMetaFromDB(ctx, h, in, string(sid)); err == nil && (heldTurn || daemonIdx.createOwner[string(sid)]) {
				info.Status = "working"
			} else {
				info.Status = "idle"
			}
		}
		out[sid] = info
	}
	return out, nil
}

func isHopseshProcess(name, command string) bool {
	base := name
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	if base == "hopsesh" || base == "hopsesh-app" {
		return true
	}
	if command == "" {
		return false
	}
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return false
	}
	prog := fields[0]
	if i := strings.LastIndexAny(prog, `/\`); i >= 0 {
		prog = prog[i+1:]
	}
	return prog == "hopsesh" || prog == "hopsesh-app"
}
