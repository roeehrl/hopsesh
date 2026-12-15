package antigravity

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestGraphWriterChildMetadataAndFinalizeGraph(t *testing.T) {
	dst, tin := target(t)
	m := New()
	h := confined(dst, m, tin)
	ctx := context.Background()

	rootID := "11111111-1111-4111-8111-111111111111"
	childID := "22222222-2222-4222-8222-222222222222"
	forkID := "33333333-3333-4333-8333-333333333333"

	childRes, err := m.WriteChild(ctx, h, tin, ir.WriteRequest{
		Mode:      ir.WriteNew,
		SessionID: childID,
		ParentID:  rootID,
		RootID:    rootID,
		Depth:     1,
		Edge:      ir.EdgeSpawned,
		Name:      "sdk-worker",
		Role:      "Design challenges SDK",
		TypeName:  "general",
		Header:    ir.Header{CWD: "/work/wt", Title: "SDK Worker", GitBranch: "feat/sdk", Created: time.Unix(t0, 0).UTC()},
		Items: []ir.Item{
			{Role: ir.RoleUser, Text: "Design SDK", Time: time.Unix(t0, 0).UTC()},
			{Role: ir.RoleAgent, Text: "SDK contract ready", Time: time.Unix(t0+1, 0).UTC()},
		},
	})
	if err != nil {
		t.Fatalf("WriteChild: %v", err)
	}
	forkRes, err := m.WriteChild(ctx, h, tin, ir.WriteRequest{
		Mode:      ir.WriteNew,
		SessionID: forkID,
		ParentID:  rootID,
		RootID:    rootID,
		Depth:     1,
		Edge:      ir.EdgeFork,
		Header:    ir.Header{CWD: "/work/main", Title: "Alt Fork", Created: time.Unix(t0, 0).UTC()},
		Items:     []ir.Item{{Role: ir.RoleUser, Text: "Try alternative"}},
	})
	if err != nil {
		t.Fatalf("WriteChild fork: %v", err)
	}
	_, err = m.Write(ctx, h, tin, ir.WriteRequest{
		Mode:      ir.WriteNew,
		SessionID: rootID,
		AddedDirs: []string{"/work/added"},
		Header:    ir.Header{CWD: "/work/main", Title: "Root Coordinator", Created: time.Unix(t0, 0).UTC()},
		Items:     []ir.Item{{Role: ir.RoleUser, Text: "Coordinate"}},
	})
	if err != nil {
		t.Fatalf("Write root: %v", err)
	}

	rootKey := agent.SessionKey{Agent: id, Session: agent.SessionID(rootID)}
	err = m.FinalizeGraph(ctx, h, tin, rootKey, []agent.WrittenChild{
		{
			SourceID: "local_child_1",
			TargetID: agent.SessionID(childID),
			ParentID: agent.SessionID(rootID),
			Edge:     ir.EdgeSpawned,
			Name:     "sdk-worker",
			Title:    "SDK Worker",
			Role:     "Design challenges SDK",
			TypeName: "general",
			CWD:      "/work/wt",
			Result:   childRes,
		},
		{
			SourceID: "local_fork_1",
			TargetID: agent.SessionID(forkID),
			ParentID: agent.SessionID(rootID),
			Edge:     ir.EdgeFork,
			Title:    "Alt Fork",
			CWD:      "/work/main",
			Result:   forkRes,
		},
	}, []ir.SharedArtifact{{Name: "handover.md", RelPath: "handover.md", Content: []byte("shared notes")}})
	if err != nil {
		t.Fatalf("FinalizeGraph: %v", err)
	}

	// Verify child DB has TrajectorySubagent source, parent_conversation_id, nesting_depth, subagent_spec.
	childDB := toGemini + "/antigravity-cli/conversations/" + childID + ".db"
	if got := rows(t, dst, childDB, "SELECT source FROM trajectory_meta")[0].Int("source"); got != pb.TrajectorySubagent {
		t.Fatalf("expected child source=%d, got %d", pb.TrajectorySubagent, got)
	}
	trBytes := rows(t, dst, childDB, "SELECT data FROM trajectory_metadata_blob")[0]["data"].([]byte)
	tr, err := pb.ReadTrajectory(trBytes)
	if err != nil || tr.ParentID != rootID || tr.RootID != rootID || tr.Nesting != 1 || tr.SubagentRole != "Design challenges SDK" {
		t.Fatalf("unexpected child trajectory: %+v err=%v", tr, err)
	}

	// Verify fork DB is top-level (no parent_conversation_id) with TrajectoryCLI.
	forkDB := toGemini + "/antigravity-cli/conversations/" + forkID + ".db"
	if got := rows(t, dst, forkDB, "SELECT source FROM trajectory_meta")[0].Int("source"); got != pb.TrajectoryCLI {
		t.Fatalf("expected fork source=%d, got %d", pb.TrajectoryCLI, got)
	}
	ftr, _ := pb.ReadTrajectory(rows(t, dst, forkDB, "SELECT data FROM trajectory_metadata_blob")[0]["data"].([]byte))
	if ftr.ParentID != "" {
		t.Fatalf("fork should not have parent_conversation_id, got %+v", ftr)
	}

	// Verify root addedDirs in Workspaces.
	rootDB := toGemini + "/antigravity-cli/conversations/" + rootID + ".db"
	rtr, _ := pb.ReadTrajectory(rows(t, dst, rootDB, "SELECT data FROM trajectory_metadata_blob")[0]["data"].([]byte))
	if len(rtr.Workspaces) != 2 || rtr.Workspaces[1] != "file:///work/added" {
		t.Fatalf("expected added dir workspace URI on root, got %+v", rtr.Workspaces)
	}

	// Verify sidecar JSON and no sidecar written for fork.
	sidecarPath := toGemini + "/antigravity-cli/brain/" + rootID + "/.system_generated/subagents/" + childID + ".json"
	sb, ok := dst.Get(sidecarPath)
	if !ok {
		t.Fatalf("missing subagent sidecar %s", sidecarPath)
	}
	var sc subagentSidecarJSON
	if err := json.Unmarshal(sb, &sc); err != nil || sc.ConversationID != childID || sc.State != "SUBAGENT_STATE_ALIVE" || sc.SubagentDescriptor.Role != "Design challenges SDK" {
		t.Fatalf("unexpected sidecar: %s (%v)", sb, err)
	}
	if _, ok := dst.Get(toGemini + "/antigravity-cli/brain/" + rootID + "/.system_generated/subagents/" + forkID + ".json"); ok {
		t.Fatal("fork should not get a subagent descriptor sidecar")
	}
	notePath := toGemini + "/hopsesh/antigravity/trees/" + rootID + "/notes/handover.md"
	if nb, ok := dst.Get(notePath); !ok || string(nb) != "shared notes" {
		t.Fatalf("missing or wrong shared note %s: %q", notePath, nb)
	}
}
