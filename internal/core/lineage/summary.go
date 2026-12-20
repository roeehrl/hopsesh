package lineage

import "github.com/roeehrl/hopsesh/sdk/ir"

// Summary is a manifest without its revision and state lists, which grow with every
// message and can run to megabytes for one long session. It keeps the family, branches,
// replicas and hops (where the session has been) and counts what it leaves out. Command
// output uses it unless the full manifest is asked for (hopsesh ls --lineage).
type Summary struct {
	Format         string         `json:"hopsesh"`
	Family         string         `json:"family"`
	TreeID         string         `json:"treeId,omitempty"`
	Branch         string         `json:"branch"`
	Branches       []Branch       `json:"branches"`
	Replicas       []Replica      `json:"replicas"`
	Hops           []Hop          `json:"hops"`
	Compensations  []Compensation `json:"compensations,omitempty"`
	Cleanups       []Cleanup      `json:"cleanups,omitempty"`
	RevisionCount  int            `json:"revisionCount"`
	StateCount     int            `json:"stateCount"`
	LatestRevision ir.NodeID      `json:"latestRevision,omitempty"` // the revision recorded last
}

// Summary returns m without its revision and state lists (nil for a nil manifest).
func (m *Manifest) Summary() *Summary {
	if m == nil {
		return nil
	}
	s := &Summary{Format: m.Format, Family: m.Family, TreeID: m.TreeID, Branch: m.Branch,
		Branches: m.Branches, Replicas: m.Replicas, Hops: m.Hops, Compensations: m.Compensations,
		Cleanups: m.Cleanups, RevisionCount: len(m.Revisions), StateCount: len(m.States)}
	if n := len(m.Revisions); n > 0 {
		s.LatestRevision = m.Revisions[n-1].ID
	}
	return s
}
