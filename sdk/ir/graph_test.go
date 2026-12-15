package ir

import (
	"strings"
	"testing"
	"time"
)

func TestSessionGraphOrderingAndValidation(t *testing.T) {
	g := SessionGraph{
		RootID: "root",
		Nodes: []SessionNode{
			{ID: "grandchild", ParentID: "child-a", RootID: "root", Edge: EdgeSubagent, Depth: 2},
			{ID: "child-a", ParentID: "root", RootID: "root", Edge: EdgeSpawned, Depth: 1},
			{ID: "root", RootID: "root", Depth: 0},
			{ID: "fork-1", ParentID: "root", RootID: "root", Edge: EdgeFork, Depth: 1},
		},
	}
	rf, err := g.TopologicalRootFirst()
	if err != nil {
		t.Fatal(err)
	}
	if len(rf) != 4 || rf[0].ID != "root" || rf[3].ID != "grandchild" {
		t.Fatalf("unexpected root-first order: %+v", rf)
	}
	cf, err := g.TopologicalChildrenFirst()
	if err != nil {
		t.Fatal(err)
	}
	if cf[0].ID != "grandchild" || cf[len(cf)-1].ID != "root" {
		t.Fatalf("unexpected children-first order: %+v", cf)
	}

	// Cycle check.
	cyclic := SessionGraph{
		RootID: "root",
		Nodes: []SessionNode{
			{ID: "root"},
			{ID: "a", ParentID: "b"},
			{ID: "b", ParentID: "a"},
		},
	}
	if err := cyclic.Validate(); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("expected cycle error, got %v", err)
	}
}

func TestNotificationNodeID(t *testing.T) {
	a := []Node{{
		Kind: KindNotification, Actor: User, Time: time.Unix(1, 0), Text: "done",
		Peer: &PeerMessage{FromID: "local_1", FromName: "arch", Kind: "peer"},
	}}
	b := []Node{{
		Kind: KindNotification, Actor: User, Time: time.Unix(99, 0), Text: "done",
		Peer: &PeerMessage{FromID: "local_1", FromName: "arch", Kind: "peer"},
	}}
	c := []Node{{
		Kind: KindNotification, Actor: User, Time: time.Unix(99, 0), Text: "done",
		Peer: &PeerMessage{FromID: "local_2", FromName: "design", Kind: "peer"},
	}}
	Chain(a, "")
	Chain(b, "")
	Chain(c, "")
	if a[0].ID != b[0].ID {
		t.Fatal("notification IDs should ignore timestamps")
	}
	if a[0].ID == c[0].ID {
		t.Fatal("different notification sender must change ID")
	}
}
