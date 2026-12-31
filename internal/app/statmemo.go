package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// Refreshing an unchanged machine must cost almost nothing: the memos here key what a
// scan derives from a file (a parsed sidecar, a verified native fork) by the file's size
// and modification time, and return the earlier result without opening it. Manifests
// they return are shared between scans and are never modified in place (every writer
// clones first).

// contentReads counts reads of native transcripts and sidecars made by scans; a rescan
// of unchanged files must not add to it (tests hold it to that).
var contentReads atomic.Int64

// transcriptReads counts the native transcripts movement observation read.
var transcriptReads atomic.Int64

// scans counts discovery scans started in this process.
var scans atomic.Int64

// Counters is the work scans did in this process, for resource budgets in tests and
// the idle benchmark: they count work instead of timing it, so they do not flake.
type Counters struct {
	Scans           int64 `json:"scans"`
	ContentReads    int64 `json:"contentReads"`    // transcripts and sidecars opened
	TranscriptReads int64 `json:"transcriptReads"` // native transcripts read for movement
}

func ResourceCounters() Counters {
	return Counters{Scans: scans.Load(), ContentReads: contentReads.Load(), TranscriptReads: transcriptReads.Load()}
}

// statKey names one file's observed version, or, for a session kept in a database, its
// stamp (Stamp; its anchor file says nothing).
type statKey struct {
	Size     int64
	Modified time.Time
	Missing  bool
	Stamp    string `json:",omitempty"`
}

func statOf(fsys agent.FS, path string) (statKey, error) {
	info, err := fsys.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return statKey{Missing: true}, nil
	}
	if err != nil {
		return statKey{}, err
	}
	return statKey{Size: info.Size(), Modified: info.ModTime()}, nil
}

// boundedMemo is a small process-wide cache, cleared when full. Its keys name what was
// read (a copy, a family), never its version, which the value holds: a session someone
// works in changes every few seconds, and a key per version kept every one of them, for
// gigabytes in a process that runs for days.
type boundedMemo[V any] struct {
	mu    sync.Mutex
	limit int
	items map[string]V
}

func (m *boundedMemo[V]) get(key string) (V, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.items[key]
	return v, ok
}

func (m *boundedMemo[V]) put(key string, v V) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.items == nil {
		m.items = map[string]V{}
	} else if _, ok := m.items[key]; !ok && len(m.items) >= m.limit {
		m.items = map[string]V{}
	}
	m.items[key] = v
}

type sidecarRead struct {
	stat     statKey
	manifest *lineage.Manifest
	problem  string
}

var sidecars = &boundedMemo[sidecarRead]{limit: 4096}

// readSidecar is lineage.Read, without rereading a sidecar that has not changed.
func readSidecar(machine string, fsys agent.FS, main string, limits ...ir.Limits) (*lineage.Manifest, string) {
	path := lineage.PathFor(main)
	st, err := statOf(fsys, path)
	if err != nil {
		return nil, err.Error()
	}
	if st.Missing {
		return nil, ""
	}
	l := ir.DefaultLimits()
	if len(limits) > 0 {
		l = limits[0].Normalize()
	}
	key := machine + "\x00" + path + fmt.Sprint(l.LineageBytes)
	if c, ok := sidecars.get(key); ok && c.stat == st {
		return c.manifest, c.problem
	}
	contentReads.Add(1)
	m, err := lineage.Read(fsys, main, l)
	problem := ""
	if err != nil {
		problem = err.Error()
	}
	// Keep it only if the file did not change while it was read.
	if after, err := statOf(fsys, path); err == nil && after == st {
		sidecars.put(key, sidecarRead{st, m, problem})
	}
	return m, problem
}

// manifestPrint identifies a manifest's content cheaply. Manifests only grow, and every
// record is content-addressed, so the counts and the newest records name a version.
func manifestPrint(m *lineage.Manifest) string {
	if m == nil {
		return ""
	}
	last := func(n int, id func(int) string) string {
		if n == 0 {
			return ""
		}
		return id(n - 1)
	}
	b, _ := json.Marshal([]any{m.Family, m.Branch, len(m.Branches), len(m.Replicas), len(m.Revisions), len(m.States), len(m.Hops), len(m.Compensations), len(m.Cleanups),
		last(len(m.Revisions), func(i int) string { return string(m.Revisions[i].ID) }),
		last(len(m.States), func(i int) string { return string(m.States[i].ID) }),
		last(len(m.Hops), func(i int) string { return m.Hops[i].ID }),
		last(len(m.Replicas), func(i int) string { return string(m.Replicas[i].ID) })})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

type forkMember struct {
	manifest *lineage.Manifest
	problem  string
}
type forkFamilyEntry struct {
	fingerprint string
	members     map[string]forkMember
}

var forkFamilies = &boundedMemo[forkFamilyEntry]{limit: 256}

// forkFamilyInputs fingerprints one native-fork family component (each member's listing,
// file version, sidecar, and install) and returns a stable family ID plus fingerprint.
// cacheable is false when a member file cannot be stated.
func forkFamilyInputs(ctx context.Context, hm *host.Machine, h agent.Host, in agent.Install, ss []agent.Summary, by map[agent.SessionID]int, indices []int, manifests []*lineage.Manifest, problems []string) (familyID, fingerprint string, cacheable bool) {
	if len(indices) == 0 {
		return "", "", true
	}
	type side struct {
		Key, Path, Parent, Manifest, Problem, Version string
		Stat                                          statKey
		Listed                                        bool
	}
	sides := make([]side, 0, len(indices))
	for _, idx := range indices {
		s := ss[idx]
		st, err := statOf(h.FS(), s.Path)
		if err != nil {
			return "", "", false
		}
		_, listed := by[s.NativeParent]
		sides = append(sides, side{
			Key:      s.Key.String(),
			Path:     s.Path,
			Parent:   string(s.NativeParent),
			Manifest: manifestPrint(manifests[idx]),
			Problem:  problems[idx],
			Version:  s.AgentVersion,
			Stat:     st,
			Listed:   listed,
		})
	}
	slices.SortFunc(sides, func(a, b side) int {
		if a.Key < b.Key {
			return -1
		}
		if a.Key > b.Key {
			return 1
		}
		if a.Path < b.Path {
			return -1
		}
		if a.Path > b.Path {
			return 1
		}
		return 0
	})
	idPrefix := hm.Name + "\x00" + in.BindingID() + "\x00" + sides[0].Key
	b, _ := json.Marshal([]any{hm.Name, in.BindingID(), in.Version, ir.LimitsFrom(ctx), sides})
	return idPrefix, fmt.Sprintf("%x", sha256.Sum256(b)), true
}

// errRecalled marks a copy whose observation was replayed from copyObservations.
var errRecalled = errors.New("observation recalled")

// copyObservation is one copy's observation against its family's committed receipts:
// what it found and the records observing added to the in-memory graph.
type copyObservation struct {
	version      string // what it was observed from (copyObservationVersion)
	state        lineage.State
	valid        bool
	agentAnchors map[string]bool
	added        graphRecords
}

var copyObservations = &boundedMemo[copyObservation]{limit: 1024}

func (c copyObservation) replay(g *lineage.Manifest) {
	have := recordsOf(g)
	for _, b := range c.added.Branches {
		if !have.branch[b.ID] {
			g.Branches = append(g.Branches, b)
		}
	}
	for _, r := range c.added.Replicas {
		if !have.replica[string(r.ID)] {
			g.Replicas = append(g.Replicas, r)
		}
	}
	for _, r := range c.added.Revisions {
		if !have.revision[string(r.ID)] {
			g.Revisions = append(g.Revisions, r)
		}
	}
	for _, s := range c.added.States {
		if !have.state[string(s.ID)] {
			g.States = append(g.States, s)
		}
	}
}

// committedPrint names a family's committed receipts: every copy's sidecar.
func committedPrint(inv *Inventory, family string) string {
	var prints []string
	for _, e := range inv.Entries {
		if e.Lineage != nil && e.Lineage.Family == family && e.LineageError == "" && !e.Cached {
			prints = append(prints, EntryIdentity(e.Machine, e.Session.Key.String())+"\x00"+manifestPrint(e.Lineage))
		}
	}
	slices.Sort(prints)
	b, _ := json.Marshal(prints)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// copyObservationKey names a copy as one of its family's branches; copyObservationVersion
// is everything its observation depends on that changes.
func copyObservationKey(e Entry, in agent.Install, r lineage.Replica, id lineage.ReplicaID) string {
	return strings.Join([]string{e.Machine, e.Session.Key.String(), e.Session.Path, in.BindingID(), r.Binding, string(id)}, "\x00")
}

func copyObservationVersion(committed string, st statKey, in agent.Install) string {
	b, _ := json.Marshal([]any{committed, st, in.Version})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// graphRecords is a graph's records by identity, to find what an observation added.
type graphRecords struct {
	branch, replica, revision, state map[string]bool
	Branches                         []lineage.Branch
	Replicas                         []lineage.Replica
	Revisions                        []lineage.Revision
	States                           []lineage.State
}

func recordsOf(g *lineage.Manifest) graphRecords {
	r := graphRecords{branch: map[string]bool{}, replica: map[string]bool{}, revision: map[string]bool{}, state: map[string]bool{}, Branches: g.Branches, Replicas: g.Replicas, Revisions: g.Revisions, States: g.States}
	for _, b := range g.Branches {
		r.branch[b.ID] = true
	}
	for _, x := range g.Replicas {
		r.replica[string(x.ID)] = true
	}
	for _, x := range g.Revisions {
		r.revision[string(x.ID)] = true
	}
	for _, x := range g.States {
		r.state[string(x.ID)] = true
	}
	return r
}

// since is what r holds that before did not.
func (r graphRecords) since(before graphRecords) graphRecords {
	var out graphRecords
	for _, b := range r.Branches {
		if !before.branch[b.ID] {
			out.Branches = append(out.Branches, b)
		}
	}
	for _, x := range r.Replicas {
		if !before.replica[string(x.ID)] {
			out.Replicas = append(out.Replicas, x)
		}
	}
	for _, x := range r.Revisions {
		if !before.revision[string(x.ID)] {
			out.Revisions = append(out.Revisions, x)
		}
	}
	for _, x := range r.States {
		if !before.state[string(x.ID)] {
			out.States = append(out.States, x)
		}
	}
	return out
}

type mergedGraph struct {
	version string            // its receipts (committedPrint)
	graph   *lineage.Manifest // nil: the receipts conflict
}

var committedGraphs = &boundedMemo[mergedGraph]{limit: 256}

// committedGraph merges a family's receipts once per version of them and returns a copy
// observation may extend (its record lists are its own; records are never edited).
func committedGraph(inv *Inventory, family string, rows []int) *lineage.Manifest {
	// The family as these rows see it: a listing of this machine only and one of every
	// machine merge different receipts.
	ids := make([]string, 0, len(rows)+1)
	for _, i := range rows {
		ids = append(ids, EntryIdentity(inv.Entries[i].Machine, inv.Entries[i].Session.Key.String()))
	}
	slices.Sort(ids)
	key, version := strings.Join(append(ids, family), "\x00"), committedPrint(inv, family)
	c, ok := committedGraphs.get(key)
	if !ok || c.version != version {
		var g *lineage.Manifest
		for _, i := range rows {
			if g == nil {
				g = shareRecords(inv.Entries[i].Lineage)
			} else if g.Merge(inv.Entries[i].Lineage) != nil {
				g = nil
				break
			}
		}
		c = mergedGraph{version, g}
		committedGraphs.put(key, c)
	}
	if c.graph == nil {
		return nil
	}
	return recordCopy(c.graph, c.graph.Branch)
}

// recordCopy is g on branch with record lists of its own: lineage code adds and replaces
// whole records but never edits one in place, so sharing the records is safe, and much
// cheaper than Clone's JSON round trip on a graph of tens of thousands of revisions.
func recordCopy(g *lineage.Manifest, branch string) *lineage.Manifest {
	c := *g
	c.Branch = branch
	c.Branches, c.Replicas, c.Revisions, c.States, c.Hops, c.Compensations, c.Cleanups = slices.Clone(g.Branches), slices.Clone(g.Replicas), slices.Clone(g.Revisions), slices.Clone(g.States), slices.Clone(g.Hops), slices.Clone(g.Compensations), slices.Clone(g.Cleanups)
	return &c
}

// shareRecords is recordCopy on m's own branch (nil for none).
func shareRecords(m *lineage.Manifest) *lineage.Manifest {
	if m == nil {
		return nil
	}
	return recordCopy(m, m.Branch)
}

// movementRecords remembers, per session, the sidecar version and notice its movement
// record was last checked against (the notice without its check time, kept within the
// hour).
var movementRecords = &recordSeen{boundedMemo[string]{limit: 4096}}

type recordSeen struct{ boundedMemo[string] }

func (r *recordSeen) key(e Entry, st statKey) string {
	var n *MovementNotice
	if e.Movement != nil {
		c := *e.Movement
		if !c.CheckedAt.IsZero() {
			c.Text = strings.TrimSuffix(c.Text, " Last checked "+c.CheckedAt.UTC().Format(time.RFC3339)+".")
			c.CheckedAt = c.CheckedAt.Truncate(time.Hour)
		}
		n = &c
	}
	b, _ := json.Marshal([]any{e.Session.Key, st, n})
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
