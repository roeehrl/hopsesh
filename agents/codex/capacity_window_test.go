package codex

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestObservedWindowReadsCodexTokenCount(t *testing.T) {
	h := newHost(t)
	p := "/home/u/.codex/sessions/2026/10/10/rollout.jsonl"
	h.Put(p, []byte(`{"type":"session_meta"}`+"\n"+`{"type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":200000}}}`+"\n"+
		`{"type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":258400}}}`+"\n"), time.Now())
	if w := observedWindow(h.FS(), p); w != 258400 {
		t.Fatalf("got %d, want the last reported window", w)
	}
	if w := observedWindow(h.FS(), "/home/u/.codex/sessions/missing.jsonl"); w != 0 {
		t.Fatal("a missing rollout reported a window")
	}
}

// Rollouts hopsesh wrote report no window until Codex answers in them. However many a
// transfer adds, the window Codex reported in its own must still be found.
func TestWindowIsNotHiddenByWrittenRollouts(t *testing.T) {
	fh := agenttest.NewFakeHost("/home/u")
	in := agent.Install{Agent: id, Version: "0.179.0", Roots: map[string]string{"home": "/home/u/.codex"}}
	h := agent.Confine(fh, New().Spec(), in)
	now := time.Now()
	reported := func(w string) []byte {
		return []byte(`{"type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":` + w + `}}}` + "\n")
	}
	window := func() int {
		t.Helper()
		c, err := New().ContextCapacity(context.Background(), h, in, nil)
		if err != nil {
			t.Fatal(err)
		}
		return c.Window
	}
	write := func(i int, body []byte) {
		sid := fmt.Sprintf("6d20f796-160e-41d5-a601-%012d", i)
		fh.Put("/home/u/.codex/hopsesh/archives/"+sid+".jsonl", []byte("{}\n"), now)
		fh.Put("/home/u/.codex/sessions/2026/12/27/rollout-2026-12-27T18-04-04-"+sid+".jsonl", body, now.Add(time.Duration(i)*time.Second))
	}
	for i := range 100 {
		write(i, []byte(`{"type":"session_meta"}`+"\n"))
	}
	if w := window(); w != ir.FallbackWindow {
		t.Fatalf("no evidence must keep the fallback, got %d", w)
	}
	// Codex answered in the newest one hopsesh wrote: the only evidence there is.
	write(100, reported("272000"))
	if w := window(); w != 272000 {
		t.Fatalf("a written session Codex answered in: got %d", w)
	}
	// Codex's own sessions, some without a turn, come first even when they are older.
	fh.Put("/home/u/.codex/sessions/2026/12/22/rollout-2026-12-22T14-23-15-01a29db4-b5dc-7d30-af04-e8f34bc17720.jsonl", reported("828400"), now.Add(-120*time.Hour))
	for i := range 8 {
		fh.Put(fmt.Sprintf("/home/u/.codex/sessions/2026/12/23/rollout-2026-12-23T14-23-15-01a29db4-b5dc-7d30-af04-%012d.jsonl", i), []byte("{}\n"), now.Add(-96*time.Hour))
	}
	if w := window(); w != 828400 {
		t.Fatalf("the window Codex reported is hidden: got %d", w)
	}
}

// Codex writes to config.toml while it is used. Only what the window comes from may make
// a plan stale.
func TestCapacityHashNamesOnlyTheModelSettings(t *testing.T) {
	fh := agenttest.NewFakeHost("/home/u")
	in := agent.Install{Agent: id, Version: "0.179.0", Roots: map[string]string{"home": "/home/u/.codex"}}
	h := agent.Confine(fh, New().Spec(), in)
	hash := func(config string) string {
		t.Helper()
		fh.Put("/home/u/.codex/config.toml", []byte(config), time.Now())
		c, err := New().ContextCapacity(context.Background(), h, in, nil)
		if err != nil {
			t.Fatal(err)
		}
		return c.ConfigHash
	}
	base := hash("model = 'gpt-6.2-sol'\nmodel_context_window = 872000\n")
	if hash("model = 'gpt-6.2-sol'\nmodel_context_window = 872000\n[projects.'/w']\ntrust_level = 'trusted'\n") != base {
		t.Fatal("a trusted folder changed the capacity's identity")
	}
	for _, c := range []string{"model = 'gpt-6-luna'\nmodel_context_window = 872000\n", "model = 'gpt-6.2-sol'\nmodel_context_window = 100000\n"} {
		if hash(c) == base {
			t.Fatalf("a changed model setting went unnoticed: %s", c)
		}
	}
}
