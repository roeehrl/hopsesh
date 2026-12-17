package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/clientapi"
	"github.com/roeehrl/hopsesh/internal/testkit"
)

func TestClientAPISessionGraphs(t *testing.T) {
	home := t.TempDir()
	testkit.Setenv(t, testkit.Env(home))
	if err := testkit.DemoHome(home); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(home, "git", "demo")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.ReposDir = filepath.Join(home, "git")
	a := New(cfg, all.Registry(), config.StateDir(), nil)
	t.Cleanup(func() { _ = a.Catalog.Close() })

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = a.ServeClient(ctx, inR, outW); _ = outW.Close() }()
	c := &clientConn{t: t, in: inW, lines: make(chan map[string]any, 64)}
	go func() {
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 1<<20), 16<<20)
		for sc.Scan() {
			var m map[string]any
			_ = json.Unmarshal(sc.Bytes(), &m)
			c.lines <- m
		}
	}()
	defer inW.Close()

	hello, _ := c.call(clientapi.MethodHello, clientapi.HelloParams{API: 1, Client: clientapi.Client{Name: "test"}})
	feats, _ := hello["features"].([]any)
	var hasFeature bool
	for _, f := range feats {
		if f == clientapi.FeatureSessionGraphs {
			hasFeature = true
		}
	}
	if !hasFeature {
		t.Fatalf("expected feature %q in hello features %v", clientapi.FeatureSessionGraphs, feats)
	}

	cat, _ := c.call(clientapi.MethodCatalog, clientapi.CatalogParams{Local: true})
	sessions, _ := cat["sessions"].([]any)
	var codexRef, claudeRef string
	subByTitle := map[string]float64{}
	for _, raw := range sessions {
		row := raw.(map[string]any)
		title, _ := row["title"].(string)
		sub, _ := row["subagents"].(float64)
		subByTitle[title] = sub
		agentID, _ := row["key"].(map[string]any)["agent"].(string)
		switch {
		case agentID == "codex" && title == "What is the codeword in notes.txt?":
			codexRef, _ = row["ref"].(string)
		case agentID == "claude" && title == "Find the codeword":
			claudeRef, _ = row["ref"].(string)
		}
	}
	if codexRef == "" || claudeRef == "" {
		t.Fatalf("expected Codex and Claude parent sessions in catalog: %v", sessions)
	}
	for _, title := range []string{"Find the codeword", "What is the codeword in notes.txt?"} {
		if subByTitle[title] < 1 {
			t.Fatalf("expected catalog session %q to count subagents >= 1, got %v", title, subByTitle[title])
		}
	}

	treeRes, _ := c.call(clientapi.MethodTree, clientapi.TreeParams{Session: codexRef, IncludeForks: true})
	if treeRes["error"] != nil {
		t.Fatalf("session.tree error: %v", treeRes)
	}
	nodes, _ := treeRes["nodes"].([]any)
	if len(nodes) != 2 {
		t.Fatalf("expected 2 nodes in Codex session tree, got %d: %v", len(nodes), treeRes)
	}
	childNode := nodes[1].(map[string]any)
	if childNode["edge"] != "subagent" || childNode["depth"] != float64(1) {
		t.Fatalf("unexpected child tree node: %v", childNode)
	}

	// Plan with default children (included) vs withChildren=false (root-only).
	planWith, _ := c.call(clientapi.MethodPlan, clientapi.PlanParams{Session: codexRef, Agent: "claude", Dir: repo})
	if planWith["error"] != nil {
		t.Fatalf("plan with children: %v", planWith)
	}
	graphMap, _ := planWith["graph"].(map[string]any)
	if graphMap == nil || len(graphMap["nodes"].([]any)) != 2 {
		t.Fatalf("expected 2-node plan graph, got %v", planWith["graph"])
	}
	_, _ = c.call(clientapi.MethodCancel, clientapi.ApplyParams{Plan: planWith["id"].(string)})

	fVal := false
	planRootOnly, _ := c.call(clientapi.MethodPlan, clientapi.PlanParams{Session: codexRef, Agent: "claude", Dir: repo, WithChildren: &fVal})
	if planRootOnly["error"] != nil {
		t.Fatalf("plan root-only: %v", planRootOnly)
	}
	if planRootOnly["graph"] != nil {
		t.Fatalf("expected nil plan.graph for root-only transfer, got %v", planRootOnly["graph"])
	}
	_, _ = c.call(clientapi.MethodCancel, clientapi.ApplyParams{Plan: planRootOnly["id"].(string)})

	// Re-plan with children, apply, check Receipt.Graph, and test session.unblockTree (release + restore).
	planApply, _ := c.call(clientapi.MethodPlan, clientapi.PlanParams{Session: codexRef, Agent: "claude", Dir: repo})
	if planApply["error"] != nil {
		t.Fatalf("planApply: %v", planApply)
	}
	receipt, _ := c.call(clientapi.MethodApply, clientapi.ApplyParams{Plan: planApply["id"].(string)})
	if receipt["error"] != nil {
		t.Fatalf("apply error: %v", receipt)
	}
	rg, _ := receipt["graph"].(map[string]any)
	if rg == nil || len(rg["nodes"].([]any)) != 2 {
		t.Fatalf("expected 2 nodes in receipt.graph, got %v", receipt["graph"])
	}

	unblock, _ := c.call(clientapi.MethodUnblockTree, clientapi.UnblockTreeParams{Session: codexRef})
	if unblock["error"] != nil {
		t.Fatalf("unblockTree release error: %v", unblock)
	}
	released, _ := unblock["released"].([]any)
	if len(released) < 2 {
		t.Fatalf("expected >= 2 released keys in tree unblock, got %v", released)
	}
	restore, _ := c.call(clientapi.MethodUnblockTree, clientapi.UnblockTreeParams{Session: codexRef, Restore: true})
	if restore["error"] != nil {
		t.Fatalf("unblockTree restore error: %v", restore)
	}
	restored, _ := restore["restored"].([]any)
	if len(restored) < 2 {
		t.Fatalf("expected >= 2 restored keys in tree block restore, got %v", restored)
	}

	undone, _ := c.call(clientapi.MethodUndo, clientapi.UndoParams{Journal: receipt["journal"].(string)})
	if undone["error"] != nil {
		t.Fatalf("undo error: %v", undone)
	}

	// Simulate an open Claude child session record to verify live blocker notes and SkipLive handling.
	claudeTree, _ := c.call(clientapi.MethodTree, clientapi.TreeParams{Session: claudeRef})
	claudeNodes, _ := claudeTree["nodes"].([]any)
	if len(claudeNodes) < 2 {
		t.Fatalf("expected Claude session tree to have child node, got %v", claudeTree)
	}
	claudeChildID := claudeNodes[1].(map[string]any)["id"].(string)
	sessDir := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatal(err)
	}
	pid := os.Getpid()
	sessRec := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"kind":"interactive","entrypoint":"cli","status":"idle"}`, pid, claudeChildID)
	if err := os.WriteFile(filepath.Join(sessDir, fmt.Sprintf("%d.json", pid)), []byte(sessRec), 0o600); err != nil {
		t.Fatal(err)
	}

	planLive, _ := c.call(clientapi.MethodPlan, clientapi.PlanParams{Session: claudeRef, Agent: "codex", Dir: repo})
	if planLive["error"] != nil {
		t.Fatalf("planLive error: %v", planLive)
	}
	notes, _ := planLive["notes"].([]any)
	var gotSkipAction bool
	for _, rawNote := range notes {
		n := rawNote.(map[string]any)
		rawActs, _ := n["actions"].([]any)
		for _, rawAct := range rawActs {
			act := rawAct.(map[string]any)
			if pMap, ok := act["params"].(map[string]any); ok && pMap["skipLive"] == true {
				gotSkipAction = true
			}
		}
	}
	if !gotSkipAction {
		t.Fatalf("expected Skip open sub-sessions action in live blocker notes: %v", notes)
	}
	_, _ = c.call(clientapi.MethodCancel, clientapi.ApplyParams{Plan: planLive["id"].(string)})

	planSkip, _ := c.call(clientapi.MethodPlan, clientapi.PlanParams{Session: claudeRef, Agent: "codex", Dir: repo, SkipLive: true})
	if planSkip["error"] != nil {
		t.Fatalf("planSkip error: %v", planSkip)
	}
	if bl, _ := planSkip["blockers"].([]any); len(bl) != 0 {
		t.Fatalf("expected 0 blockers with skipLive=true, got %v", bl)
	}
	skipGraph := planSkip["graph"].(map[string]any)["nodes"].([]any)
	if !slices.ContainsFunc(skipGraph, func(x any) bool {
		m := x.(map[string]any)
		return m["sourceId"] == claudeChildID && m["skipped"] == true
	}) {
		t.Fatalf("expected skipped=true child node in planSkip graph: %v", skipGraph)
	}
}
