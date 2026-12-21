package app

import (
	"errors"
	"fmt"
	"strings"

	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// StrayLineage is a hopsesh file (lineage or tree) found beside a transcript the agent has
// moved away, and what the scan did with it.
type StrayLineage struct {
	Session agent.SessionID `json:"session"`
	Path    string          `json:"path"`
	Moved   string          `json:"moved,omitempty"`   // where the scan moved it
	Journal string          `json:"journal,omitempty"` // the journal of that move
	Problem string          `json:"problem,omitempty"` // why it was left where it is
	// Gone: the session's transcript was deleted; hopsesh cleanup offers the files.
	Gone bool `json:"gone,omitempty"`
}

// relocateStrays moves each stray hopsesh file to where the module says it belongs, beside
// the session's transcript now, before the scan reads lineage: the session keeps its
// family, its hops and its old-copy returns. Claude Code moves a transcript to another
// project folder when its session changes working folder; hopsesh's files are its own and
// go with it. A file is only moved when it names that session, and never over another;
// each move is journaled, so Activity can undo it. Snapshots are read only.
func (a *App) relocateStrays(hm *host.Machine, fsys host.FS, spec agent.Spec, in agent.Install, strays []agent.StrayFile, limits ir.Limits) []StrayLineage {
	var (
		out []StrayLineage
		j   *journal.Journal
	)
	for _, s := range strays {
		r := StrayLineage{Session: s.Session, Path: s.Path, Problem: s.Why, Gone: s.Gone}
		out = append(out, r)
		if s.Want == "" {
			continue
		}
		if hm.IsSnapshot() {
			out[len(out)-1].Problem = "it belongs beside " + s.Want + " (a snapshot is not changed)"
			continue
		}
		if err := strayNames(fsys, s, spec.ID, limits); err != nil {
			out[len(out)-1].Problem = err.Error()
			continue
		}
		if j == nil {
			var err error
			if j, err = journal.New(a.StateDir, journal.KindRelocate, fmt.Sprintf("move hopsesh's lineage after %s transcripts its agent moved on %s", spec.Name, hm.Name)); err != nil {
				out[len(out)-1].Problem = err.Error()
				j = nil
				continue
			}
		}
		j.AddKey(agent.SessionKey{Agent: spec.ID, Profile: in.ProfileID(), Session: s.Session})
		if err := j.Rename(fsys, hm.Name, s.Path, s.Want); err != nil {
			out[len(out)-1].Problem = err.Error()
			continue
		}
		out[len(out)-1].Moved, out[len(out)-1].Journal, out[len(out)-1].Problem = s.Want, j.ID, ""
	}
	if j != nil {
		_ = j.Seal(func(string) (host.FS, error) { return fsys, nil })
	}
	return out
}

// strayNames checks that a stray file is hopsesh's record of this very session: a lineage
// with a replica of it, or a tree with a node realized as it.
func strayNames(fsys host.FS, s agent.StrayFile, id agent.ID, limits ir.Limits) error {
	if _, err := fsys.Stat(s.Want); err == nil {
		return errors.New(s.Want + " exists already")
	}
	b, err := fsys.ReadFile(s.Path, limits.LineageBytes)
	if err != nil {
		return err
	}
	names := func(k agent.SessionKey) bool { return k.Agent == id && k.Session == s.Session }
	if strings.HasSuffix(s.Path, lineage.TreeSuffix) {
		t, err := lineage.ParseTree(b, limits)
		if err != nil {
			return fmt.Errorf("unreadable tree: %w", err)
		}
		for _, n := range t.Nodes {
			for _, r := range n.Replicas {
				if names(r.Key) {
					return nil
				}
			}
		}
		return errors.New("the tree does not name this session")
	}
	m, err := lineage.Parse(b, limits)
	if err != nil {
		return fmt.Errorf("unreadable lineage: %w", err)
	}
	for _, r := range m.Replicas {
		if names(r.Key) {
			return nil
		}
	}
	return errors.New("the lineage does not name this session")
}
