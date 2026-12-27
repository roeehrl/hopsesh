package claude

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
)

func TestNewSessionCapacityInfersAccountModel(t *testing.T) {
	fh := agenttest.NewFakeHost("/home/alice")
	in := agent.Install{Agent: id, Version: "2.1.288", Roots: map[string]string{"home": "/home/alice/.claude"}}
	h := agent.Confine(fh, New().Spec(), in)
	c, err := New().ContextCapacity(context.Background(), h, in, nil)
	if err != nil || c.Window != 64_000 {
		t.Fatalf("no evidence must keep the conservative fallback: %+v %v", c, err)
	}
	old := time.Now().Add(-time.Hour)
	fh.Put(in.Root(home)+"/projects/-a/old.jsonl", []byte(`{"type":"assistant","message":{"model":"claude-sonnet-4-5"}}`+"\n"), old)
	fh.Put(in.Root(home)+"/projects/-b/new.jsonl", []byte(`{"type":"assistant","message":{"model":"claude-opus-5-5"}}`+"\n"+`{"type":"assistant","message":{"model":"<synthetic>"}}`+"\n"), time.Now())
	c, err = New().ContextCapacity(context.Background(), h, in, nil)
	if err != nil || c.Model != "claude-opus-5-5" || c.Window != 1_000_000 {
		t.Fatalf("newest session's model not used: %+v %v", c, err)
	}
}

// Fable 5.2 and the Mythos 5.x models have a 1M window by default, like Fable 5.1.
func TestNewSessionCapacityFable52(t *testing.T) {
	for _, model := range []string{"claude-fable-5-2", "claude-mythos-5-1", "claude-mythos-5-2"} {
		fh := agenttest.NewFakeHost("/home/alice")
		in := agent.Install{Agent: id, Version: "2.1.321", Roots: map[string]string{"home": "/home/alice/.claude"}}
		h := agent.Confine(fh, New().Spec(), in)
		fh.Put(in.Root(home)+"/projects/-a/new.jsonl", []byte(`{"type":"assistant","message":{"model":"`+model+`"}}`+"\n"), time.Now())
		if c, err := New().ContextCapacity(context.Background(), h, in, nil); err != nil || c.Model != model || c.Window != 1_000_000 {
			t.Fatalf("%s: %+v %v", model, c, err)
		}
	}
}

// Transcripts hopsesh wrote from another agent name no model until Claude Code answers in
// them. However many a transfer adds, the account's own must still be found.
func TestModelIsNotHiddenByWrittenTranscripts(t *testing.T) {
	fh := agenttest.NewFakeHost("/home/alice")
	in := agent.Install{Agent: id, Version: "2.1.358", Roots: map[string]string{"home": "/home/alice/.claude"}}
	h := agent.Confine(fh, New().Spec(), in)
	now := time.Now()
	fh.Put(in.Root(home)+"/projects/-a/own.jsonl", []byte(`{"type":"assistant","message":{"model":"claude-opus-5-5"}}`+"\n"), now.Add(-time.Hour))
	for i := range 60 {
		sid := fmt.Sprintf("6d20f796-160e-41d5-a601-%012d", i)
		fh.Put(in.Root(home)+"/hopsesh/archives/"+sid+".jsonl", []byte("{}\n"), now)
		fh.Put(in.Root(home)+"/projects/-b/"+sid+".jsonl", []byte(`{"type":"assistant","message":{"model":"<synthetic>"}}`+"\n"), now)
	}
	c, err := New().ContextCapacity(context.Background(), h, in, nil)
	if err != nil || c.Model != "claude-opus-5-5" || c.Window != 1_000_000 {
		t.Fatalf("the account's model is hidden: %+v %v", c, err)
	}
	// Claude Code writes its settings while it is used; a permission is not a model.
	fh.Put(in.Root(home)+"/settings.json", []byte(`{"permissions":{"allow":["Bash(ls)"]}}`), now)
	if d, err := New().ContextCapacity(context.Background(), h, in, nil); err != nil || d.ConfigHash != c.ConfigHash {
		t.Fatalf("an unrelated setting changed the capacity's identity: %+v %v", d, err)
	}
	fh.Put(in.Root(home)+"/settings.json", []byte(`{"model":"claude-sonnet-5"}`), now)
	if d, err := New().ContextCapacity(context.Background(), h, in, nil); err != nil || d.ConfigHash == c.ConfigHash {
		t.Fatalf("a changed model went unnoticed: %+v %v", d, err)
	}
}
