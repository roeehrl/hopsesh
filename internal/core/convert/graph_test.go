package convert

import (
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestRenderNotificationAndGraphBriefing(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	nodes := []ir.Node{
		{Kind: ir.KindMessage, Actor: ir.User, Time: now, Text: "Start parallel work"},
		{Kind: ir.KindNotification, Actor: ir.User, Time: now.Add(time.Second), Text: "Tests pass on staging", Peer: &ir.PeerMessage{FromID: "local_child1", FromName: "arch", Kind: "peer"}},
		{Kind: ir.KindMessage, Actor: ir.Agent, Time: now.Add(2 * time.Second), Text: "Great, noted."},
	}
	ir.Chain(nodes, "")

	res := Render(Request{
		Nodes:    nodes,
		From:     "Claude Code",
		To:       "Antigravity",
		Fidelity: History,
		Window:   ir.FallbackWindow,
		Mappings: []agent.Mapping{{From: "local_child1", To: "22222222-2222-4222-8222-222222222222"}},
		Briefing: Briefing{
			Roster: []ir.SubagentLink{{
				ID:          "22222222-2222-4222-8222-222222222222",
				Name:        "arch",
				Title:       "Architecture",
				Edge:        ir.EdgeSpawned,
				Status:      "completed",
				CWD:         "/repo/wt",
				GitBranch:   "feat",
				ArchivePath: "/tmp/arch.jsonl",
			}},
			SharedNotes:  []string{"/tmp/notes/handover.md"},
			SubagentHint: "Use send_message with Recipient to wake a sub-session.",
		},
	})
	if res.Report.Notifications != 1 {
		t.Fatalf("expected 1 notification, got %d", res.Report.Notifications)
	}
	if !strings.Contains(res.Report.Summary, "1 notification(s)") {
		t.Fatalf("summary missing notification count: %s", res.Report.Summary)
	}
	var all strings.Builder
	for _, it := range res.Items {
		all.WriteString(it.Text)
		all.WriteByte('\n')
	}
	joined := all.String()
	if !strings.Contains(joined, "cross-session message from arch (22222222-2222-4222-8222-222222222222)") {
		t.Fatalf("notification text not mapped/formatted: %s", joined)
	}
	if !strings.Contains(joined, "Sub-sessions & Forks Roster") || !strings.Contains(joined, "/tmp/notes/handover.md") {
		t.Fatalf("roster or shared notes missing from briefing: %s", joined)
	}
}

func TestGraphConvertIndependentBudgetsAndIDMap(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	rootNodes := []ir.Node{
		{Kind: ir.KindMessage, Actor: ir.User, Time: now, Text: "Coordinate local_side_1"},
		{Kind: ir.KindMessage, Actor: ir.Agent, Time: now.Add(time.Second), Text: "Waiting on local_side_1"},
	}
	ir.Chain(rootNodes, "")
	childNodes := []ir.Node{
		{Kind: ir.KindMessage, Actor: ir.User, Time: now, Text: "Review SDK"},
		{Kind: ir.KindMessage, Actor: ir.Agent, Time: now.Add(time.Second), Text: "SDK ready"},
	}
	ir.Chain(childNodes, "")

	g := ir.SessionGraph{
		RootID: "root-uuid",
		Nodes: []ir.SessionNode{
			{
				ID:        "root-uuid",
				RootID:    "root-uuid",
				Title:     "Root",
				Workspace: ir.WorkspaceRef{CWD: "/repo", GitBranch: "main"},
				Segment:   ir.Segment{Nodes: rootNodes},
			},
			{
				ID:        "child-uuid",
				ParentID:  "root-uuid",
				RootID:    "root-uuid",
				Edge:      ir.EdgeSpawned,
				Depth:     1,
				Name:      "sdk-worker",
				Title:     "SDK Worker",
				Role:      "SDK design",
				Workspace: ir.WorkspaceRef{CWD: "/repo/wt", GitBranch: "sdk"},
				Segment:   ir.Segment{Nodes: childNodes},
			},
		},
	}

	res, err := GraphConvert(GraphRequest{
		Graph:       g,
		From:        "Claude Code",
		To:          "Antigravity",
		Fidelity:    History,
		SharedNotes: []string{"/dst/notes/handover.md"},
		Nodes: map[string]GraphNodeSpec{
			"root-uuid": {
				TargetID:    "11111111-1111-4111-8111-111111111111",
				ArchivePath: "/dst/archives/1111.jsonl",
			},
			"child-uuid": {
				TargetID:     "22222222-2222-4222-8222-222222222222",
				DesktopID:    "local_side_1",
				TargetCWD:    "/repo/wt",
				TargetBranch: "sdk",
				ArchivePath:  "/dst/archives/2222.jsonl",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.Report.NodesConverted != 2 {
		t.Fatalf("got %d converted", res.Report.NodesConverted)
	}
	rootConv := res.Nodes["root-uuid"]
	if !strings.Contains(rootConv.Result.Items[0].Text, "22222222-2222-4222-8222-222222222222") {
		t.Fatalf("expected desktop ID rewritten in root history: %s", rootConv.Result.Items[0].Text)
	}
	childConv := res.Nodes["child-uuid"]
	lastChildText := childConv.Result.Items[len(childConv.Result.Items)-2].Text
	if !strings.Contains(lastChildText, "11111111-1111-4111-8111-111111111111") {
		t.Fatalf("expected parent ID in child briefing: %s", lastChildText)
	}
}

func TestGraphConvertDepth2ParentLink(t *testing.T) {
	now := time.Unix(1700000000, 0).UTC()
	makeNodes := func(text string) []ir.Node {
		ns := []ir.Node{
			{Kind: ir.KindMessage, Actor: ir.User, Time: now, Text: text},
			{Kind: ir.KindMessage, Actor: ir.Agent, Time: now.Add(time.Second), Text: "ok: " + text},
		}
		ir.Chain(ns, "")
		return ns
	}
	g := ir.SessionGraph{
		RootID: "root-id",
		Nodes: []ir.SessionNode{
			{ID: "root-id", RootID: "root-id", Title: "Root", Workspace: ir.WorkspaceRef{CWD: "/repo"}, Segment: ir.Segment{Nodes: makeNodes("root")}},
			{ID: "mid-id", ParentID: "root-id", RootID: "root-id", Edge: ir.EdgeSpawned, Depth: 1, Name: "mid", Title: "Mid", Workspace: ir.WorkspaceRef{CWD: "/repo"}, Segment: ir.Segment{Nodes: makeNodes("mid")}},
			{ID: "leaf-id", ParentID: "mid-id", RootID: "root-id", Edge: ir.EdgeSubagent, Depth: 2, Name: "leaf", Title: "Leaf", Workspace: ir.WorkspaceRef{CWD: "/repo"}, Segment: ir.Segment{Nodes: makeNodes("leaf")}},
		},
	}
	res, err := GraphConvert(GraphRequest{
		Graph:    g,
		From:     "Claude Code",
		To:       "Antigravity",
		Fidelity: History,
		Nodes: map[string]GraphNodeSpec{
			"root-id": {TargetID: "11111111-1111-4111-8111-111111111111", ArchivePath: "/dst/1.jsonl"},
			"mid-id":  {TargetID: "22222222-2222-4222-8222-222222222222", ArchivePath: "/dst/2.jsonl"},
			"leaf-id": {TargetID: "33333333-3333-4333-8333-333333333333", ArchivePath: "/dst/3.jsonl"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	midConv := res.Nodes["mid-id"]
	midBriefing := midConv.Result.Items[len(midConv.Result.Items)-2].Text
	if !strings.Contains(midBriefing, "33333333-3333-4333-8333-333333333333") {
		t.Fatalf("expected intermediate parent briefing to include depth-2 child in roster: %s", midBriefing)
	}
	leafConv := res.Nodes["leaf-id"]
	leafBriefing := leafConv.Result.Items[len(leafConv.Result.Items)-2].Text
	if !strings.Contains(leafBriefing, "22222222-2222-4222-8222-222222222222") {
		t.Fatalf("expected depth-2 leaf briefing ParentLink to point to depth-1 mid parent, got: %s", leafBriefing)
	}
	if strings.Contains(leafBriefing, "11111111-1111-4111-8111-111111111111") {
		t.Fatalf("depth-2 leaf briefing ParentLink should reference direct parent, not root: %s", leafBriefing)
	}
}
