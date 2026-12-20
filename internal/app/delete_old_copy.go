package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/roeehrl/hopsesh/internal/core/audit"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// DeleteOldCopyOptions controls safety overrides when deleting a moved-out old copy.
// Live open checks are never bypassed, even when Force is true.
type DeleteOldCopyOptions struct {
	Force bool `json:"force,omitempty"`
}

// DeleteOldCopyResult reports what deleting a moved-out old copy removed.
type DeleteOldCopyResult struct {
	DeletedKey      string   `json:"deletedKey"`
	DeletedMachine  string   `json:"deletedMachine"`
	DeletedFiles    int      `json:"deletedFiles"`
	DeletedChildren int      `json:"deletedChildren"`
	ActiveMachine   string   `json:"activeMachine,omitempty"`
	ActiveKey       string   `json:"activeKey,omitempty"`
	Warnings        []string `json:"warnings,omitempty"`
}

// DeleteOldCopy permanently removes a departed old copy and its native files/databases,
// retires its return slot on the active copy's lineage manifest, and marks local move
// journals whose source was cleaned so undo will not delete the remaining active copy.
func (a *App) DeleteOldCopy(ctx context.Context, inv *Inventory, machine, key string, opts DeleteOldCopyOptions) (*DeleteOldCopyResult, error) {
	if inv == nil {
		return nil, errors.New("no inventory available; refresh first")
	}
	old, found := findEntryExact(inv, machine, key)
	if !found {
		return nil, fmt.Errorf("%w: session %s on %s was not found", agent.ErrNotFound, key, machine)
	}
	if old.Location.IsCloud() {
		return nil, errors.New("cloud sessions cannot be deleted from here; archive them in their cloud instead")
	}
	if old.Departure == nil || old.Departure.Status == "forked" {
		return nil, errors.New("only an old copy left behind by a move can be deleted here")
	}

	oldMachine := inv.Machine(old.Machine)
	if oldMachine == nil || oldMachine.host == nil {
		return nil, fmt.Errorf("%s was not reached; scan it first", old.Machine)
	}
	if a.Released(old.Session.Key, old.Departure.Operation) && !opts.Force {
		return nil, errors.New("released-old-copy: this old copy was unblocked to continue working; confirm force deletion to delete it anyway")
	}

	mod, ok := a.Module(old.Agent)
	if !ok {
		return nil, fmt.Errorf("%s is turned off", a.agentName(old.Agent))
	}
	if (mod.Spec().ID == "antigravity" || mod.Spec().ID == "grok") && !oldMachine.Local && !oldMachine.host.IsSnapshot() {
		return nil, fmt.Errorf("this %s conversation can only be cleaned up on the machine where it lives", mod.Spec().Name)
	}
	in, installed := oldMachine.InstallProfile(old.Agent, old.Session.Key.Profile)
	if !installed {
		return nil, fmt.Errorf("%s install for %s was not found on %s", mod.Spec().Name, old.Session.Key, old.Machine)
	}
	ch, err := oldMachine.host.For(ctx, mod.Spec(), in, nil)
	if err != nil {
		return nil, err
	}
	fsys, err := oldMachine.host.FS(ctx)
	if err != nil {
		return nil, err
	}
	pa := oldMachine.host.Path()

	// Collect cleaner targets (for DB agents) or bundle targets (for file agents) upfront
	// so live checks inspect all child/subagent IDs too.
	sid := old.Session.Key.Session
	var cleaner agent.SessionCleaner
	var cleanerChildren []agent.SessionID
	var cleanerPaths []string
	var bundle agent.Bundle
	if sc, ok := mod.(agent.SessionCleaner); ok {
		cleaner = sc
		cleanerChildren, cleanerPaths, err = sc.CleanupTargets(ctx, ch, in, sid)
		if err != nil && !errors.Is(err, agent.ErrNotFound) {
			return nil, err
		}
	} else {
		bundle, err = mod.Bundle(ctx, ch, in, old.Session)
		if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, agent.ErrNotFound) {
			return nil, err
		}
	}

	// Hard live check: never allow deleting an open session (or open child/subagent).
	if err := checkClosed(ctx, mod, ch, in, sid, cleanerChildren); err != nil {
		return nil, err
	}

	// Divergence and active-copy verification (bypassable only with opts.Force).
	if (old.Departure.SourceChanged || old.Departure.Status == "diverged") && !opts.Force {
		return nil, errors.New("diverged-old-copy: this old copy has changes after the move that are not in the active copy; confirm force deletion to discard them")
	}

	activeEntry, activeFound := findEntryExact(inv, old.Departure.Machine, old.Departure.Key)
	activeValid := activeFound && !activeEntry.Location.IsCloud() && (activeEntry.Departure == nil || activeEntry.Departure.Status == "forked")
	if !activeValid {
		// In multi-hop clouds or if active was unreachable, also check cloud entry presence.
		if activeFound && activeEntry.Location.IsCloud() {
			activeValid = true
		} else if !opts.Force {
			where := old.Departure.Cloud
			if where == "" {
				where = old.Departure.Machine
			}
			return nil, fmt.Errorf("unverified-active-copy: hopsesh cannot verify that the active copy on %s still exists; refresh or confirm force deletion anyway", where)
		}
	}

	// Read fresh lineage from old (before deletion) and active (when reachable).
	oldLin := old.Lineage
	if old.Session.Path != "" {
		if diskLin, rerr := lineage.Read(fsys, old.Session.Path, a.Cfg.History.Limits()); rerr == nil && diskLin != nil {
			oldLin = diskLin
		}
	}
	var oldReplicaID lineage.ReplicaID
	var family string
	fromHops := map[string]bool{}
	if old.Departure.Operation != "" {
		fromHops[old.Departure.Operation] = true
	}
	if oldLin != nil {
		family = oldLin.Family
		if _, id, ok := oldLin.FindBinding(old.Session.Key, oldMachine.host.Facts.Endpoint, in.BindingID()); ok {
			oldReplicaID = id
		} else if _, id, ok := oldLin.FindEndpoint(old.Session.Key, oldMachine.host.Facts.Endpoint); ok {
			oldReplicaID = id
		} else if _, id, ok := oldLin.Find(old.Session.Key, old.Machine); ok {
			oldReplicaID = id
		}
		if oldReplicaID != "" {
			for _, h := range oldLin.ActiveHops() {
				if h.From == oldReplicaID {
					fromHops[h.ID] = true
				}
			}
		}
	}

	if err := a.verifyCoveredByActive(ctx, inv, old, ch, in, oldLin, oldReplicaID, activeEntry, activeValid, opts.Force); err != nil {
		return nil, err
	}

	// Codex forks reference their parent rollout's bytes; warn/refuse without Force if an
	// active local/machine fork still depends on this rollout file.
	if old.Agent == "codex" && !opts.Force {
		if depTitle, dep := hasDependentCodexFork(inv, fsys, old); dep {
			return nil, fmt.Errorf("dependent-fork: a Codex fork on this machine (%s) depends on this rollout's file; confirm force deletion anyway", depTitle)
		}
	}

	// Perform the actual deletion.
	res := &DeleteOldCopyResult{
		DeletedKey:      old.Session.Key.String(),
		DeletedMachine:  old.Machine,
		DeletedChildren: len(cleanerChildren),
		ActiveMachine:   old.Departure.Machine,
		ActiveKey:       old.Departure.Key,
	}

	if cleaner != nil {
		stamp, hasStamp, err := move.StampNow(ctx, mod, ch, in, old.Session.Key)
		if err != nil && !errors.Is(err, agent.ErrNotFound) {
			return nil, err
		}
		if hasStamp && stamp != "" {
			if err := cleaner.Delete(ctx, ch, in, sid, stamp); err != nil && !errors.Is(err, agent.ErrNotFound) {
				return nil, err
			}
		}
		for _, p := range cleanerPaths {
			n, rerr := removeTree(fsys, pa, p)
			if rerr != nil {
				return res, fmt.Errorf("removing %s: %w", p, rerr)
			}
			res.DeletedFiles += n
		}
	} else {
		var childRollouts []string
		for _, bf := range bundle.Files {
			// Never delete a parent fork's rollout when deleting a departed Codex fork.
			if old.Agent == "codex" && bf.Role != agent.RoleMain && bf.Rewrite == agent.RewriteNone && strings.HasPrefix(bf.Rel, "sessions/") && !strings.Contains(bf.Rel, string(sid)) {
				continue
			}
			root := in.Root(bf.Root)
			if root == "" {
				continue
			}
			full := pa.Join(root, fromSlashPath(pa, bf.Rel))
			n, rerr := removeFile(fsys, full)
			if rerr != nil {
				return res, fmt.Errorf("removing %s: %w", full, rerr)
			}
			res.DeletedFiles += n
			if bf.Role != agent.RoleMain && strings.HasSuffix(bf.Rel, ".jsonl") && strings.HasPrefix(bf.Rel, "sessions/") {
				childRollouts = append(childRollouts, full)
			}
		}
		if len(childRollouts) > 0 {
			res.DeletedChildren = len(childRollouts)
		}
		if old.Session.Path != "" {
			for _, side := range []string{lineage.PathFor(old.Session.Path), lineage.TreePathFor(old.Session.Path)} {
				n, rerr := removeFile(fsys, side)
				if rerr != nil {
					return res, fmt.Errorf("removing %s: %w", side, rerr)
				}
				res.DeletedFiles += n
			}
		}
		for _, cr := range childRollouts {
			for _, side := range []string{lineage.PathFor(cr), lineage.TreePathFor(cr)} {
				n, _ := removeFile(fsys, side)
				res.DeletedFiles += n
			}
		}
		if old.Agent == "codex" {
			if homeRoot := in.Root("home"); homeRoot != "" {
				n, _ := removeFile(fsys, pa.Join(homeRoot, "thread-writer-locks", string(sid)+".lock"))
				res.DeletedFiles += n
			}
		}
		pruneEmptySessionDirs(fsys, pa, old, in)
	}

	// Update active copy's manifest with the CRDT Cleanup tombstone so its retired
	// return slot disappears cleanly.
	if activeValid && !activeEntry.Location.IsCloud() && activeEntry.Session.Path != "" {
		if err := a.markActiveCleaned(ctx, inv, activeEntry, old, oldLin, oldReplicaID); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("could not record cleanup on active copy: %v", err))
		}
	}

	// Clear stale local guard releases, movement notice caches, and mark move journals
	// whose source was cleaned so normal undo won't delete the only remaining copy.
	if oldMachine.Local {
		_ = a.RestoreBlock(old.Session.Key)
		for _, cid := range cleanerChildren {
			_ = a.RestoreBlock(agent.SessionKey{Agent: old.Session.Key.Agent, Profile: old.Session.Key.Profile, Session: cid})
		}
		_ = os.Remove(a.movementCachePath(old.Session.Key))
	}
	a.movementMemo.invalidate(family)
	if oldMachine.Local {
		a.markJournalsSourceCleaned(old.Session.Key, fromHops)
	}

	a.Audit.Write(audit.Entry{
		Action:  "delete-old-copy",
		Host:    old.Machine,
		Session: old.Session.Key.String(),
		Detail: map[string]any{
			"files":    res.DeletedFiles,
			"children": res.DeletedChildren,
			"force":    opts.Force,
			"active":   res.ActiveKey,
		},
	})
	return res, nil
}

func (a *App) verifyCoveredByActive(ctx context.Context, inv *Inventory, old Entry, oldHost agent.Host, oldIn agent.Install, oldLin *lineage.Manifest, oldRepID lineage.ReplicaID, active Entry, activeValid, force bool) error {
	if force || !activeValid || active.Location.IsCloud() || oldLin == nil || oldRepID == "" {
		return nil
	}
	modOld, okOld := a.Module(old.Agent)
	modAct, okAct := a.Module(active.Agent)
	if !okOld || !okAct {
		return nil
	}
	rOld, okROld := modOld.(agent.Reader)
	rAct, okRAct := modAct.(agent.Reader)
	if !okROld || !okRAct {
		return nil
	}
	actMachine := inv.Machine(active.Machine)
	if actMachine == nil || actMachine.host == nil || !actMachine.Local {
		return nil // non-local coverage relies on scan-level departure drift status
	}
	actIn, okIn := actMachine.InstallProfile(active.Agent, active.Session.Key.Profile)
	if !okIn {
		return nil
	}
	actHost, err := actMachine.host.For(ctx, modAct.Spec(), actIn, nil)
	if err != nil {
		return nil
	}
	actFS, err := actMachine.host.FS(ctx)
	if err != nil {
		return nil
	}
	oldSeg, err := rOld.Read(ctx, oldHost, oldIn, old.Session, ir.Cursor{})
	if err != nil {
		return fmt.Errorf("diverged-old-copy: cannot read old copy (%v); confirm force deletion to delete it anyway", err)
	}
	actSeg, err := rAct.Read(ctx, actHost, actIn, active.Session, ir.Cursor{})
	if err != nil {
		return fmt.Errorf("unverified-active-copy: cannot read active copy (%v); confirm force deletion anyway", err)
	}
	merged := oldLin.Clone()
	if active.Session.Path != "" {
		if actLin, lerr := lineage.Read(actFS, active.Session.Path, a.Cfg.History.Limits()); lerr == nil && actLin != nil && actLin.Family == merged.Family {
			_ = merged.Merge(actLin)
		}
	}
	oldState, err := merged.Observe(oldRepID, &oldSeg)
	if err != nil {
		return fmt.Errorf("diverged-old-copy: old copy changed since move (%v); confirm force deletion to discard changes", err)
	}
	actRep, _, okB := merged.FindBinding(active.Session.Key, actMachine.host.Facts.Endpoint, actIn.BindingID())
	if !okB {
		actRep, _, okB = merged.FindEndpoint(active.Session.Key, actMachine.host.Facts.Endpoint)
	}
	if !okB {
		return errors.New("unverified-active-copy: active copy is not on this lineage family; confirm force deletion anyway")
	}
	actState, err := merged.Observe(actRep.ID, &actSeg)
	if err != nil {
		return fmt.Errorf("unverified-active-copy: active copy history changed (%v); confirm force deletion anyway", err)
	}
	if !lineage.Subset(merged.Covered(oldState.Heads), merged.Covered(actState.Heads)) {
		return errors.New("diverged-old-copy: this old copy has turns that are not in the active copy; confirm force deletion to discard them")
	}
	return nil
}

func (a *App) markActiveCleaned(ctx context.Context, inv *Inventory, active, old Entry, oldLin *lineage.Manifest, oldReplicaID lineage.ReplicaID) error {
	m := inv.Machine(active.Machine)
	if m == nil || m.host == nil || m.host.IsSnapshot() {
		return errors.New("active machine is unavailable")
	}
	fsys, err := m.host.FS(ctx)
	if err != nil {
		return err
	}
	actLin, err := lineage.Read(fsys, active.Session.Path, a.Cfg.History.Limits())
	if err != nil {
		return err
	}
	if actLin == nil {
		if oldLin == nil {
			return nil
		}
		actLin = oldLin.Clone()
	} else if oldLin != nil && oldLin.Family == actLin.Family {
		if err := actLin.Merge(oldLin); err != nil {
			return err
		}
	}
	if oldReplicaID == "" || !actLin.HasReplica(oldReplicaID) {
		for _, r := range actLin.Replicas {
			if r.Key == old.Session.Key && r.Location == old.Machine {
				oldReplicaID = r.ID
				break
			}
		}
	}
	if oldReplicaID == "" {
		return nil
	}
	actLin.MarkCleaned(oldReplicaID)
	if err := actLin.Validate(); err != nil {
		return err
	}
	return fsys.WriteFile(lineage.PathFor(active.Session.Path), actLin.Encode(), 0o600)
}

func (a *App) markJournalsSourceCleaned(oldKey agent.SessionKey, fromHops map[string]bool) {
	js, err := a.Journals()
	if err != nil {
		return
	}
	for _, j := range js {
		if j.Undone || j.SourceCleaned {
			continue
		}
		switch j.Kind {
		case journal.KindMove, journal.KindContinue, journal.KindPush:
		default:
			continue
		}
		if j.TransferID == "" || !fromHops[j.TransferID] {
			continue
		}
		j.SourceCleaned = true
		j.SourceCleanedKey = oldKey.String()
		_ = j.Save()
	}
}

func hasDependentCodexFork(inv *Inventory, fsys host.FS, old Entry) (string, bool) {
	if inv == nil || fsys == nil {
		return "", false
	}
	sid := string(old.Session.Key.Session)
	for _, e := range inv.Entries {
		if e.Machine != old.Machine || e.Agent != "codex" || e.Session.Key == old.Session.Key {
			continue
		}
		if e.Departure != nil && e.Departure.Status != "forked" {
			continue
		}
		if e.Session.Path == "" {
			continue
		}
		b, err := fsys.ReadFile(e.Session.Path, 64<<10)
		if err != nil {
			continue
		}
		line, _, _ := bytes.Cut(b, []byte("\n"))
		var head struct {
			Type    string `json:"type"`
			Payload struct {
				HistoryBase *struct {
					ThreadID string `json:"thread_id"`
				} `json:"history_base"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &head) == nil && head.Type == "session_meta" && head.Payload.HistoryBase != nil && head.Payload.HistoryBase.ThreadID == sid {
			return nonEmptyStr(e.Session.Title, string(e.Session.Key.Session)), true
		}
	}
	return "", false
}

// checkClosed refuses (agent.ErrLive) while the session or one of its children is open in
// its agent, its desktop app included; one whose state a database agent cannot tell counts
// as open.
func checkClosed(ctx context.Context, mod agent.Module, ch agent.Host, in agent.Install, sid agent.SessionID, children []agent.SessionID) error {
	ld, ok := mod.(agent.LiveDetector)
	if !ok {
		return nil
	}
	checkIDs := []agent.SessionID{sid}
	for _, cid := range children {
		if cid != "" && !slices.Contains(checkIDs, cid) {
			checkIDs = append(checkIDs, cid)
		}
	}
	live, err := ld.Live(ctx, ch, in, checkIDs)
	if err != nil {
		return fmt.Errorf("cannot verify whether %s is open in %s: %w", sid, mod.Spec().Name, err)
	}
	for _, cid := range checkIDs {
		info := live[cid]
		if info.State == agent.Live || (info.State == agent.Unknown && agent.IsVirtual(mod)) {
			where := mod.Spec().Name
			if info.App {
				where += "'s desktop app"
			}
			return fmt.Errorf("%w: this old copy is still open in %s; close it there before deleting", agent.ErrLive, where)
		}
	}
	return nil
}

func findEntryExact(inv *Inventory, machine, key string) (Entry, bool) {
	for _, e := range inv.Entries {
		if e.Machine == machine && e.Session.Key.String() == key {
			return e, true
		}
	}
	return Entry{}, false
}

func fromSlashPath(pa agent.Path, rel string) string {
	parts := strings.Split(path.Clean(rel), "/")
	return pa.Join(parts...)
}

func removeFile(fsys host.FS, p string) (int, error) {
	if p == "" {
		return 0, nil
	}
	err := fsys.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return 1, nil
}

func removeTree(fsys host.FS, pa agent.Path, root string) (int, error) {
	if root == "" {
		return 0, nil
	}
	fi, err := fsys.Stat(root)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if !fi.IsDir() {
		return removeFile(fsys, root)
	}
	entries, err := fsys.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	total := 0
	for _, e := range entries {
		n, rerr := removeTree(fsys, pa, pa.Join(root, e.Name()))
		if rerr != nil {
			return total, rerr
		}
		total += n
	}
	if err := fsys.Remove(root); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return total, err
	}
	return total, nil
}

func pruneEmptySessionDirs(fsys host.FS, pa agent.Path, old Entry, in agent.Install) {
	sid := string(old.Session.Key.Session)
	if sid == "" || sid == "." || sid == ".." || strings.ContainsAny(sid, `/\`) {
		return
	}
	var dirs []string
	if old.Session.Path != "" {
		base := pa.Join(pa.Dir(old.Session.Path), sid)
		dirs = append(dirs,
			pa.Join(base, "subagents"),
			pa.Join(base, "tool-results"),
			base,
		)
	}
	if root := in.Root("home"); root != "" {
		dirs = append(dirs,
			pa.Join(root, "file-history", sid),
			pa.Join(root, "hopsesh", "trees", sid, "notes"),
			pa.Join(root, "hopsesh", "trees", sid),
			pa.Join(root, "hopsesh", "codex", "trees", sid, "notes"),
			pa.Join(root, "hopsesh", "codex", "trees", sid),
		)
	}
	for _, d := range dirs {
		entries, err := fsys.ReadDir(d)
		if err == nil && len(entries) == 0 {
			_ = fsys.Remove(d)
		}
	}
}
