package lineage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// TreeSuffix is appended to a root session's main path to hold its portable tree manifest.
// Intentionally distinct from Suffix (".hopsesh.json") so per-session journal recovery
// and lineage compensation do not mistake tree indexes for single-session Manifests.
const TreeSuffix = ".hopsesh-tree.json"

// TreeFormat identifies the schema of a TreeManifest file.
const TreeFormat = "tree/1"

// TreeReplica locates one materialized copy of a logical node inside a TreeManifest.
type TreeReplica struct {
	Endpoint   string            `json:"endpoint"`
	Binding    string            `json:"binding,omitempty"`
	Key        agent.SessionKey  `json:"key"`
	Path       string            `json:"path,omitempty"`
	CWD        string            `json:"cwd,omitempty"`
	Line       string            `json:"line,omitempty"`
	UpdatedAt  time.Time         `json:"updatedAt,omitempty"`
	ReplacedBy *agent.SessionKey `json:"replacedBy,omitempty"`
}

// TreeNode binds one logical session (root, subagent, side-session, or fork) across
// agent transfers via its stable per-node lineage family and realized replicas.
type TreeNode struct {
	NodeFamily   string        `json:"nodeFamily"`
	ParentFamily string        `json:"parentFamily,omitempty"`
	Edge         ir.EdgeKind   `json:"edge,omitempty"`
	Name         string        `json:"name,omitempty"`
	Title        string        `json:"title,omitempty"`
	Role         string        `json:"role,omitempty"`
	TypeName     string        `json:"typeName,omitempty"`
	DesktopID    string        `json:"desktopId,omitempty"`
	Replicas     []TreeReplica `json:"replicas,omitempty"`
}

// TreeManifest binds a session tree's logical nodes and replicas beside a root session
// so round-trips synchronize deltas per node and skip unchanged children.
type TreeManifest struct {
	sizeLimit  int
	Format     string     `json:"hopseshTree"`
	TreeID     string     `json:"treeId"`
	RootFamily string     `json:"rootFamily"`
	UpdatedAt  time.Time  `json:"updatedAt,omitempty"`
	Nodes      []TreeNode `json:"nodes"`
}

// TreeIDForFamily derives a deterministic TreeID from a root session's lineage family.
func TreeIDForFamily(rootFamily string) string {
	return hash([]string{"tree", rootFamily})
}

// TreePathFor returns the tree manifest path beside a root session's main path.
func TreePathFor(rootMain string) string {
	return rootMain + TreeSuffix
}

// NewTree initializes an empty TreeManifest for rootFamily.
func NewTree(treeID, rootFamily string) *TreeManifest {
	if treeID == "" && rootFamily != "" {
		treeID = TreeIDForFamily(rootFamily)
	}
	return &TreeManifest{
		Format:     TreeFormat,
		TreeID:     treeID,
		RootFamily: rootFamily,
	}
}

// ReadTree reads and validates the TreeManifest beside rootMain, returning (nil, nil) when absent.
func ReadTree(fsys agent.FS, rootMain string, limits ...ir.Limits) (*TreeManifest, error) {
	if fsys == nil || rootMain == "" {
		return nil, nil
	}
	l := ir.DefaultLimits()
	if len(limits) > 0 {
		l = limits[0].Normalize()
	}
	p := TreePathFor(rootMain)
	if stat, err := fsys.Stat(p); err == nil && stat.Size() > l.LineageBytes {
		return nil, ledgerSizeError(l.LineageBytes, stat.Size())
	}
	b, err := fsys.ReadFile(p, l.LineageBytes)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseTree(b, l)
}

// ParseTree decodes and validates a TreeManifest JSON payload.
func ParseTree(b []byte, limits ...ir.Limits) (*TreeManifest, error) {
	l := ir.DefaultLimits()
	if len(limits) > 0 {
		l = limits[0].Normalize()
	}
	if int64(len(b)) > l.LineageBytes {
		return nil, ledgerSizeError(l.LineageBytes, int64(len(b)))
	}
	t := new(TreeManifest)
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(t); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("tree lineage has trailing JSON")
	}
	t.sizeLimit = int(l.LineageBytes)
	if err := t.Validate(); err != nil {
		return nil, err
	}
	return t, nil
}

// Clone returns a deep copy of the TreeManifest.
func (t *TreeManifest) Clone() *TreeManifest {
	if t == nil {
		return nil
	}
	b, _ := json.Marshal(t)
	var out TreeManifest
	_ = json.Unmarshal(b, &out)
	out.sizeLimit = t.sizeLimit
	return &out
}

// Encode serializes the TreeManifest as compact single-line JSON terminated with '\n'.
func (t *TreeManifest) Encode() []byte {
	b, _ := json.Marshal(t)
	return append(b, '\n')
}

// Validate verifies structural invariants on t.
func (t *TreeManifest) Validate() error {
	if t == nil {
		return fmt.Errorf("nil tree manifest")
	}
	if t.Format != TreeFormat {
		return fmt.Errorf("tree format %q is not %q", t.Format, TreeFormat)
	}
	if t.TreeID == "" || t.RootFamily == "" {
		return fmt.Errorf("tree lineage requires treeId and rootFamily")
	}
	if len(t.Nodes) > 10000 {
		return fmt.Errorf("tree lineage exceeds node limits")
	}
	seenNodes := make(map[string]bool, len(t.Nodes))
	for _, n := range t.Nodes {
		if n.NodeFamily == "" || seenNodes[n.NodeFamily] {
			return fmt.Errorf("empty or duplicate tree node family %q", n.NodeFamily)
		}
		seenNodes[n.NodeFamily] = true
		seenReps := make(map[string]bool, len(n.Replicas))
		for _, r := range n.Replicas {
			if r.Endpoint == "" || r.Key.Agent == "" || r.Key.Session == "" {
				return fmt.Errorf("invalid tree replica on node %s", n.NodeFamily)
			}
			rk := replicaMapKey(r.Endpoint, r.Binding, r.Key)
			if seenReps[rk] {
				return fmt.Errorf("duplicate tree replica %s on node %s", r.Key, n.NodeFamily)
			}
			seenReps[rk] = true
		}
	}
	return nil
}

// Merge unions another TreeManifest from the same logical tree into t.
func (t *TreeManifest) Merge(o *TreeManifest) error {
	if o == nil {
		return nil
	}
	if err := o.Validate(); err != nil {
		return err
	}
	if t.TreeID != o.TreeID {
		return fmt.Errorf("unrelated tree identities %q and %q", t.TreeID, o.TreeID)
	}
	if t.RootFamily != o.RootFamily {
		return fmt.Errorf("unrelated tree root families %q and %q", t.RootFamily, o.RootFamily)
	}
	next := t.Clone()
	for _, on := range o.Nodes {
		next.UpsertNode(on)
		for _, r := range on.Replicas {
			next.upsertMergedReplica(on.NodeFamily, r)
		}
	}
	if o.UpdatedAt.After(next.UpdatedAt) {
		next.UpdatedAt = o.UpdatedAt
	}
	if err := next.Validate(); err != nil {
		return err
	}
	*t = *next
	return nil
}

// UpsertNode adds or updates metadata for a logical node while keeping existing replicas.
func (t *TreeManifest) UpsertNode(n TreeNode) {
	for i := range t.Nodes {
		if t.Nodes[i].NodeFamily != n.NodeFamily {
			continue
		}
		if n.ParentFamily != "" {
			t.Nodes[i].ParentFamily = n.ParentFamily
		}
		if n.Edge != "" {
			t.Nodes[i].Edge = n.Edge
		}
		if n.Name != "" {
			t.Nodes[i].Name = n.Name
		}
		if n.Title != "" {
			t.Nodes[i].Title = n.Title
		}
		if n.Role != "" {
			t.Nodes[i].Role = n.Role
		}
		if n.TypeName != "" {
			t.Nodes[i].TypeName = n.TypeName
		}
		if n.DesktopID != "" {
			t.Nodes[i].DesktopID = n.DesktopID
		}
		return
	}
	cp := n
	cp.Replicas = slices.Clone(n.Replicas)
	t.Nodes = append(t.Nodes, cp)
}

// UpsertReplica records or updates a replica for nodeFamily.
func (t *TreeManifest) UpsertReplica(nodeFamily string, r TreeReplica) {
	for i := range t.Nodes {
		if t.Nodes[i].NodeFamily != nodeFamily {
			continue
		}
		for j := range t.Nodes[i].Replicas {
			cur := &t.Nodes[i].Replicas[j]
			if cur.Endpoint == r.Endpoint && cur.Binding == r.Binding && cur.Key == r.Key {
				if r.Path != "" {
					cur.Path = r.Path
				}
				if r.CWD != "" {
					cur.CWD = r.CWD
				}
				if r.Line != "" {
					cur.Line = r.Line
				}
				if !r.UpdatedAt.IsZero() && r.UpdatedAt.After(cur.UpdatedAt) {
					cur.UpdatedAt = r.UpdatedAt
				}
				if r.ReplacedBy != nil {
					rep := *r.ReplacedBy
					cur.ReplacedBy = &rep
				}
				return
			}
		}
		cp := r
		if r.ReplacedBy != nil {
			rep := *r.ReplacedBy
			cp.ReplacedBy = &rep
		}
		t.Nodes[i].Replicas = append(t.Nodes[i].Replicas, cp)
		return
	}
	t.UpsertNode(TreeNode{NodeFamily: nodeFamily, Replicas: []TreeReplica{r}})
}

func (t *TreeManifest) upsertMergedReplica(nodeFamily string, r TreeReplica) {
	for i := range t.Nodes {
		if t.Nodes[i].NodeFamily != nodeFamily {
			continue
		}
		for j := range t.Nodes[i].Replicas {
			cur := &t.Nodes[i].Replicas[j]
			if replicaMapKey(cur.Endpoint, cur.Binding, cur.Key) != replicaMapKey(r.Endpoint, r.Binding, r.Key) {
				continue
			}
			if r.UpdatedAt.After(cur.UpdatedAt) {
				if r.Path != "" {
					cur.Path = r.Path
				}
				if r.CWD != "" {
					cur.CWD = r.CWD
				}
				if r.Line != "" {
					cur.Line = r.Line
				}
				cur.UpdatedAt = r.UpdatedAt
			} else {
				if cur.Path == "" {
					cur.Path = r.Path
				}
				if cur.CWD == "" {
					cur.CWD = r.CWD
				}
				if cur.Line == "" {
					cur.Line = r.Line
				}
			}
			if cur.ReplacedBy == nil && r.ReplacedBy != nil {
				rep := *r.ReplacedBy
				cur.ReplacedBy = &rep
			}
			return
		}
	}
	t.UpsertReplica(nodeFamily, r)
}

// MarkReplaced marks oldKey on (endpoint, binding) as superseded by replacementKey.
func (t *TreeManifest) MarkReplaced(nodeFamily, endpoint, binding string, oldKey, replacementKey agent.SessionKey) {
	if t == nil {
		return
	}
	for i := range t.Nodes {
		if nodeFamily != "" && t.Nodes[i].NodeFamily != nodeFamily {
			continue
		}
		for j := range t.Nodes[i].Replicas {
			cur := &t.Nodes[i].Replicas[j]
			if cur.Endpoint == endpoint && cur.Binding == binding && cur.Key == oldKey {
				rep := replacementKey
				cur.ReplacedBy = &rep
			}
		}
	}
}

// FindNodeByFamily returns a pointer into t.Nodes for family, if present.
func (t *TreeManifest) FindNodeByFamily(family string) (*TreeNode, bool) {
	if t == nil || family == "" {
		return nil, false
	}
	for i := range t.Nodes {
		if t.Nodes[i].NodeFamily == family {
			return &t.Nodes[i], true
		}
	}
	return nil, false
}

// FindNodeByKey finds the node containing a replica matching (endpoint, binding, key),
// falling back to an empty-binding match on the same endpoint when binding is omitted.
func (t *TreeManifest) FindNodeByKey(endpoint, binding string, key agent.SessionKey) (*TreeNode, bool) {
	if t == nil || key.Agent == "" || key.Session == "" {
		return nil, false
	}
	for i := range t.Nodes {
		for _, r := range t.Nodes[i].Replicas {
			if r.Endpoint == endpoint && r.Binding == binding && r.Key == key {
				return &t.Nodes[i], true
			}
		}
	}
	for i := range t.Nodes {
		for _, r := range t.Nodes[i].Replicas {
			if (endpoint == "" || r.Endpoint == endpoint) && r.Key == key {
				return &t.Nodes[i], true
			}
		}
	}
	return nil, false
}

// FindActiveReplica finds the latest non-replaced replica for nodeFamily matching the
// target endpoint/binding/agent/profile. When line is non-empty, replicas on that line are
// preferred so forked siblings do not collide with the active branch.
func (t *TreeManifest) FindActiveReplica(nodeFamily, endpoint, binding string, agentID agent.ID, profile, line string) (TreeReplica, bool) {
	n, ok := t.FindNodeByFamily(nodeFamily)
	if !ok {
		return TreeReplica{}, false
	}
	var best TreeReplica
	bestLineMatch := false
	found := false
	for _, r := range n.Replicas {
		if r.ReplacedBy != nil {
			continue
		}
		if r.Endpoint != endpoint || r.Binding != binding {
			continue
		}
		if r.Key.Agent != agentID || r.Key.Profile != profile {
			continue
		}
		lineMatch := line != "" && r.Line == line
		if line != "" && r.Line != "" && r.Line != line {
			continue
		}
		if !found || (lineMatch && !bestLineMatch) || (lineMatch == bestLineMatch && r.UpdatedAt.After(best.UpdatedAt)) {
			best = r
			bestLineMatch = lineMatch
			found = true
		}
	}
	return best, found
}

func replicaMapKey(endpoint, binding string, key agent.SessionKey) string {
	return endpoint + "\x00" + binding + "\x00" + string(key.Agent) + "\x00" + key.Profile + "\x00" + string(key.Session)
}
