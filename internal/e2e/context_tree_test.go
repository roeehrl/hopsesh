package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/agents/codex"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/testkit/fakeagy"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

const treeChildren = 12

// largeTreeWorld is a conversation with many subagents, each too long for the fallback
// window, to continue in a Codex whose one session of its own reports a large window.
func largeTreeWorld(t *testing.T, here location, family string) move.Input {
	t.Helper()
	long := strings.Repeat("a long answer about the build ", 1000) // 30 kB
	root := family + "-0000-4000-8000-000000000001"
	convs := []fakeagy.Conversation{{ID: root, Dir: here.repo, Branch: "main", Annotation: "Handoff", Turns: []fakeagy.Turn{{Prompt: "Coordinate", Reply: long}}}}
	for i := range treeChildren {
		convs = append(convs, fakeagy.Conversation{ID: fmt.Sprintf("%s-0000-4000-8000-1%011d", family, i), Dir: here.repo, Parent: root, Nesting: 1, Turns: []fakeagy.Turn{{Prompt: fmt.Sprintf("Task %d", i), Reply: long}}})
	}
	if err := fakeagy.Write(agyInstall(here).Root("gemini"), convs...); err != nil {
		t.Fatal(err)
	}
	ag := antigravity.New()
	src, ok := agySessions(t, here, ag)[agent.SessionID(root)]
	if !ok {
		t.Fatal("the root conversation is not listed")
	}
	home := codexInstall(here).Root("home")
	own := filepath.Join(home, "sessions", "2026", "01", "02", "rollout-2026-01-02T14-23-15-01a29db4-b5dc-7d30-af04-e8f34bc17720.jsonl")
	if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte(`{"type":"event_msg","payload":{"type":"token_count","info":{"model_context_window":828400}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return move.Input{Source: move.Side{Machine: here.m, Module: ag, Install: agyInstall(here)}, Session: src,
		Target: move.Side{Machine: here.m, Module: codex.New(), Install: codexInstall(here)}}
}

func planTree(t *testing.T, in move.Input) *move.Plan {
	t.Helper()
	p, err := move.Build(context.Background(), in, move.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Blockers) > 0 || p.Graph == nil || len(p.Graph.Nodes) != treeChildren+1 {
		t.Fatalf("plan: blockers %v, graph %+v", p.Blockers, p.Graph)
	}
	for _, n := range p.Graph.Nodes {
		if n.Report == nil || n.Report.Capacity.Window != 828400 || n.Report.Used < 30000 {
			t.Fatalf("session %s was planned for %+v", n.SourceID, n.Report)
		}
	}
	return p
}

// A tree of many long sub-sessions goes to Codex whole. Each write used to measure the
// window again from Codex's five newest rollouts; after five writes those were all the
// transfer's own, which report none, so a later one was refused for the fallback window
// and everything was rolled back. A second transfer is planned as the first was.
func TestContextLargeTreeKeepsItsPlannedCapacity(t *testing.T) {
	here := newLocation(t, "here", t.TempDir())
	for n, family := range []string{"d0c0c0c0", "d1c1c1c1"} {
		in := largeTreeWorld(t, here, family)
		p := planTree(t, in)
		res, err := move.Apply(context.Background(), p, in, move.Env{StateDir: t.TempDir()})
		if err != nil {
			t.Fatalf("transfer %d: %v", n, err)
		}
		if res.Graph == nil || len(res.Graph.Nodes) != treeChildren+1 {
			t.Fatalf("transfer %d wrote %+v", n, res.Graph)
		}
		for _, w := range res.Graph.Nodes {
			if b, err := os.ReadFile(w.Path); err != nil || len(b) < 30000 {
				t.Fatalf("transfer %d: %s holds %d bytes: %v", n, w.Path, len(b), err)
			}
		}
	}
}

// What changed between the plan and its apply matters only when it changes what fits, and
// then it is found before the first write.
func TestContextTreeChangesBeforeApply(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		refused      bool
	}{
		{"unrelated setting", "[projects.'/somewhere']\ntrust_level = 'trusted'\n", false},
		{"smaller window", "model_context_window = 40000\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := largeTreeWorld(t, newLocation(t, "here", t.TempDir()), "d0c0c0c0")
			home := in.Target.Install.Root("home")
			p := planTree(t, in)
			if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.config), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := move.Apply(context.Background(), p, in, move.Env{StateDir: t.TempDir()})
			if !tc.refused {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "capacity changed since planning") {
				t.Fatalf("err = %v", err)
			}
			if _, err := os.Stat(filepath.Join(home, "hopsesh")); !os.IsNotExist(err) {
				t.Fatalf("something was written before the refusal: %v", err)
			}
		})
	}
}
