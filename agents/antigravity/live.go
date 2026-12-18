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
	names, commands := processInfo(ctx, h, held)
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
		// The app's and the IDE's stores are opened by their own language servers; a
		// process that is the app's (by its name or its arguments) is the app's whatever
		// the store. Deduplicate inherited FDs of the same kind within a single lock file
		// so Electron helper/child processes do not count as independent open copies.
		// Never treat hopsesh's own file-watcher descriptors as an open conversation.
		info := agent.LiveInfo{State: agent.Live, App: l.st.Kind != ""}
		var seenApp, seenCLI bool
		for _, pid := range pids {
			if isHopseshProcess(names[pid], commands[pid]) {
				continue
			}
			app := l.st.Kind != "" || appProcess(names[pid], commands[pid])
			info.App = info.App || app
			if app {
				if seenApp {
					continue
				}
				seenApp = true
			} else {
				if seenCLI {
					continue
				}
				seenCLI = true
			}
			info.Procs = append(info.Procs, agent.LiveProc{PID: pid, App: app})
		}
		if len(pids) > 0 && len(info.Procs) == 0 {
			continue
		}
		if len(info.Procs) > 0 {
			info.PID = info.Procs[0].PID
		}
		if statuses[l.st.Dir] == nil {
			statuses[l.st.Dir] = summaries(ctx, h, l.st)
		}
		info.Status = runStatus(statuses[l.st.Dir][string(l.sid)].Status)
		if prev := out[l.sid]; prev.State == agent.Live {
			info.App = info.App || prev.App
			info.Procs = append(prev.Procs, info.Procs...)
			if info.PID == 0 {
				info.PID = prev.PID
			}
			if info.Status == "" {
				info.Status = prev.Status
			}
		}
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

// processInfo names the processes that have a lock open and gives their command lines,
// best effort: none when the machine cannot tell.
func processInfo(ctx context.Context, h agent.Host, held map[string][]int) (names, commands map[int]string) {
	var pids []int
	for _, ps := range held {
		pids = append(pids, ps...)
	}
	if len(pids) == 0 || h.Procs() == nil {
		return nil, nil
	}
	names, _ = h.Procs().Names(ctx, pids)
	if pc, ok := h.Procs().(agent.ProcCommands); ok {
		commands, _ = pc.Commands(ctx, pids)
	}
	return names, commands
}

// appProcess: the process is the Antigravity desktop app's. That is the app itself (the
// Electron app, bundle com.google.antigravity: "Antigravity" and its "Antigravity
// Helper (…)" processes, cut to 16 bytes by macOS), or the language server it starts,
// which holds the app's conversations open: language_server run with --subclient_type
// hub or --app_data_dir antigravity (the app's store; agy's is antigravity-cli), or run
// from inside the app's bundle (Antigravity.app/Contents/Resources/bin/language_server).
// agy itself, which has its own conversations open in-process, is not.
func appProcess(name, command string) bool {
	if strings.HasPrefix(name, "Antigravity") {
		return true
	}
	if strings.Contains(command, "Antigravity.app/Contents/") {
		return true
	}
	if name != "language_server" && !strings.Contains(command, "language_server") {
		return false
	}
	f := strings.Fields(command)
	for i, a := range f {
		next := ""
		if i+1 < len(f) {
			next = f[i+1]
		}
		switch {
		case a == "--subclient_type" && next == "hub", a == "--subclient_type=hub",
			a == "--app_data_dir" && next == "antigravity", a == "--app_data_dir=antigravity":
			return true
		}
	}
	return false
}

// isHopseshProcess reports whether a process holding a descriptor on a lock file is
// hopsesh itself (for example, macOS fsnotify kqueue watchers).
func isHopseshProcess(name, command string) bool {
	base := name
	if idx := strings.LastIndexAny(base, `/\`); idx >= 0 {
		base = base[idx+1:]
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
	if idx := strings.LastIndexAny(prog, `/\`); idx >= 0 {
		prog = prog[idx+1:]
	}
	return prog == "hopsesh" || prog == "hopsesh-app"
}
