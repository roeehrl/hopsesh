package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/testkit"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestJSONLineageIsOptIn(t *testing.T) {
	m := lineage.New("family")
	m.Revisions = []lineage.Revision{{ID: "rev-1", Replica: "r", Anchor: "a1", Hash: "h1"}, {ID: "rev-2", Parents: []ir.NodeID{"rev-1"}, Replica: "r", Anchor: "a2", Hash: "h2"}}
	m.States = []lineage.State{{ID: "state-1", Replica: "r", Head: "rev-2"}}
	m.Hops = []lineage.Hop{{ID: "hop-1", Kind: lineage.HopMove}}
	e := app.Entry{Machine: "here", Agent: "claude", Session: agent.Summary{Key: agent.SessionKey{Agent: "claude", Session: "s1"}, Title: "Session"}, Lineage: m}
	bare := app.Entry{Machine: "here", Agent: "claude", Session: agent.Summary{Key: agent.SessionKey{Agent: "claude", Session: "s2"}}}
	groups := []app.Group{{Identity: "repo", Name: "repo", Items: []app.Item{{Entry: e}, {Entry: bare}}}}

	decode := func(full bool) []map[string]any {
		b, err := json.Marshal(map[string]any{"groups": toGroupsJSON(groups, full)})
		if err != nil {
			t.Fatal(err)
		}
		var out struct {
			Groups []struct {
				Identity string `json:"identity"`
				Items    []struct {
					Entry map[string]any `json:"entry"`
				} `json:"items"`
			} `json:"groups"`
		}
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatal(err)
		}
		if len(out.Groups) != 1 || out.Groups[0].Identity != "repo" || len(out.Groups[0].Items) != 2 {
			t.Fatalf("groups lost their shape: %s", b)
		}
		var entries []map[string]any
		for _, it := range out.Groups[0].Items {
			entries = append(entries, it.Entry)
		}
		return entries
	}

	slim := decode(false)
	l, ok := slim[0]["lineage"].(map[string]any)
	if !ok {
		t.Fatalf("lineage summary missing: %v", slim[0])
	}
	if _, has := l["revisions"]; has {
		t.Errorf("revisions listed without --lineage: %v", l)
	}
	if _, has := l["states"]; has {
		t.Errorf("states listed without --lineage: %v", l)
	}
	if l["revisionCount"] != 2.0 || l["stateCount"] != 1.0 || l["latestRevision"] != "rev-2" || l["family"] != "family" {
		t.Errorf("summary fields: %v", l)
	}
	if hops, _ := l["hops"].([]any); len(hops) != 1 {
		t.Errorf("hops dropped from the summary: %v", l)
	}
	if slim[0]["machine"] != "here" || slim[0]["session"] == nil {
		t.Errorf("entry fields lost: %v", slim[0])
	}
	if _, has := slim[1]["lineage"]; has {
		t.Errorf("an entry without lineage gained one: %v", slim[1])
	}

	full := decode(true)
	l, _ = full[0]["lineage"].(map[string]any)
	if revs, _ := l["revisions"].([]any); len(revs) != 2 {
		t.Errorf("--lineage must list every revision: %v", l)
	}
	if states, _ := l["states"].([]any); len(states) != 1 {
		t.Errorf("--lineage must list every state: %v", l)
	}
	if _, has := full[1]["lineage"]; has {
		t.Errorf("an entry without lineage gained one: %v", full[1])
	}
}

func TestLineageFlagOnSessionJSONCommands(t *testing.T) {
	root := NewRoot(new(strings.Builder), all.Registry())
	for _, name := range []string{"ls", "show"} {
		c, _, err := root.Find([]string{name})
		if err != nil || c.Name() != name {
			t.Fatalf("no %s command: %v", name, err)
		}
		f := c.Flags().Lookup("lineage")
		if f == nil || f.DefValue != "false" {
			t.Errorf("hopsesh %s needs a --lineage flag that is off by default", name)
		}
	}
}

// End to end: a session hopsesh moved has lineage; ls --json and show --json summarise it,
// and --lineage lists every revision.
func TestLSAndShowJSONLineage(t *testing.T) {
	home := t.TempDir()
	testkit.Setenv(t, testkit.Env(home))
	if err := testkit.DemoHome(home); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		cmd := NewRoot(&out, all.Registry())
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("hopsesh %s: %v\n%s", strings.Join(args, " "), err, out.String())
		}
		return out.Bytes()
	}
	run("pull", demoRef, "--in", "codex", "--json", "--yes")

	lineages := func(b []byte) []map[string]any {
		t.Helper()
		var out struct {
			Groups []struct {
				Items []struct {
					Entry struct {
						Lineage map[string]any `json:"lineage"`
					} `json:"entry"`
				} `json:"items"`
			} `json:"groups"`
		}
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("%v\n%s", err, b)
		}
		var ls []map[string]any
		for _, g := range out.Groups {
			for _, it := range g.Items {
				if it.Entry.Lineage != nil {
					ls = append(ls, it.Entry.Lineage)
				}
			}
		}
		return ls
	}
	slim := lineages(run("ls", "--no-git", "--json"))
	if len(slim) == 0 {
		t.Fatal("no session with lineage after a continuation")
	}
	for _, l := range slim {
		if _, has := l["revisions"]; has {
			t.Errorf("ls --json lists revisions without --lineage: %v", l)
		}
		if n, _ := l["revisionCount"].(float64); n == 0 {
			t.Errorf("ls --json summary has no revision count: %v", l)
		}
	}
	for _, l := range lineages(run("ls", "--no-git", "--json", "--lineage")) {
		if revs, _ := l["revisions"].([]any); len(revs) == 0 {
			t.Errorf("ls --json --lineage lists no revisions: %v", l)
		}
	}

	var show map[string]any
	if err := json.Unmarshal(run("show", demoRef, "--json"), &show); err != nil {
		t.Fatal(err)
	}
	if l, _ := show["lineage"].(map[string]any); l == nil || l["revisions"] != nil || l["revisionCount"] == nil {
		t.Errorf("show --json lineage is not a summary: %v", show["lineage"])
	}
	if err := json.Unmarshal(run("show", demoRef, "--json", "--lineage"), &show); err != nil {
		t.Fatal(err)
	}
	if l, _ := show["lineage"].(map[string]any); l == nil || l["revisions"] == nil {
		t.Errorf("show --json --lineage has no revisions: %v", show["lineage"])
	}
}
