package app

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/agents/codex"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/core/registry"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
)

func TestNativeForkDiscoveredBeforeFirstHopseshMove(t *testing.T) {
	ctx := context.Background()
	fh := agenttest.NewFakeHost("/home/u")
	if err := fh.Load("../../agents/codex/testdata/0.153.2", "/home/u/.codex"); err != nil {
		t.Fatal(err)
	}
	fh.AddBinary("codex", "codex-cli 0.153.2")
	m := codex.New()
	in, err := m.Detect(ctx, fh)
	if err != nil {
		t.Fatal(err)
	}
	h := agent.Confine(fh, m.Spec(), in)
	ls, _ := m.List(ctx, h, in)
	var parent agent.Summary
	for _, s := range ls.Sessions {
		if strings.HasSuffix(string(s.Key.Session), "0001") {
			parent = s
		}
	}
	raw, _ := h.FS().ReadFile(parent.Path, 1<<20)
	lines := strings.Split(string(raw), "\n")
	var meta map[string]any
	json.Unmarshal([]byte(lines[0]), &meta)
	payload := meta["payload"].(map[string]any)
	childID := "01a0fe1c-0000-7000-8000-000000000009"
	payload["id"] = childID
	payload["forked_from_id"] = string(parent.Key.Session)
	payload["history_mode"] = "legacy"
	first, _ := json.Marshal(meta)
	lines[0] = string(first)
	childPath := path.Join(path.Dir(parent.Path), "rollout-2026-10-01T13-00-00-"+childID+".jsonl")
	fh.Put(childPath, []byte(strings.Join(lines, "\n")), time.Now())
	ls, err = m.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	graphs := make([]*lineage.Manifest, len(ls.Sessions))
	problems := make([]string, len(ls.Sessions))
	hm := &host.Machine{Name: "A", Local: true, Facts: host.Facts{Home: "/home/u", Endpoint: strings.Repeat("ab", 32)}}
	nativeForkManifests(ctx, hm, h, m, in, ls.Sessions, graphs, problems)
	var pg, cg *lineage.Manifest
	for i, s := range ls.Sessions {
		if problems[i] != "" {
			t.Fatal(problems[i])
		}
		if s.Key == parent.Key {
			pg = graphs[i]
		}
		if string(s.Key.Session) == childID {
			cg = graphs[i]
		}
	}
	if pg == nil || cg == nil || pg.Family != cg.Family || pg.Branch == cg.Branch || !cg.Journey().Fork {
		t.Fatalf("native fork not independently linked: %v %v", pg, cg)
	}
	if len(pg.Revisions) != len(cg.Revisions) {
		t.Fatal("copied history became new work")
	}
	// A new unrelated session changes listing positions without changing any fork
	// input. Cache replay must follow native identity and leave unrelated receipts
	// alone, rather than copying a saved array onto the reordered listing.
	other := agent.Summary{Key: agent.SessionKey{Agent: "codex", Session: "unrelated"}, Path: "/home/u/.codex/unrelated.jsonl", Title: "Unrelated conversation"}
	reordered := append([]agent.Summary{other}, ls.Sessions...)
	current := make([]*lineage.Manifest, len(reordered))
	current[0] = lineage.New("unrelated-family")
	untouched := current[0]
	issues := make([]string, len(reordered))
	reads := contentReads.Load()
	nativeForkManifests(ctx, hm, h, m, in, reordered, current, issues)
	if contentReads.Load() != reads {
		t.Fatal("fixture did not exercise cache replay")
	}
	if current[0] != untouched {
		t.Fatal("fork cache replaced an unrelated session's lineage")
	}
	for i, s := range reordered {
		var want *lineage.Manifest
		if s.Key == parent.Key {
			want = pg
		}
		if string(s.Key.Session) == childID {
			want = cg
		}
		if want != nil && (current[i] == nil || current[i].Family != want.Family || current[i].Branch != want.Branch) {
			t.Fatalf("cache attached the wrong lineage to %s", s.Key.String())
		}
	}
}

// Discovery without a stored Hopsesh endpoint reserves different causal IDs on
// each scan. UI grouping stays stable without persisting those temporary graphs.
func TestNativeFamilyPresentationDoesNotDependOnReservedEndpoint(t *testing.T) {
	makeInventory := func(endpoint string) *Inventory {
		root := lineage.NewNative(endpoint, agent.SessionKey{Agent: "codex", Session: "root"})
		root.Upsert(lineage.Replica{Key: agent.SessionKey{Agent: "codex", Session: "root"}, Endpoint: endpoint, Location: "A"})
		child := root.Clone()
		child.Branch = child.Fork("fork-operation", nil)
		child.Upsert(lineage.Replica{Line: child.Branch, Key: agent.SessionKey{Agent: "codex", Session: "child"}, Endpoint: endpoint, Location: "A"})
		return &Inventory{Entries: []Entry{{NativeRelationship: true, Machine: "A", Session: agent.Summary{Key: agent.SessionKey{Agent: "codex", Session: "root"}, Title: "Root"}, Lineage: root}, {NativeRelationship: true, Machine: "A", Session: agent.Summary{Key: agent.SessionKey{Agent: "codex", Session: "child"}, Title: "Child"}, Lineage: child}}}
	}
	a, b := makeInventory("reserved-a"), makeInventory("reserved-b")
	ar, br := a.Relationships(), b.Relationships()
	for key, r := range ar {
		if r.Family != br[key].Family || r.Branch != br[key].Branch {
			t.Fatalf("scan changed identity: %+v / %+v", r, br[key])
		}
	}
	if len(a.FamilyGroups()) != 1 || ar[EntryIdentity("A", "codex/child")].Depth != 1 {
		t.Fatal("native family lost ancestry")
	}
	if a.Entries[0].Lineage.Family == ar[EntryIdentity("A", "codex/root")].Family {
		t.Fatal("presentation identity rewrote causal manifest")
	}
}

// A legacy fork holds its parent's records, so once Codex deletes the parent the fork is a
// conversation of its own. An archived parent or a paginated fork still needs the parent.
func TestNativeForkWithDeletedParent(t *testing.T) {
	const goneID = "01a0fe1c-0000-7000-8000-0000000000aa"
	const childID = "01a0fe1c-0000-7000-8000-00000000000b"
	for _, tc := range []struct {
		name     string
		archived bool
		paged    bool
		blocked  bool
	}{
		{name: "deleted"},
		{name: "archived", archived: true, blocked: true},
		{name: "paginated", paged: true, blocked: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			fh := agenttest.NewFakeHost("/home/u")
			if err := fh.Load("../../agents/codex/testdata/0.153.2", "/home/u/.codex"); err != nil {
				t.Fatal(err)
			}
			fh.AddBinary("codex", "codex-cli 0.153.2")
			m := codex.New()
			in, err := m.Detect(ctx, fh)
			if err != nil {
				t.Fatal(err)
			}
			h := agent.Confine(fh, m.Spec(), in)
			ls, _ := m.List(ctx, h, in)
			src := ls.Sessions[0]
			raw, _ := h.FS().ReadFile(src.Path, 1<<20)
			lines := strings.Split(string(raw), "\n")
			var meta map[string]any
			json.Unmarshal([]byte(lines[0]), &meta)
			payload := meta["payload"].(map[string]any)
			payload["id"] = childID
			payload["forked_from_id"] = goneID
			payload["history_mode"] = "legacy"
			if tc.paged {
				payload["history_base"] = map[string]any{"thread_id": goneID}
			}
			first, _ := json.Marshal(meta)
			lines[0] = string(first)
			fh.Put(path.Join(path.Dir(src.Path), "rollout-2026-10-01T13-00-00-"+childID+".jsonl"), []byte(strings.Join(lines, "\n")), time.Now())
			if tc.archived {
				fh.Put("/home/u/.codex/archived_sessions/rollout-2026-10-01T12-00-00-"+goneID+".jsonl", []byte(lines[0]+"\n"), time.Now())
			}
			ls, err = m.List(ctx, h, in)
			if err != nil {
				t.Fatal(err)
			}
			graphs := make([]*lineage.Manifest, len(ls.Sessions))
			problems := make([]string, len(ls.Sessions))
			hm := &host.Machine{Name: "A", Local: true, Facts: host.Facts{Home: "/home/u", Endpoint: strings.Repeat("ab", 32)}}
			nativeForkManifests(ctx, hm, h, m, in, ls.Sessions, graphs, problems)
			found := false
			for i, s := range ls.Sessions {
				if string(s.Key.Session) != childID {
					continue
				}
				found = true
				if blocked := problems[i] != ""; blocked != tc.blocked {
					t.Fatalf("blocked = %v (%q), want %v", blocked, problems[i], tc.blocked)
				}
				if graphs[i] != nil {
					t.Fatal("an orphaned fork must not join a family it cannot verify")
				}
			}
			if !found {
				t.Fatal("child not listed")
			}
		})
	}
}

// A listing of another machine verifies none of its native forks (that reads whole
// transcripts over SSH), and neither does an action about another session; which
// families an action verifies is TestRemoteForksPicksWholeFamilies.
func TestRemoteNativeForksNotVerifiedByAListing(t *testing.T) {
	ctx := context.Background()
	fh := agenttest.NewFakeHost("/home/u")
	if err := fh.Load("../../agents/codex/testdata/0.153.2", "/home/u/.codex"); err != nil {
		t.Fatal(err)
	}
	fh.AddBinary("codex", "codex-cli 0.153.2")
	m := codex.New()
	in, err := m.Detect(ctx, fh)
	if err != nil {
		t.Fatal(err)
	}
	h := agent.Confine(fh, m.Spec(), in)
	ls, _ := m.List(ctx, h, in)
	var parent agent.Summary
	for _, s := range ls.Sessions {
		if strings.HasSuffix(string(s.Key.Session), "0001") {
			parent = s
		}
	}
	raw, _ := h.FS().ReadFile(parent.Path, 1<<20)
	lines := strings.Split(string(raw), "\n")
	var meta map[string]any
	json.Unmarshal([]byte(lines[0]), &meta)
	payload := meta["payload"].(map[string]any)
	childID := "01a0fe1c-0000-7000-8000-00000000000a"
	payload["id"] = childID
	payload["forked_from_id"] = string(parent.Key.Session)
	payload["history_mode"] = "legacy"
	first, _ := json.Marshal(meta)
	lines[0] = string(first)
	fh.Put(path.Join(path.Dir(parent.Path), "rollout-2026-10-01T14-00-00-"+childID+".jsonl"), []byte(strings.Join(lines, "\n")), time.Now())
	ls, err = m.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	hm := &host.Machine{Name: "B", Facts: host.Facts{Home: "/home/u", Endpoint: strings.Repeat("cd", 32)}}
	family := func(entries []Entry) (p, c *Entry) {
		for i, e := range entries {
			switch {
			case e.Session.Key == parent.Key:
				p = &entries[i]
			case string(e.Session.Key.Session) == childID:
				c = &entries[i]
			}
		}
		return p, c
	}
	st := AgentState{Agent: m.Spec().ID, Install: in}
	reads := contentReads.Load()
	p, c := family(listedEntries(ctx, hm, readOnlyFS{h.FS()}, m, h, st, ls, nil))
	if p == nil || c == nil || p.Lineage != nil || c.Lineage != nil || c.LineageError != "" || contentReads.Load() != reads {
		t.Fatalf("a listing verified another machine's fork: %+v %+v", p, c)
	}
	unrelated := func(e Entry) bool { return e.Session.Key.Session == "nothing-listed" }
	if _, c := family(listedEntries(ctx, hm, readOnlyFS{h.FS()}, m, h, st, ls, unrelated)); c.Lineage != nil {
		t.Fatal("an action about another session verified this fork")
	}
}

func TestRemoteForksPicksWholeFamilies(t *testing.T) {
	s := func(id, parent string) agent.Summary {
		return agent.Summary{Key: agent.SessionKey{Agent: "codex", Session: agent.SessionID(id)}, NativeParent: agent.SessionID(parent)}
	}
	ss := []agent.Summary{s("root", ""), s("a", "root"), s("b", "a"), s("solo", ""), s("x", "gone"), s("other", ""), s("y", "other")}
	for _, c := range []struct {
		want string
		pick []int
	}{
		{"b", []int{0, 1, 2}},
		{"root", []int{0, 1, 2}},
		{"solo", nil},
		{"x", []int{4}},
		{"other", []int{5, 6}},
	} {
		got := remoteForks(ss, func(s agent.Summary) bool { return string(s.Key.Session) == c.want })
		if !slices.Equal(got, c.pick) {
			t.Errorf("%s: picked %v, want %v", c.want, got, c.pick)
		}
	}
}

// readOnlyFS is an agent.FS a scan can read sidecars through.
type readOnlyFS struct{ agent.FS }

func (readOnlyFS) Remove(string) error             { return errReadOnly }
func (readOnlyFS) Truncate(string, int64) error    { return errReadOnly }
func (readOnlyFS) Chtimes(string, time.Time) error { return errReadOnly }
func (readOnlyFS) MkdirAll(string) error           { return errReadOnly }

var errReadOnly = errors.New("read-only")

type countingOpenFS struct {
	agent.FS
	opens map[string]int
}

func (f *countingOpenFS) Open(name string) (agent.File, error) {
	f.opens[name]++
	return f.FS.Open(name)
}

type fsOverrideHost struct {
	agent.Host
	fs agent.FS
}

func (h fsOverrideHost) FS() agent.FS { return h.fs }

func TestPerFamilyNativeForkCacheIsolation(t *testing.T) {
	ctx := context.Background()
	fh := agenttest.NewFakeHost("/home/u")
	if err := fh.Load("../../agents/codex/testdata/0.153.2", "/home/u/.codex"); err != nil {
		t.Fatal(err)
	}
	fh.AddBinary("codex", "codex-cli 0.153.2")
	m := codex.New()
	in, err := m.Detect(ctx, fh)
	if err != nil {
		t.Fatal(err)
	}
	h := agent.Confine(fh, m.Spec(), in)
	ls, _ := m.List(ctx, h, in)
	var tmpl agent.Summary
	for _, s := range ls.Sessions {
		if strings.HasSuffix(string(s.Key.Session), "0001") {
			tmpl = s
		}
	}
	raw, _ := h.FS().ReadFile(tmpl.Path, 1<<20)
	baseLines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	writeRollout := func(id, forkedFrom string, day string) string {
		lines := slices.Clone(baseLines)
		var meta map[string]any
		_ = json.Unmarshal([]byte(lines[0]), &meta)
		payload := meta["payload"].(map[string]any)
		payload["id"] = id
		if forkedFrom != "" {
			payload["forked_from_id"] = forkedFrom
		} else {
			delete(payload, "forked_from_id")
		}
		payload["history_mode"] = "legacy"
		b, _ := json.Marshal(meta)
		lines[0] = string(b)
		p := "/home/u/.codex/sessions/2026/10/" + day + "/rollout-2026-10-" + day + "T10-00-00-" + id + ".jsonl"
		fh.Put(p, []byte(strings.Join(lines, "\n")+"\n"), time.Now())
		return p
	}
	p1 := "01a0fe1c-1111-7000-8000-000000000001"
	c1 := "01a0fe1c-1111-7000-8000-000000000002"
	p2 := "01a0fe1c-2222-7000-8000-000000000001"
	c2 := "01a0fe1c-2222-7000-8000-000000000002"
	writeRollout(p1, "", "11")
	c1Path := writeRollout(c1, p1, "11")
	p2Path := writeRollout(p2, "", "12")
	c2Path := writeRollout(c2, p2, "12")

	ls, err = m.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	hm := &host.Machine{Name: "FamTest", Local: true, Facts: host.Facts{Home: "/home/u", Endpoint: strings.Repeat("ef", 32)}}
	cfs := &countingOpenFS{FS: h.FS(), opens: map[string]int{}}
	ch := fsOverrideHost{Host: h, fs: cfs}

	manifests := make([]*lineage.Manifest, len(ls.Sessions))
	problems := make([]string, len(ls.Sessions))
	reads0 := contentReads.Load()
	nativeForkManifests(ctx, hm, ch, m, in, ls.Sessions, manifests, problems)
	if contentReads.Load() != reads0+1 {
		t.Fatalf("expected 1 miss contentRead on cold cache, delta=%d", contentReads.Load()-reads0)
	}
	for i, prob := range problems {
		if prob != "" {
			t.Fatalf("unexpected problem for %s: %s", ls.Sessions[i].Key.Session, prob)
		}
	}

	// Second call hits both families with 0 reads.
	clear(cfs.opens)
	manifests2 := make([]*lineage.Manifest, len(ls.Sessions))
	problems2 := make([]string, len(ls.Sessions))
	reads1 := contentReads.Load()
	nativeForkManifests(ctx, hm, ch, m, in, ls.Sessions, manifests2, problems2)
	if contentReads.Load() != reads1 || len(cfs.opens) != 0 {
		t.Fatalf("expected 0 reads on warm cache, delta=%d opens=%v", contentReads.Load()-reads1, cfs.opens)
	}

	// Append one record to c1 only; family 2 must not be opened.
	prev, _ := h.FS().ReadFile(c1Path, 1<<20)
	extra := baseLines[len(baseLines)-1]
	fh.Put(c1Path, append(prev, []byte(extra+"\n")...), time.Now().Add(time.Second))
	ls, err = m.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	clear(cfs.opens)
	manifests3 := make([]*lineage.Manifest, len(ls.Sessions))
	problems3 := make([]string, len(ls.Sessions))
	nativeForkManifests(ctx, hm, ch, m, in, ls.Sessions, manifests3, problems3)
	if cfs.opens[p2Path] != 0 || cfs.opens[c2Path] != 0 {
		t.Fatalf("mutating family 1 reopened unchanged family 2: p2=%d c2=%d", cfs.opens[p2Path], cfs.opens[c2Path])
	}
	if cfs.opens[c1Path] == 0 {
		t.Fatalf("expected family 1 to re-verify c1, opens=%v", cfs.opens)
	}
}

func TestInventoryDetachedCopyAndReceiveOptions(t *testing.T) {
	hm := &host.Machine{Name: "remote", Facts: host.Facts{Home: "/home/r"}}
	inv := &Inventory{
		Discovering: true,
		Machines: []*Machine{{
			Kind:   agent.AtMachine,
			Name:   "local",
			Local:  true,
			Status: StatusOK,
			host:   hm,
		}},
		Clouds:  []*Cloud{{Name: "claude-cloud", Limits: []string{"lim"}}},
		Entries: []Entry{{Machine: "local", Agent: "claude"}},
	}
	cp := inv.DetachedCopy()
	if cp == inv || len(cp.Machines) != 1 || cp.Machines[0] == inv.Machines[0] {
		t.Fatalf("DetachedCopy did not clone slice/Machine: %+v", cp)
	}
	if cp.Machines[0].Host() != nil {
		t.Fatal("DetachedCopy leaked unexported Machine.host")
	}
	if !cp.Discovering || cp.Machines[0].Name != "local" || len(cp.Clouds) != 1 || len(cp.Entries) != 1 {
		t.Fatalf("DetachedCopy dropped exported fields: %+v", cp)
	}

	t.Setenv("HOPSESH_CONFIG_DIR", t.TempDir())
	t.Setenv("HOPSESH_STATE_DIR", t.TempDir())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := registry.New(antigravity.New())
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg, reg, config.StateDir(), nil)
	defer a.Catalog.Close()
	wc := false
	got := a.receiveOptions(move.Options{
		TargetStore:  "antigravity",
		App:          true,
		WithChildren: &wc,
		WithForks:    true,
		SkipLive:     true,
		OnlyChildren: []string{"c1"},
	})
	if got.TargetStore != "antigravity" || !got.App || got.WithChildren == nil || *got.WithChildren || !got.WithForks || !got.SkipLive || !slices.Equal(got.OnlyChildren, []string{"c1"}) {
		t.Fatalf("receiveOptions dropped fields: %+v", got)
	}
}

func TestReturnCandidateCarriesStore(t *testing.T) {
	t.Setenv("HOPSESH_CONFIG_DIR", t.TempDir())
	t.Setenv("HOPSESH_STATE_DIR", t.TempDir())
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	reg, err := registry.New(antigravity.New())
	if err != nil {
		t.Fatal(err)
	}
	a := New(cfg, reg, config.StateDir(), nil)
	defer a.Catalog.Close()
	inv := &Inventory{
		Machines: []*Machine{{Name: "local", Local: true}},
	}
	appEntry := Entry{
		Machine: "local",
		Agent:   "antigravity",
		Session: agent.Summary{Key: agent.SessionKey{Agent: "antigravity", Session: "app-1"}, Kinds: []string{"app"}},
	}
	st, label := a.entryStore(inv, appEntry)
	if st != "antigravity" || label != "Antigravity app" {
		t.Fatalf("entryStore(app) = (%q, %q), want (\"antigravity\", \"Antigravity app\")", st, label)
	}
	cliEntry := Entry{
		Machine: "local",
		Agent:   "antigravity",
		Session: agent.Summary{Key: agent.SessionKey{Agent: "antigravity", Session: "cli-1"}},
	}
	stCLI, labelCLI := a.entryStore(inv, cliEntry)
	if stCLI != "antigravity-cli" || labelCLI != "agy CLI" {
		t.Fatalf("entryStore(cli) = (%q, %q), want (\"antigravity-cli\", \"agy CLI\")", stCLI, labelCLI)
	}
}
