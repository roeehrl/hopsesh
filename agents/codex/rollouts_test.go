package codex

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestRolloutIDs(t *testing.T) {
	const a, b = "01a0fe1c-0000-7000-8000-0000000000a1", "01a0fe1c-0000-7000-8000-0000000000b2"
	for name, want := range map[string][2]string{
		"rollout-2026-10-02T10-00-00-" + a + ".jsonl":            {a, a},
		"rollout-2026-10-02T10-00-00-" + a + "_" + b + ".jsonl":  {a, b},
		"rollout-2026-10-02T10-00-00-short_" + b + ".jsonl":      {b, b},
		"rollout-2026-10-02T10-00-00-not-a-thread.jsonl":         {},
		"rollout-2026-10-02T10-00-00-" + strings.Repeat("x", 36): {},
	} {
		if thread, own := rolloutIDs(name); thread != want[0] || own != want[1] {
			t.Errorf("%s: %q %q, want %v", name, thread, own, want)
		}
	}
}

// split writes the rollout a thread goes on in after going back: it keeps the first k
// records of the one at from, whose own id is base.
func split(t *testing.T, h agent.Host, from, base, thread, own, stamp string, k int, texts ...string) string {
	t.Helper()
	forked, _ := fork(t, h, from, base, own, k, texts...)
	raw, err := h.FS().ReadFile(forked, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	head, rest, _ := strings.Cut(string(raw), "\n")
	var row map[string]any
	if err := json.Unmarshal([]byte(head), &row); err != nil {
		t.Fatal(err)
	}
	p := row["payload"].(map[string]any)
	p["id"] = thread
	delete(p, "forked_from_id")
	delete(p, "forked_from_ordinal_exclusive")
	b, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	out := path.Join(path.Dir(from), "rollout-"+stamp+"-"+thread+"_"+own+".jsonl")
	if err := h.FS().Rename(forked, out); err != nil {
		t.Fatal(err)
	}
	if err := h.FS().WriteFile(out, []byte(string(b)+"\n"+rest), 0o600); err != nil {
		t.Fatal(err)
	}
	return out
}

// Codex 0.178 starts a new rollout for the same thread when the user goes back to an
// earlier message: the thread is one session, read through all of them.
func TestThreadInSeveralRollouts(t *testing.T) {
	const r2, r3 = "01a0fe1c-0000-7000-8000-0000000000b2", "01a0fe1c-0000-7000-8000-0000000000b3"
	ctx := context.Background()
	m := New()
	h, in, byID := setup(t)
	first := byID[t1]
	whole, err := m.Read(ctx, h, in, first, ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	p2 := split(t, h, first.Path, t1, t1, r2, "2026-12-01T10-00-00", 13, "SECOND-Q", "SECOND-A")
	p3 := split(t, h, p2, r2, t1, r3, "2026-12-02T10-00-00", 4, "THIRD-Q", "THIRD-A")

	l, err := m.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	var got []agent.Summary
	for _, s := range l.Sessions {
		if s.Key.Session == t1 {
			got = append(got, s)
		}
	}
	if len(got) != 1 || got[0].Path != p3 || len(got[0].EarlierPaths) != 2 || got[0].EarlierPaths[0] != p2 || got[0].EarlierPaths[1] != first.Path {
		t.Fatalf("listed %d times: %+v", len(got), got)
	}
	s := got[0]
	seg, err := m.Read(ctx, h, in, s, ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if n := len(seg.Nodes); n != len(whole.Nodes)+4 || seg.Nodes[n-1].Text != "THIRD-A" || seg.Nodes[n-3].Text != "SECOND-A" || seg.Nodes[0].Text != whole.Nodes[0].Text {
		t.Fatalf("read %d nodes, want %d", len(seg.Nodes), len(whole.Nodes)+4)
	}
	if _, err := m.ContextCapacity(ctx, h, in, &s); err != nil {
		t.Fatal(err)
	}
	g, err := m.DiscoverGraph(ctx, h, in, s, agent.GraphOptions{})
	if err != nil || g.Root.Session != t1 {
		t.Fatalf("graph of %s: %v", g.Root.Session, err)
	}

	// Every rollout travels, the earlier ones byte for byte.
	b, err := m.Bundle(ctx, h, in, s)
	if err != nil {
		t.Fatal(err)
	}
	kept := map[string]bool{}
	for _, f := range b.Files {
		if f.Role == agent.RoleSide && f.Rewrite == agent.RewriteNone {
			kept[path.Base(f.Rel)] = true
		}
	}
	if !kept[path.Base(p2)] || !kept[path.Base(first.Path)] || len(kept) != 2 {
		t.Fatalf("bundle %+v", b.Files)
	}
	place := agent.Placement{SourceID: t1, Key: s.Key, CWD: s.CWD}
	if _, err := m.PlanMove(in, in, s, b, place); err != nil {
		t.Fatal(err)
	}
	place.Key.Session = agent.SessionID(r3)
	if _, err := m.PlanMove(in, in, s, b, place); !errors.Is(err, agent.ErrUnsupported) {
		t.Fatalf("a copy under a new id would lose its history: %v", err)
	}

	// A rollout it goes on from that is gone is named, not read around.
	if err := h.FS().Rename(p2, p2+".gone"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Read(ctx, h, in, s, ir.Cursor{}); !errors.Is(err, agent.ErrUnsupported) || !strings.Contains(err.Error(), r2) {
		t.Fatalf("missing rollout: %v", err)
	}
}
