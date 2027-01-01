package convert

import (
	"fmt"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/sdk/ir"
)

// A run of agent work larger than the whole budget keeps its newest part, after the request it
// answers, instead of leaving the context with an extract only.
func TestLongAgentRunKeepsItsNewestPart(t *testing.T) {
	nodes := []ir.Node{{ID: "u1", Kind: ir.KindMessage, Actor: ir.User, Text: "build the whole thing"}}
	for i := range 3000 {
		nodes = append(nodes, ir.Node{ID: ir.NodeID(fmt.Sprintf("a%d", i)), Kind: ir.KindMessage, Actor: ir.Agent,
			Text: fmt.Sprintf("STEP-%04d %s", i, strings.Repeat("x", 200))})
	}
	res := Render(Request{From: "antigravity", To: "codex", Nodes: nodes, Window: 200_000})
	if res.Report.Blocked != "" || res.Report.Used > res.Report.Budget {
		t.Fatalf("blocked %q, used %d of %d", res.Report.Blocked, res.Report.Used, res.Report.Budget)
	}
	if res.Report.Used < res.Report.Budget*3/4 {
		t.Fatalf("used only %d of %d", res.Report.Used, res.Report.Budget)
	}
	seen := map[ir.NodeID]int{}
	last, user := -1, false
	for _, it := range res.Items {
		for _, id := range it.Coverage {
			seen[id]++
		}
		if it.Node == "u1" {
			user = true
		}
		if it.Fidelity != "text" || it.Role != ir.RoleAgent {
			continue
		}
		if !user {
			t.Error("agent work stands before the request it answers")
		}
		for _, f := range it.Fragments {
			var n int
			if _, err := fmt.Sscanf(f.Text, "STEP-%d", &n); err != nil || n <= last {
				t.Fatalf("step %d after %d (%v)", n, last, err)
			}
			last = n
		}
	}
	if last != 2999 {
		t.Errorf("the newest step kept is %d", last)
	}
	for _, n := range nodes {
		if seen[n.ID] != 1 {
			t.Fatalf("%s is covered %d times", n.ID, seen[n.ID])
		}
	}
}
