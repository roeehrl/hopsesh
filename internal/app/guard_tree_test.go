package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func TestReleaseTreeAndRestoreTreeBlock(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	a := &App{Cfg: config.Defaults(), StateDir: t.TempDir()}

	rootPath := filepath.Join(dir, "root.jsonl")
	child1Path := filepath.Join(dir, "child1.jsonl")
	child2Path := filepath.Join(dir, "child2.jsonl")

	rootKey := agent.SessionKey{Agent: "claude", Session: "root-1"}
	child1Key := agent.SessionKey{Agent: "claude", Session: "child-1"}
	child2Key := agent.SessionKey{Agent: "claude", Session: "child-2"}

	// Create child2 with a real native lineage receipt marking it departed (not even listed as a top-level entry).
	osfs := host.LocalFS()
	if err := osfs.WriteFile(child2Path, []byte(`{}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c2Lin := lineage.New("fam-c2")
	src2 := c2Lin.Upsert(lineage.Replica{Endpoint: "ep-1", Key: child2Key, Location: "mac", Time: time.Unix(100, 0)})
	dst2 := c2Lin.Upsert(lineage.Replica{Endpoint: "ep-1", Key: agent.SessionKey{Agent: "antigravity", Session: "agy-c2"}, Location: "mac", Time: time.Unix(101, 0)})
	if err := c2Lin.AppendHop(lineage.Hop{ID: "op-tree-1", Time: time.Unix(102, 0), From: src2, To: dst2, Kind: lineage.HopContinue, Notify: true}); err != nil {
		t.Fatal(err)
	}
	if err := osfs.WriteFile(lineage.PathFor(child2Path), c2Lin.Encode(), 0o600); err != nil {
		t.Fatal(err)
	}

	tm := lineage.NewTree(lineage.TreeIDForFamily("fam-root"), "fam-root")
	tm.UpsertNode(lineage.TreeNode{NodeFamily: "fam-c2", ParentFamily: "fam-root"})
	tm.UpsertReplica("fam-c2", lineage.TreeReplica{Endpoint: "ep-1", Key: child2Key, Path: child2Path})
	if err := osfs.WriteFile(lineage.TreePathFor(rootPath), tm.Encode(), 0o600); err != nil {
		t.Fatal(err)
	}

	localName := LocalName()
	inv := &Inventory{
		Machines: []*Machine{{
			Name:  localName,
			Local: true,
			host:  &host.Machine{Name: localName, Local: true, Facts: host.Facts{Endpoint: "ep-1"}},
		}},
		Entries: []Entry{
			{
				Machine:   localName,
				Session:   agent.Summary{Key: rootKey, Path: rootPath, Title: "Root"},
				Departure: &MovementNotice{Operation: "op-tree-1", Status: "continued"},
			},
			{
				Machine:   localName,
				Session:   agent.Summary{Key: child1Key, Path: child1Path, Title: "Child 1"},
				Departure: &MovementNotice{Operation: "op-tree-1", Status: "continued"},
			},
		},
	}
	// Populate child1 in TreeManifest too so collectTreeTargets finds both children even without GraphDiscoverer.
	tm.UpsertNode(lineage.TreeNode{NodeFamily: "fam-c1", ParentFamily: "fam-root"})
	tm.UpsertReplica("fam-c1", lineage.TreeReplica{Endpoint: "ep-1", Key: child1Key, Path: child1Path})
	if err := osfs.WriteFile(lineage.TreePathFor(rootPath), tm.Encode(), 0o600); err != nil {
		t.Fatal(err)
	}

	released, err := a.ReleaseTree(ctx, inv, inv.Entries[0])
	if err != nil {
		t.Fatalf("ReleaseTree: %v", err)
	}
	if len(released) != 3 {
		t.Fatalf("expected 3 released keys (root + child1 + child2), got %+v", released)
	}
	for _, k := range []agent.SessionKey{rootKey, child1Key, child2Key} {
		if !a.Released(k, "op-tree-1") {
			t.Fatalf("expected %s to be released", k)
		}
	}

	restored, err := a.RestoreTreeBlock(ctx, inv, inv.Entries[0])
	if err != nil {
		t.Fatalf("RestoreTreeBlock: %v", err)
	}
	if len(restored) != 3 {
		t.Fatalf("expected 3 restored keys, got %+v", restored)
	}
	for _, k := range []agent.SessionKey{rootKey, child1Key, child2Key} {
		if a.Released(k, "op-tree-1") {
			t.Fatalf("expected %s block restored", k)
		}
	}
}
