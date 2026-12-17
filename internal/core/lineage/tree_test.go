package lineage

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

type testOSFS struct{}

func (testOSFS) Stat(p string) (fs.FileInfo, error)     { return os.Stat(p) }
func (testOSFS) ReadDir(p string) ([]fs.FileInfo, error) { return nil, nil }
func (testOSFS) Open(p string) (agent.File, error)       { return os.Open(p) }
func (testOSFS) RealPath(p string) (string, error)       { return filepath.EvalSymlinks(p) }
func (testOSFS) ReadFile(p string, limit int64) ([]byte, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if limit > 0 && int64(len(b)) > limit {
		return nil, ErrTooLarge
	}
	return b, nil
}
func (testOSFS) WriteFile(p string, b []byte, perm fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, b, perm)
}
func (testOSFS) Append(string, []byte, agent.AppendOptions) error { return nil }
func (testOSFS) Rename(from, to string) error                     { return os.Rename(from, to) }

func TestManifestTreeIDBackwardCompatibilityAndPack(t *testing.T) {
	// Legacy lineage/5 without treeId must parse cleanly.
	legacy := New("fam-1")
	rawLegacy, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rawLegacy), "treeId") {
		t.Fatalf("empty TreeID should be omitted: %s", rawLegacy)
	}
	parsedLegacy, err := Parse(rawLegacy)
	if err != nil {
		t.Fatalf("Parse legacy: %v", err)
	}
	if parsedLegacy.TreeID != "" {
		t.Fatalf("expected empty TreeID, got %q", parsedLegacy.TreeID)
	}

	// Populated TreeID must survive Encode (pack), Parse (unpack), Outline, ForBranch, and Merge.
	m := New("fam-2")
	m.TreeID = TreeIDForFamily("fam-2")
	rep := m.Upsert(Replica{
		Endpoint: "ep-1",
		Key:      agent.SessionKey{Agent: "claude", Session: "s1"},
		Time:     time.Unix(100, 0).UTC(),
	})
	seg := ir.Segment{
		Cursor: ir.Cursor{Head: "h1", Offset: 10},
		Nodes: []ir.Node{{
			ID:     "n1",
			Kind:   ir.KindMessage,
			Actor:  ir.User,
			Text:   "hello",
			Native: &ir.Native{Anchor: "a1"},
		}},
	}
	if _, err := m.Observe(rep, &seg); err != nil {
		t.Fatal(err)
	}

	encoded := m.Encode()
	if !bytes.Contains(encoded, []byte(`"treeId"`)) {
		t.Fatalf("packed encode dropped treeId: %s", encoded)
	}
	unpacked, err := Parse(encoded)
	if err != nil {
		t.Fatalf("Parse packed: %v", err)
	}
	if unpacked.TreeID != m.TreeID {
		t.Fatalf("unpacked TreeID = %q, want %q", unpacked.TreeID, m.TreeID)
	}
	if got := unpacked.Outline().TreeID; got != m.TreeID {
		t.Fatalf("Outline().TreeID = %q, want %q", got, m.TreeID)
	}
	if got := unpacked.ForBranch(m.Branch).TreeID; got != m.TreeID {
		t.Fatalf("ForBranch().TreeID = %q, want %q", got, m.TreeID)
	}

	// Merge without TreeID adopts incoming TreeID.
	dst := New("fam-2")
	if err := dst.Merge(unpacked); err != nil {
		t.Fatalf("Merge: %v", err)
	}
	if dst.TreeID != m.TreeID {
		t.Fatalf("merged TreeID = %q, want %q", dst.TreeID, m.TreeID)
	}
}

func TestTreeManifestRoundTripMergeAndRollover(t *testing.T) {
	if strings.HasSuffix(TreeSuffix, Suffix) {
		t.Fatalf("TreeSuffix %q must not end with Suffix %q", TreeSuffix, Suffix)
	}

	fsys := testOSFS{}
	rootPath := filepath.Join(t.TempDir(), "root.jsonl")
	if got, err := ReadTree(fsys, rootPath); err != nil || got != nil {
		t.Fatalf("missing ReadTree = (%v, %v), want (nil, nil)", got, err)
	}

	treeID := TreeIDForFamily("root-fam")
	tm := NewTree(treeID, "root-fam")
	t0 := time.Unix(1000, 0).UTC()
	t1 := time.Unix(2000, 0).UTC()

	tm.UpsertNode(TreeNode{
		NodeFamily: "root-fam",
		Title:      "Root",
	})
	tm.UpsertNode(TreeNode{
		NodeFamily:   "child-fam",
		ParentFamily: "root-fam",
		Edge:         ir.EdgeSubagent,
		Role:         "worker",
		TypeName:     "research",
	})
	oldAgyKey := agent.SessionKey{Agent: "antigravity", Session: "agy-old"}
	newAgyKey := agent.SessionKey{Agent: "antigravity", Session: "agy-new"}
	tm.UpsertReplica("child-fam", TreeReplica{
		Endpoint:  "mac-1",
		Key:       agent.SessionKey{Agent: "claude", Session: "c-child"},
		Path:      "/p/c-child.jsonl",
		CWD:       "/repo",
		Line:      "line-1",
		UpdatedAt: t0,
	})
	tm.UpsertReplica("child-fam", TreeReplica{
		Endpoint:  "mac-1",
		Key:       oldAgyKey,
		Path:      "/g/agy-old.pb",
		CWD:       "/repo",
		Line:      "line-1",
		UpdatedAt: t0,
	})
	tm.UpdatedAt = t0

	if err := fsys.WriteFile(TreePathFor(rootPath), tm.Encode(), 0o600); err != nil {
		t.Fatal(err)
	}
	readBack, err := ReadTree(fsys, rootPath)
	if err != nil {
		t.Fatalf("ReadTree: %v", err)
	}
	if readBack.TreeID != treeID || len(readBack.Nodes) != 2 {
		t.Fatalf("unexpected readBack: %+v", readBack)
	}

	// Concurrent tree side rolls over agy-old -> agy-new and updates child title.
	remote := readBack.Clone()
	remote.UpsertNode(TreeNode{NodeFamily: "child-fam", Title: "Worker renamed"})
	remote.MarkReplaced("child-fam", "mac-1", "", oldAgyKey, newAgyKey)
	remote.UpsertReplica("child-fam", TreeReplica{
		Endpoint:  "mac-1",
		Key:       newAgyKey,
		Path:      "/g/agy-new.pb",
		CWD:       "/repo",
		Line:      "line-1",
		UpdatedAt: t1,
	})
	remote.UpdatedAt = t1

	if err := readBack.Merge(remote); err != nil {
		t.Fatalf("TreeManifest.Merge: %v", err)
	}
	if node, ok := readBack.FindNodeByKey("mac-1", "", oldAgyKey); !ok || node.Title != "Worker renamed" {
		t.Fatalf("FindNodeByKey = (%+v, %v)", node, ok)
	}
	active, ok := readBack.FindActiveReplica("child-fam", "mac-1", "", "antigravity", "", "line-1")
	if !ok || active.Key != newAgyKey {
		t.Fatalf("FindActiveReplica = (%+v, %v), want %+v", active, ok, newAgyKey)
	}
	// Fork line filter should exclude line-1 replica when requesting line-2.
	if forkRep, ok := readBack.FindActiveReplica("child-fam", "mac-1", "", "antigravity", "", "line-2"); ok {
		t.Fatalf("expected no active replica on line-2, got %+v", forkRep)
	}
}
