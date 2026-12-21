package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/audit"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Cleaning up the copies a session's moves left behind (hopsesh cleanup). Given the copy the
// user continues (the active copy), it finds every other copy of the same conversation
// family on the machines it reached, in every agent, with the sub-sessions, subagents and
// forks that go with each, and the leftovers of failed pulls of it. Only a copy whose
// branch the active copy's grows from (an earlier copy) is offered; a copy whose branch
// grows from the active one's is newer and never touched. Copies open in their agent or
// its desktop app are refused, even forced. Archiving (the default) is undoable
// (hopsesh undo <journal>); --delete removes them for good. Either way the active copy's
// lineage retires them, so nothing offers to return to a copy that is gone.

// CopyCleanupOptions tune a cleanup.
type CopyCleanupOptions struct {
	// Delete removes the copies for good instead of archiving them.
	Delete bool `json:"delete,omitempty"`
	// Force also takes copies hopsesh cannot prove are covered by the active copy (work after
	// the move, a separate branch, released from their block). Never a copy that is open,
	// nor one newer than the active copy.
	Force bool `json:"force,omitempty"`
	// Now is the clock for a leftover's age (tests); time.Now when nil.
	Now func() time.Time `json:"-"`
}

// Cleanup actions.
const (
	CleanupArchive = "archive"
	CleanupDelete  = "delete"
	CleanupUndo    = "undo" // a failed pull's leftovers: its journal is undone
	CleanupSkip    = "skip"
)

// Relations of a copy to the active copy.
const (
	RelationMovedOut      = "moved-out"      // same branch, moved on from here
	RelationEarlierBranch = "earlier-branch" // the active copy's branch grows from its branch
	RelationSameBranch    = "same-branch"    // same branch, never moved on
	RelationNewer         = "newer"          // its branch grows from the active copy's
	RelationOtherBranch   = "other-branch"   // a separate conversation of the family
	RelationFailedPull    = "failed-pull"    // the leftovers of a pull that did not finish
)

// kindOrder is the order of a plan's items of each kind.
var kindOrder = map[string]int{"copy": 0, "gone": 1, "leftover": 2}

// leftoverAge is how old an unfinished pull's journal must be before cleanup offers it:
// a younger one may still be running.
const leftoverAge = 10 * time.Minute

// CleanupActive is the copy the user continues, which cleanup never touches.
type CleanupActive struct {
	Machine   string   `json:"machine"`
	Agent     agent.ID `json:"agent"`
	AgentName string   `json:"agentName"`
	Key       string   `json:"key"`
	Title     string   `json:"title"`
	Path      string   `json:"path,omitempty"`
	Branch    string   `json:"branch,omitempty"`
	// Gone: its transcript was deleted (in its agent or desktop app); only hopsesh's files
	// are left, so nothing continues the conversation and every other copy needs force.
	Gone bool `json:"gone,omitempty"`
}

// CleanupCopy is one thing cleanup found: a superseded copy (Kind "copy") or a failed pull's
// leftovers (Kind "leftover"), and what it does with it.
type CleanupCopy struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"`
	Machine      string    `json:"machine,omitempty"`
	Agent        agent.ID  `json:"agent,omitempty"`
	AgentName    string    `json:"agentName,omitempty"`
	Key          string    `json:"key,omitempty"`
	Title        string    `json:"title,omitempty"`
	Path         string    `json:"path,omitempty"`
	Branch       string    `json:"branch,omitempty"`
	LastActivity time.Time `json:"lastActivity,omitzero"`
	Relation     string    `json:"relation"`
	// Children are the sub-sessions, subagents and forks that go with the copy.
	Children []string `json:"children,omitempty"`
	Files    int      `json:"files,omitempty"`
	Action   string   `json:"action"`
	Reason   string   `json:"reason,omitempty"`
	// NeedsForce: skipped unless --force (Reason says why).
	NeedsForce bool `json:"needsForce,omitempty"`
	Live       bool `json:"live,omitempty"`
	// Journal is a leftover's journal (undone to remove what the pull wrote).
	Journal string `json:"journal,omitempty"`

	entry Entry
	gone  *goneCopy // Kind "gone": the files left of a copy whose transcript was deleted
}

// CopyCleanupPlan is what cleanup would do. Nothing is changed by making it.
type CopyCleanupPlan struct {
	Family string        `json:"family"`
	Active CleanupActive `json:"active"`
	Mode   string        `json:"mode"` // CleanupArchive | CleanupDelete
	Items  []CleanupCopy `json:"items"`
	// PendingReceipts are journals whose lineage acknowledgements beside these copies are
	// still pending: hopsesh lineage retry <id> first.
	PendingReceipts []string `json:"pendingReceipts,omitempty"`
	// Unreached are machines the scan did not reach: copies there are not listed.
	Unreached []string `json:"unreached,omitempty"`
	Notes     []string `json:"notes,omitempty"`
}

// Actionable is how many items the plan would act on.
func (p *CopyCleanupPlan) Actionable() int {
	n := 0
	for _, it := range p.Items {
		if it.Action != CleanupSkip {
			n++
		}
	}
	return n
}

// CleanupFailure is an item cleanup could not finish.
type CleanupFailure struct {
	CleanupCopy
	Error string `json:"error"`
}

// CopyCleanupResult is what cleanup did.
type CopyCleanupResult struct {
	// Journal records the archive (hopsesh undo <journal> brings the copies back) or the
	// deletion (undo then restores only the active copy's lineage).
	Journal  string           `json:"journal,omitempty"`
	Mode     string           `json:"mode"`
	Done     []CleanupCopy    `json:"done"`
	Failed   []CleanupFailure `json:"failed,omitempty"`
	Warnings []string         `json:"warnings,omitempty"`
}

// ResolveActiveCopy is the copy the user continues, starting from the one named: a copy
// that moved on is followed to where it went.
func ResolveActiveCopy(inv *Inventory, named Entry) (Entry, error) {
	e := named
	seen := map[string]bool{}
	for e.Departure != nil && e.Departure.Status != "forked" {
		id := EntryIdentity(e.Machine, e.Session.Key.String())
		if seen[id] {
			break
		}
		seen[id] = true
		next, ok := findEntryExact(inv, e.Departure.Machine, e.Departure.Key)
		if !ok {
			where := nonEmptyStr(e.Departure.Cloud, e.Departure.Machine)
			return Entry{}, fmt.Errorf("%s moved on to %s on %s, which this scan did not find; name the copy you continue", e.Session.Key, e.Departure.Key, where)
		}
		e = next
	}
	if e.Location.IsCloud() {
		return Entry{}, errors.New("the copy you continue is in a cloud; name a copy on a machine")
	}
	return e, nil
}

// ClassifyCopy says how a copy on branch cand relates to the active copy on branch active
// in graph, and whether that alone lets cleanup take it (ok) or needs force.
func ClassifyCopy(graph *lineage.Manifest, active, cand string, departed bool) (relation string, ok, forceable bool) {
	switch {
	case cand == "" || active == "":
		return RelationOtherBranch, false, true
	case cand == active && departed:
		return RelationMovedOut, true, true
	case cand == active:
		return RelationSameBranch, false, true
	case graph.Descends(active, cand):
		return RelationEarlierBranch, true, true
	case graph.Descends(cand, active):
		return RelationNewer, false, false
	}
	return RelationOtherBranch, false, true
}

// MovedOnTo reports whether the copy (replica) from moved on to the copy to, directly or
// through other copies, by the hops graph records (undone ones left out).
func MovedOnTo(graph *lineage.Manifest, from, to lineage.ReplicaID) bool {
	if graph == nil || from == "" || to == "" || from == to {
		return false
	}
	next := map[lineage.ReplicaID][]lineage.ReplicaID{}
	for _, h := range graph.ActiveHops() {
		next[h.From] = append(next[h.From], h.To)
	}
	seen := map[lineage.ReplicaID]bool{from: true}
	queue := []lineage.ReplicaID{from}
	for len(queue) > 0 {
		r := queue[0]
		queue = queue[1:]
		for _, n := range next[r] {
			if n == to {
				return true
			}
			if !seen[n] {
				seen[n] = true
				queue = append(queue, n)
			}
		}
	}
	return false
}

// MovedOn reports whether the copy rep moved on since it last arrived: its latest outgoing
// hop is later than its latest incoming one (a copy a round trip came back to has not).
func MovedOn(graph *lineage.Manifest, rep lineage.ReplicaID) bool {
	if graph == nil || rep == "" {
		return false
	}
	var in, out time.Time
	for _, h := range graph.ActiveHops() {
		if h.To == rep && h.Time.After(in) {
			in = h.Time
		}
		if h.From == rep && h.Time.After(out) {
			out = h.Time
		}
	}
	return !out.IsZero() && out.After(in)
}

// PlanCopyCleanup finds what cleaning up after the copy the user continues would do. named is
// the copy the user named (one that moved on is followed to where it went).
func (a *App) PlanCopyCleanup(ctx context.Context, inv *Inventory, named Entry, o CopyCleanupOptions) (*CopyCleanupPlan, error) {
	if inv == nil {
		return nil, errors.New("no inventory available; refresh first")
	}
	if named.Location.IsCloud() {
		return nil, errors.New("cloud sessions are cleaned up in their cloud; name a copy on a machine")
	}
	active, err := ResolveActiveCopy(inv, named)
	if err != nil {
		// The copy it moved on to may have been deleted, leaving only its lineage.
		if g, ok := a.goneDestination(ctx, inv, named); ok {
			return a.planCleanup(ctx, inv, named, g.entry(), &g, o)
		}
		return nil, err
	}
	return a.planCleanup(ctx, inv, named, active, nil, o)
}

// planCleanup plans the cleanup after active. gone is set when active is a copy whose
// transcript was deleted (active is then made from its lineage).
func (a *App) planCleanup(ctx context.Context, inv *Inventory, named, active Entry, gone *goneCopy, o CopyCleanupOptions) (*CopyCleanupPlan, error) {
	rels := inv.Relationships()
	activeID := EntryIdentity(active.Machine, active.Session.Key.String())
	ar := rels[activeID]
	if gone != nil {
		ar = Relationship{Family: gone.lin.Family, Branch: gone.item("").Branch}
	}
	if active.Lineage == nil || ar.Family == "" || active.LineageError != "" {
		return nil, fmt.Errorf("%s has no verified lineage, so hopsesh cannot tell which sessions are copies of it", active.Session.Key)
	}
	mode := CleanupArchive
	if o.Delete {
		mode = CleanupDelete
	}
	activeBranch := nonEmptyStr(ar.Branch, active.Lineage.Branch)
	plan := &CopyCleanupPlan{Family: ar.Family, Mode: mode, Active: CleanupActive{
		Machine: active.Machine, Agent: active.Agent, AgentName: active.AgentName, Key: active.Session.Key.String(),
		Title: active.Session.Title, Path: active.Session.Path, Branch: activeBranch, Gone: gone != nil,
	}}
	if named.Machine != active.Machine || named.Session.Key != active.Session.Key {
		plan.Notes = append(plan.Notes, fmt.Sprintf("%s moved on; the copy you continue is %s on %s.", named.Session.Key, active.Session.Key, active.Machine))
	}
	if gone != nil {
		plan.Notes = append(plan.Notes, fmt.Sprintf("%s's transcript was deleted; only hopsesh's lineage files are left, so nothing continues this conversation. Its other copies are taken only with --force.", active.Session.Key))
	}
	for _, m := range inv.Machines {
		if m != nil && m.host == nil && !m.Local {
			plan.Unreached = append(plan.Unreached, m.Name)
		}
	}
	keys := map[agent.SessionKey]bool{active.Session.Key: true}
	sidecars := map[string]bool{}
	if active.Session.Path != "" {
		sidecars[lineage.PathFor(active.Session.Path)] = true
	}
	for _, e := range inv.Entries {
		id := EntryIdentity(e.Machine, e.Session.Key.String())
		branch := rels[id].Branch
		if id == activeID {
			continue
		}
		if rels[id].Family != ar.Family {
			// A copy whose only record was the deleted one's lineage (an Antigravity
			// original keeps none of its own) is named there.
			r, ok := lineage.Replica{}, false
			if gone != nil && rels[id].Family == "" {
				r, ok = a.replicaOf(inv, gone.lin, e)
			}
			if !ok {
				continue
			}
			branch = r.Line
		}
		item := CleanupCopy{
			ID: e.Machine + ":" + e.Session.Key.String(), Kind: "copy", Machine: e.Machine, Agent: e.Agent, AgentName: e.AgentName,
			Key: e.Session.Key.String(), Title: e.Session.Title, Path: e.Session.Path, Branch: branch,
			LastActivity: e.Session.LastActivity, Action: mode, entry: e,
		}
		keys[e.Session.Key] = true
		if e.Session.Path != "" {
			sidecars[lineage.PathFor(e.Session.Path)] = true
		}
		a.classifyCleanup(ctx, inv, active, activeBranch, &item, gone != nil, o)
		if item.Relation == RelationNewer {
			plan.Notes = append(plan.Notes, fmt.Sprintf("%s on %s is newer than the copy you named (its branch grows from it); to keep it instead: hopsesh cleanup %s:%s", e.Session.Key, e.Machine, e.Machine, e.Session.Key))
		}
		plan.Items = append(plan.Items, item)
	}
	for _, g := range a.goneCopies(ctx, inv) {
		if g.lin.Family != ar.Family || (g.machine == active.Machine && g.key == active.Session.Key) {
			continue
		}
		keys[g.key] = true
		plan.Items = append(plan.Items, g.item(mode))
	}
	plan.Items = append(plan.Items, a.leftoverItems(inv, active, ar.Family, keys, o)...)
	if gone != nil {
		// The deleted copy's own files go last, and only with every copy they name: they
		// are what lets hopsesh cleanup find the others by its id.
		it := gone.item(mode)
		for _, other := range plan.Items {
			// A newer copy continues the conversation without these files.
			if other.Kind == "copy" && other.Action == CleanupSkip && other.Relation != RelationNewer {
				it.Action, it.Reason, it.NeedsForce = CleanupSkip, "kept while copies it names are left, so hopsesh cleanup "+string(gone.key.Session)+" still finds them", false
				break
			}
		}
		plan.Items = append(plan.Items, it)
	}
	pending := map[string]string{} // sidecar → the journal whose receipt for it is pending
	if js, err := a.Journals(); err == nil {
		for _, j := range js {
			if j.Undone || !j.PendingReceipts() {
				continue
			}
			named := false
			for _, r := range j.Receipts {
				if !r.Applied && sidecars[r.Path] {
					if _, ok := pending[r.Path]; !ok {
						pending[r.Path] = j.ID
					}
					if !named {
						plan.PendingReceipts = append(plan.PendingReceipts, j.ID)
						named = true
					}
				}
			}
		}
	}
	for i := range plan.Items {
		it := &plan.Items[i]
		if it.Kind != "copy" || it.Action == CleanupSkip || it.Path == "" {
			continue
		}
		if id, ok := pending[lineage.PathFor(it.Path)]; ok {
			// A retry after the copy is gone would write its lineage beside nothing.
			it.Reason = "its lineage acknowledgement is still pending: run hopsesh lineage retry " + id + " first"
			if !o.Force {
				it.Action, it.NeedsForce = CleanupSkip, true
			}
		}
	}
	if len(plan.PendingReceipts) > 0 {
		plan.Notes = append(plan.Notes, "Some copies have not recorded where they went yet; run hopsesh lineage retry "+strings.Join(plan.PendingReceipts, ", ")+" first, then plan again.")
	}
	sort.SliceStable(plan.Items, func(i, j int) bool {
		x, y := plan.Items[i], plan.Items[j]
		if (x.Action == CleanupSkip) != (y.Action == CleanupSkip) {
			return x.Action != CleanupSkip
		}
		if x.Kind != y.Kind {
			return kindOrder[x.Kind] < kindOrder[y.Kind]
		}
		return x.LastActivity.Before(y.LastActivity)
	})
	return plan, nil
}

// classifyCleanup decides what cleanup does with one copy of the family.
func (a *App) classifyCleanup(ctx context.Context, inv *Inventory, active Entry, activeBranch string, it *CleanupCopy, activeGone bool, o CopyCleanupOptions) {
	e := it.entry
	skip := func(reason string, forceable bool) {
		if it.Action == CleanupSkip {
			return
		}
		it.Reason = reason
		if forceable && o.Force {
			return
		}
		it.NeedsForce = forceable
		it.Action = CleanupSkip
	}
	never := func(reason string) {
		it.Action, it.Reason, it.NeedsForce = CleanupSkip, reason, false
	}
	if e.Location.IsCloud() {
		never("a cloud copy; archive it in its cloud")
		return
	}
	graph := active.Lineage.Clone()
	if e.Lineage != nil && e.Lineage.Family == graph.Family {
		_ = graph.Merge(e.Lineage)
	}
	branch := it.Branch
	if branch == "" && e.Lineage != nil {
		branch, it.Branch = e.Lineage.Branch, e.Lineage.Branch
	}
	departed := e.Departure != nil && e.Departure.Status != "forked"
	var activeRep, candRep lineage.ReplicaID
	if am := inv.Machine(active.Machine); am != nil && am.host != nil {
		in, _ := am.InstallProfile(active.Agent, active.Session.Key.Profile)
		activeRep = copyReplica(graph, active, am.host.Facts.Endpoint, in.BindingID())
	}
	if cm := inv.Machine(e.Machine); cm != nil && cm.host != nil {
		in, _ := cm.InstallProfile(e.Agent, e.Session.Key.Profile)
		lin := e.Lineage
		if lin == nil {
			lin = graph
		}
		candRep = copyReplica(lin, e, cm.host.Facts.Endpoint, in.BindingID())
	}
	if MovedOn(graph, activeRep) && MovedOnTo(graph, activeRep, candRep) {
		// The copy you named moved on to this one: it is newer, whatever its listing says
		// (an acknowledgement still pending, say).
		it.Relation = RelationNewer
		never("newer than the copy you named: that copy moved on to it")
		return
	}
	if MovedOnTo(graph, candRep, activeRep) {
		departed = true
	}
	relation, ok, forceable := ClassifyCopy(graph, activeBranch, branch, departed)
	it.Relation = relation
	if !ok {
		reason := map[string]string{
			RelationNewer:       "newer than the copy you continue: its branch grows from it",
			RelationSameBranch:  "on the same branch and never moved on; it may be a copy you still use",
			RelationOtherBranch: "a separate conversation on another branch",
		}[relation]
		if !forceable {
			never(reason)
			return
		}
		skip(reason, true)
	}
	if e.Live.State == agent.Live {
		it.Live = true
		where := e.AgentName
		if e.Live.App {
			where += "'s desktop app"
		}
		never("open in " + where + "; close it there first")
		return
	}
	m := inv.Machine(e.Machine)
	if m == nil || m.host == nil {
		never(e.Machine + " was not reached")
		return
	}
	mod, ok := a.Module(e.Agent)
	if !ok {
		never(a.agentName(e.Agent) + " is turned off")
		return
	}
	if (mod.Spec().ID == "antigravity" || mod.Spec().ID == "grok") && !m.Local && !m.host.IsSnapshot() {
		never(fmt.Sprintf("a %s conversation is cleaned up only on its machine: run hopsesh cleanup on %s", mod.Spec().Name, e.Machine))
		return
	}
	if e.Departure != nil && e.Departure.SourceChanged {
		skip("has work after it moved on that the copy you continue does not have", true)
	}
	if e.Departure != nil && a.Released(e.Session.Key, e.Departure.Operation) {
		skip("unblocked to continue working after it moved on", true)
	}
	t, err := a.cleanupTargets(ctx, inv, e)
	if err != nil {
		never(err.Error())
		return
	}
	it.Children, it.Files = t.childNames(), len(t.paths)
	for _, c := range t.children {
		if active.Agent == e.Agent && active.Machine == e.Machine && c == active.Session.Key.Session {
			never("the copy you continue is one of its sub-sessions")
			return
		}
	}
	if activeGone {
		skip("the copy it moved to was deleted, so nothing has its conversation if this goes too", true)
	}
	if it.Action != CleanupSkip && !o.Force && !activeGone {
		if err := a.verifyCoveredByActive(ctx, inv, e, t.ch, t.in, t.lin, t.replica, active, true, false); err != nil {
			skip(coverageReason(err), true)
		}
	}
}

// coverageReason is verifyCoveredByActive's refusal in cleanup's words: without its code
// and its advice for the delete-old-copy dialog.
func coverageReason(err error) string {
	msg := err.Error()
	if code, rest, ok := strings.Cut(msg, ": "); ok && !strings.Contains(code, " ") {
		msg = rest
	}
	if i := strings.Index(msg, "; confirm force"); i >= 0 {
		msg = msg[:i]
	}
	return msg
}

// leftoverItems are the failed pulls of the family: journals of a move, continuation or push
// that never finished (never sealed, their transfer not complete) and are old enough not to
// be running. Undoing one removes what it wrote. One that touched the active copy is never
// offered.
func (a *App) leftoverItems(inv *Inventory, active Entry, family string, keys map[agent.SessionKey]bool, o CopyCleanupOptions) []CleanupCopy {
	js, err := a.Journals()
	if err != nil {
		return nil
	}
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	live := map[agent.SessionKey]bool{}
	for _, e := range inv.Entries {
		if e.Live.State == agent.Live {
			live[e.Session.Key] = true
		}
	}
	var out []CleanupCopy
	for _, j := range js {
		if j.Undone || len(j.After) > 0 || j.TransferID == "" || j.PartOf != "" {
			continue
		}
		switch j.Kind {
		case journal.KindMove, journal.KindContinue, journal.KindPush:
		default:
			continue
		}
		op, err := move.ReadOperationSummary(a.StateDir, j.TransferID)
		if err != nil || op.Phase == "complete" || (op.Family != family && !keys[op.Key]) {
			continue
		}
		it := CleanupCopy{ID: "journal:" + j.ID, Kind: "leftover", Journal: j.ID, Title: j.Title, Key: op.Key.String(),
			Agent: op.Key.Agent, Relation: RelationFailedPull, Action: CleanupUndo, LastActivity: j.Time}
		for _, e := range j.Entries {
			if e.Op == journal.OpCreate || e.Op == journal.OpReplace || e.Op == journal.OpRename || e.Op == journal.OpAppend {
				it.Files++
			}
		}
		it.Reason = fmt.Sprintf("a pull that did not finish (%s); undoing its journal removes what it wrote", op.Phase)
		touchesActive := false
		for _, k := range j.Keys {
			if k == active.Session.Key {
				touchesActive = true
			}
			if live[k] {
				it.Action, it.Live, it.Reason = CleanupSkip, true, "a session it wrote is open; close it first"
			}
		}
		for _, e := range j.Entries {
			if active.Session.Path != "" && (e.Path == active.Session.Path || e.Path == lineage.PathFor(active.Session.Path)) {
				touchesActive = true
			}
		}
		switch {
		case touchesActive:
			it.Action, it.Reason = CleanupSkip, "it wrote the copy you continue"
		case now().Sub(j.Time) < leftoverAge:
			it.Action, it.Reason = CleanupSkip, "started less than 10 minutes ago; it may still be running"
		}
		out = append(out, it)
	}
	return out
}

// copyTargets is what cleaning up one copy acts on.
type copyTargets struct {
	mod      agent.Module
	m        *Machine
	in       agent.Install
	ch       agent.Host
	fsys     host.FS
	store    agent.SessionStore // the agent keeps it in a database
	children []agent.SessionID  // its sub-sessions (a database agent's, removed with it)
	childRel []string           // a file agent's child files (subagents, sub-rollouts)
	paths    []string           // files and folders to archive or delete
	lin      *lineage.Manifest
	replica  lineage.ReplicaID
}

func (t copyTargets) childNames() []string {
	var out []string
	for _, c := range t.children {
		out = append(out, string(c))
	}
	return append(out, t.childRel...)
}

// cleanupTargets lists what cleaning up e acts on, read-only.
func (a *App) cleanupTargets(ctx context.Context, inv *Inventory, e Entry) (copyTargets, error) {
	mod, m, in, err := a.moduleOn(inv, e)
	if err != nil {
		return copyTargets{}, err
	}
	t := copyTargets{mod: mod, m: m, in: in}
	if t.ch, err = m.host.For(ctx, mod.Spec(), in, nil); err != nil {
		return t, err
	}
	if t.fsys, err = m.host.FS(ctx); err != nil {
		return t, err
	}
	pa := m.host.Path()
	sid := e.Session.Key.Session
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			t.paths = append(t.paths, p)
		}
	}
	if st, ok := mod.(agent.SessionStore); ok {
		t.store = st
	}
	if sc, ok := mod.(agent.SessionCleaner); ok {
		children, paths, err := sc.CleanupTargets(ctx, t.ch, in, sid)
		if err != nil && !errors.Is(err, agent.ErrNotFound) {
			return t, err
		}
		t.children = children
		for _, p := range paths {
			add(p)
		}
	} else if t.store == nil {
		bundle, err := mod.Bundle(ctx, t.ch, in, e.Session)
		if err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, agent.ErrNotFound) {
			return t, err
		}
		for _, bf := range bundle.Files {
			// Never a parent's rollout a Codex fork reads from.
			if e.Agent == "codex" && bf.Role != agent.RoleMain && bf.Rewrite == agent.RewriteNone && strings.HasPrefix(bf.Rel, "sessions/") && !strings.Contains(bf.Rel, string(sid)) {
				continue
			}
			if bf.Virtual {
				continue
			}
			root := in.Root(bf.Root)
			if root == "" {
				continue
			}
			full := pa.Join(root, fromSlashPath(pa, bf.Rel))
			add(full)
			if bf.Role != agent.RoleMain && strings.HasSuffix(bf.Rel, ".jsonl") {
				t.childRel = append(t.childRel, bf.Rel)
				add(lineage.PathFor(full))
				add(lineage.TreePathFor(full))
			}
		}
	}
	if e.Session.Path != "" {
		add(lineage.PathFor(e.Session.Path))
		add(lineage.TreePathFor(e.Session.Path))
	}
	// Only what is there.
	t.paths = slices.DeleteFunc(t.paths, func(p string) bool { _, err := t.fsys.Stat(p); return err != nil })
	for _, p := range t.paths {
		if err := cleanupPathAllowed(p, in, m.Local); err != nil {
			return t, err
		}
	}
	t.lin = e.Lineage
	if e.Session.Path != "" {
		if disk, err := lineage.Read(t.fsys, e.Session.Path, a.Cfg.History.Limits()); err == nil && disk != nil {
			t.lin = disk
		}
	}
	t.replica = copyReplica(t.lin, e, m.host.Facts.Endpoint, in.BindingID())
	return t, nil
}

// copyReplica is e's replica in its own lineage: the one on its current branch first.
func copyReplica(lin *lineage.Manifest, e Entry, endpoint, binding string) lineage.ReplicaID {
	if lin == nil {
		return ""
	}
	for _, r := range lin.Replicas {
		if r.Key == e.Session.Key && r.Endpoint == endpoint && r.Line == lin.Branch && (binding == "" || r.Binding == binding) {
			return r.ID
		}
	}
	if _, id, ok := lin.FindBinding(e.Session.Key, endpoint, binding); ok {
		return id
	}
	if _, id, ok := lin.FindEndpoint(e.Session.Key, endpoint); ok {
		return id
	}
	if _, id, ok := lin.Find(e.Session.Key, e.Machine); ok {
		return id
	}
	return ""
}

// cleanupPathAllowed refuses a path cleanup must never touch: one outside the agent's own
// folders (or a folder itself), under a device mount (Xcode's CoreDevice/DeviceFS shows
// live iPhone and simulator data), or, on this machine, on another volume than the agent's
// folder (a mount point inside it).
func cleanupPathAllowed(p string, in agent.Install, local bool) error {
	norm := func(s string) string { return strings.TrimRight(strings.ReplaceAll(s, `\`, "/"), "/") }
	np := norm(p)
	low := strings.ToLower(np) + "/"
	if strings.Contains(low, "/coredevice/") || strings.Contains(low, "/devicefs/") || strings.Contains(low, "/devicefs-") {
		return fmt.Errorf("%s is under a device mount; hopsesh never touches it", p)
	}
	root := ""
	for _, r := range in.Roots {
		if r != "" && strings.HasPrefix(np, norm(r)+"/") {
			root = r
			break
		}
	}
	if root == "" {
		return fmt.Errorf("%s is outside %s's folders; hopsesh leaves it alone", p, in.Agent)
	}
	if local {
		if same, known := sameDevice(p, root); known && !same {
			return fmt.Errorf("%s is on another mounted volume than %s; hopsesh leaves it alone", p, root)
		}
	}
	return nil
}

// CleanupCopies carries out a plan: the copies are archived (or deleted) in one journal, the
// active copy's lineage retires them, and failed pulls' journals are undone. Each copy is
// checked again first: one open now, or the active copy itself, is refused.
func (a *App) CleanupCopies(ctx context.Context, inv *Inventory, plan *CopyCleanupPlan, o CopyCleanupOptions) (*CopyCleanupResult, error) {
	if plan == nil {
		return nil, errors.New("nothing planned")
	}
	active, ok := findEntryExact(inv, plan.Active.Machine, plan.Active.Key)
	if plan.Active.Gone {
		if ok {
			return nil, fmt.Errorf("%s on %s has a transcript again; plan again", plan.Active.Key, plan.Active.Machine)
		}
		active = Entry{Machine: plan.Active.Machine, Agent: plan.Active.Agent, AgentName: plan.Active.AgentName}
		active.Session.Key, _ = agent.ParseKey(plan.Active.Key)
	} else if !ok {
		return nil, fmt.Errorf("the copy you continue (%s on %s) was not found; plan again", plan.Active.Key, plan.Active.Machine)
	}
	res := &CopyCleanupResult{Mode: plan.Mode}
	var j *journal.Journal
	type retired struct {
		lin     *lineage.Manifest
		replica lineage.ReplicaID
		key     agent.SessionKey
		machine string
	}
	var gone []retired
	for _, it := range plan.Items {
		if (it.Kind != "copy" && it.Kind != "gone") || it.Action == CleanupSkip {
			continue
		}
		fail := func(err error) { res.Failed = append(res.Failed, CleanupFailure{CleanupCopy: it, Error: err.Error()}) }
		if it.Kind == "gone" {
			if it.gone == nil {
				fail(errors.New("planned elsewhere; plan again"))
				continue
			}
			if _, still := findEntryExact(inv, it.Machine, it.Key); still {
				fail(errors.New("its transcript is back; plan again"))
				continue
			}
			if j == nil {
				var err error
				if j, err = journal.New(a.StateDir, journal.KindCleanupCopies, cleanupTitle(plan, active)); err != nil {
					return res, err
				}
				res.Journal = j.ID
			}
			if err := a.cleanupGone(ctx, inv, j, it.gone, plan.Mode == CleanupDelete); err != nil {
				fail(err)
				continue
			}
			res.Done = append(res.Done, it)
			gone = append(gone, retired{lin: it.gone.lin, replica: it.gone.replica, key: it.gone.key, machine: it.Machine})
			continue
		}
		e, ok := findEntryExact(inv, it.Machine, it.Key)
		switch {
		case !ok:
			fail(errors.New("no longer found; plan again"))
			continue
		case (e.Machine == active.Machine && e.Session.Key == active.Session.Key) || (e.Session.Path != "" && e.Machine == active.Machine && e.Session.Path == active.Session.Path):
			fail(errors.New("this is the copy you continue; cleanup never touches it"))
			continue
		}
		if j == nil {
			var err error
			if j, err = journal.New(a.StateDir, journal.KindCleanupCopies, cleanupTitle(plan, active)); err != nil {
				return res, err
			}
			res.Journal = j.ID
		}
		t, err := a.cleanupOne(ctx, inv, j, e, plan.Mode == CleanupDelete)
		if err != nil {
			fail(err)
			continue
		}
		res.Done = append(res.Done, it)
		gone = append(gone, retired{lin: t.lin, replica: t.replica, key: e.Session.Key, machine: e.Machine})
		if t.m.Local {
			_ = a.RestoreBlock(e.Session.Key)
			for _, c := range t.children {
				_ = a.RestoreBlock(agent.SessionKey{Agent: e.Session.Key.Agent, Profile: e.Session.Key.Profile, Session: c})
			}
			_ = os.Remove(a.movementCachePath(e.Session.Key))
			if plan.Mode == CleanupDelete {
				from := map[string]bool{}
				if e.Departure != nil && e.Departure.Operation != "" {
					from[e.Departure.Operation] = true
				}
				if t.lin != nil {
					for _, h := range t.lin.ActiveHops() {
						if h.From == t.replica {
							from[h.ID] = true
						}
					}
				}
				a.markJournalsSourceCleaned(e.Session.Key, from)
			}
		}
	}
	if j != nil && len(gone) > 0 && active.Session.Path != "" {
		if err := a.retireOnActive(ctx, inv, j, active, func(m *lineage.Manifest) {
			for _, g := range gone {
				if g.lin != nil && g.lin.Family == m.Family {
					_ = m.Merge(g.lin)
				}
				id := g.replica
				if id == "" || !m.HasReplica(id) {
					for _, r := range m.Replicas {
						if r.Key == g.key && r.Location == g.machine {
							id = r.ID
						}
					}
				}
				if id != "" {
					m.MarkCleaned(id)
				}
			}
		}); err != nil {
			res.Warnings = append(res.Warnings, "could not record the cleanup in the active copy's lineage: "+err.Error())
		}
	}
	if j != nil {
		if err := j.SealWith(ctx, journal.Reach{FS: a.journalFS(ctx, inv)}); err != nil {
			res.Warnings = append(res.Warnings, err.Error())
		}
	}
	a.movementMemo.invalidate(plan.Family)
	for _, it := range plan.Items {
		if it.Kind != "leftover" || it.Action != CleanupUndo {
			continue
		}
		if _, err := a.Undo(ctx, it.Journal, false); err != nil {
			res.Failed = append(res.Failed, CleanupFailure{CleanupCopy: it, Error: err.Error()})
			continue
		}
		res.Done = append(res.Done, it)
	}
	var keys []string
	for _, d := range res.Done {
		keys = append(keys, d.ID)
	}
	a.Audit.Write(audit.Entry{Action: "cleanup-copies", Host: active.Machine, Session: active.Session.Key.String(), Detail: map[string]any{
		"mode": plan.Mode, "journal": res.Journal, "done": keys, "failed": len(res.Failed), "force": o.Force,
	}})
	return res, nil
}

// cleanupTitle is a cleanup journal's title.
func cleanupTitle(plan *CopyCleanupPlan, active Entry) string {
	name := nonEmptyStr(active.Session.Title, active.Session.Key.String())
	if plan.Mode == CleanupDelete {
		return "Delete the copies of " + name
	}
	return "Clean up the copies of " + name
}

// journalFS reaches the machines of inv for a journal's seal.
func (a *App) journalFS(ctx context.Context, inv *Inventory) func(string) (host.FS, error) {
	return func(name string) (host.FS, error) {
		if name == LocalName() {
			return host.LocalFS(), nil
		}
		m := inv.Machine(name)
		if m == nil || m.host == nil {
			return nil, fmt.Errorf("%s is not reached", name)
		}
		return m.host.FS(ctx)
	}
}

// cleanupOne archives (or deletes) one copy with its children, after checking again that
// it is closed.
func (a *App) cleanupOne(ctx context.Context, inv *Inventory, j *journal.Journal, e Entry, del bool) (copyTargets, error) {
	t, err := a.cleanupTargets(ctx, inv, e)
	if err != nil {
		return t, err
	}
	sid := e.Session.Key.Session
	if err := checkClosed(ctx, t.mod, t.ch, t.in, sid, t.children); err != nil {
		return t, err
	}
	j.AddKey(e.Session.Key)
	if t.store != nil {
		if del {
			stamp, has, err := move.StampNow(ctx, t.mod, t.ch, t.in, e.Session.Key)
			if err != nil && !errors.Is(err, agent.ErrNotFound) {
				return t, err
			}
			if has && stamp != "" {
				if err := t.store.Delete(ctx, t.ch, t.in, sid, stamp); err != nil && !errors.Is(err, agent.ErrNotFound) {
					return t, err
				}
			}
		} else {
			// The backup is written through the journal, so undo can import it again.
			jh, err := t.m.host.For(ctx, t.mod.Spec(), t.in, j)
			if err != nil {
				return t, err
			}
			backup, stamp, err := t.store.Backup(ctx, jh, t.in, sid)
			switch {
			case errors.Is(err, agent.ErrNotFound):
			case err != nil:
				return t, fmt.Errorf("backing up the %s session %s: %w", t.mod.Spec().Name, sid, err)
			default:
				if err := j.DeletedSession(e.Machine, e.Session.Key, backup, stamp); err != nil {
					return t, err
				}
				if err := t.store.Delete(ctx, jh, t.in, sid, stamp); err != nil {
					if errors.Is(err, agent.ErrDiverged) {
						_ = j.ForgetSession(e.Machine, e.Session.Key, false)
					}
					return t, fmt.Errorf("archiving the %s session %s: %w", t.mod.Spec().Name, sid, err)
				}
			}
		}
	}
	pa := t.m.host.Path()
	for _, p := range t.paths {
		if del {
			if _, err := removeTree(t.fsys, pa, p); err != nil {
				return t, fmt.Errorf("removing %s: %w", p, err)
			}
			continue
		}
		if _, err := j.Archive(t.fsys, e.Machine, p, t.m.Local); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return t, fmt.Errorf("archiving %s: %w", p, err)
		}
	}
	if del && t.store == nil {
		pruneEmptySessionDirs(t.fsys, pa, e, t.in)
	}
	return t, nil
}

// retireOnActive rewrites the active copy's lineage through the journal (undo restores it).
func (a *App) retireOnActive(ctx context.Context, inv *Inventory, j *journal.Journal, active Entry, change func(*lineage.Manifest)) error {
	m := inv.Machine(active.Machine)
	if m == nil || m.host == nil || m.host.IsSnapshot() {
		return errors.New("the active copy's machine is not reached")
	}
	fsys, err := m.host.FS(ctx)
	if err != nil {
		return err
	}
	lin, err := lineage.Read(fsys, active.Session.Path, a.Cfg.History.Limits())
	if err != nil {
		return err
	}
	if lin == nil {
		return nil
	}
	change(lin)
	if err := lin.Validate(); err != nil {
		return err
	}
	return j.WriteFile(fsys, active.Machine, lineage.PathFor(active.Session.Path), lin.Encode(), 0o600)
}
