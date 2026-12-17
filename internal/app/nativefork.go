package app

import (
	"context"
	"errors"
	"fmt"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// remoteForks are the sessions whose native forks are verified on another machine: the
// native families (each fork with its parents and its other forks) of the sessions want
// accepts. Verification reads whole transcripts, which over SSH can take longer than a
// scan may (a few GB of Codex rollouts is common), so a listing verifies none of them: its
// remote forks are listed as sessions of their own until an action about one (whose scan
// names it) verifies its family.
func remoteForks(ss []agent.Summary, want func(agent.Summary) bool) []int {
	by, parents := map[agent.SessionID]int{}, map[agent.SessionID]bool{}
	for i, s := range ss {
		by[s.Key.Session] = i
		parents[s.NativeParent] = true
	}
	root := func(i int) int {
		for range ss {
			p, ok := by[ss[i].NativeParent]
			if ss[i].NativeParent == "" || !ok {
				break
			}
			i = p
		}
		return i
	}
	families := map[int]bool{}
	for i, s := range ss {
		if (s.NativeParent != "" || parents[s.Key.Session]) && want(s) {
			families[root(i)] = true
		}
	}
	var pick []int
	for i := range ss {
		if families[root(i)] {
			pick = append(pick, i)
		}
	}
	return pick
}

func nativeForkManifests(ctx context.Context, hm *host.Machine, h agent.Host, mod agent.Module, in agent.Install, ss []agent.Summary, manifests []*lineage.Manifest, problems []string) {
	verifier, ok := mod.(agent.NativeForkVerifier)
	if !ok {
		return
	}
	reader, ok := mod.(agent.Reader)
	if !ok {
		return
	}
	hasForks := false
	by := make(map[agent.SessionID]int, len(ss))
	for i, s := range ss {
		by[s.Key.Session] = i
		if s.NativeParent != "" {
			hasForks = true
		}
	}
	if !hasForks {
		return
	}
	// Partition sessions into connected native-fork components so mutating one
	// conversation never invalidates unrelated fork families.
	parentUF := make([]int, len(ss))
	for i := range parentUF {
		parentUF[i] = i
	}
	var find func(int) int
	find = func(x int) int {
		for parentUF[x] != x {
			parentUF[x] = parentUF[parentUF[x]]
			x = parentUF[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			if ra < rb {
				parentUF[rb] = ra
			} else {
				parentUF[ra] = rb
			}
		}
	}
	for i, s := range ss {
		if s.NativeParent != "" {
			if p, ok := by[s.NativeParent]; ok {
				union(i, p)
			}
		}
	}
	compHasFork := map[int]bool{}
	compsByRoot := map[int][]int{}
	for i, s := range ss {
		r := find(i)
		compsByRoot[r] = append(compsByRoot[r], i)
		if s.NativeParent != "" {
			compHasFork[r] = true
		}
	}
	var familyRoots []int
	for r, has := range compHasFork {
		if has {
			familyRoots = append(familyRoots, r)
		}
	}
	if len(familyRoots) == 0 {
		return
	}

	orphans, _ := mod.(agent.NativeForkOrphans)
	segVerifier, hasSegVerifier := mod.(agent.NativeForkSegmentVerifier)
	orphaned := make([]bool, len(ss))
	countedMiss := false

	for _, rootIdx := range familyRoots {
		comp := compsByRoot[rootIdx]
		familyID, fp, cacheable := forkFamilyInputs(ctx, hm, h, in, ss, by, comp, manifests, problems)
		if cacheable {
			if cached, ok := forkFamilies.get(familyID); ok && cached.fingerprint == fp {
				for _, idx := range comp {
					k := ss[idx].Key.String() + "\x00" + ss[idx].Path
					if member, ok := cached.members[k]; ok {
						manifests[idx] = member.manifest.Clone()
						problems[idx] = member.problem
					}
				}
				continue
			}
		}
		if !countedMiss {
			contentReads.Add(1)
			countedMiss = true
		}

		// Verify only this missed family, caching decoded segments strictly for the
		// duration of this family's verification pass.
		for _, idx := range comp {
			s := ss[idx]
			if _, listed := by[s.NativeParent]; listed || orphans == nil || manifests[idx] != nil || problems[idx] != "" || s.NativeParent == "" {
				continue
			}
			if gone, err := orphans.NativeParentGone(ctx, h, in, s); err == nil && gone {
				orphaned[idx] = true
			}
		}

		familyTransient := false
		segments := make(map[int]ir.Segment, len(comp))
		readSeg := func(idx int) (ir.Segment, error) {
			if seg, ok := segments[idx]; ok {
				return seg, nil
			}
			seg, err := reader.Read(ctx, h, in, ss[idx], ir.Cursor{})
			if err != nil {
				return ir.Segment{}, err
			}
			segments[idx] = seg
			return seg, nil
		}

		for pass := 0; pass < len(comp); pass++ {
			changed := false
			for _, i := range comp {
				s := ss[i]
				if manifests[i] != nil || problems[i] != "" || s.NativeParent == "" || orphaned[i] {
					continue
				}
				parent, ok := by[s.NativeParent]
				if !ok {
					problems[i] = "native fork parent is unavailable; ancestry cannot be verified"
					continue
				}
				pm := manifests[parent].Clone()
				if pm == nil && ss[parent].NativeParent != "" {
					continue
				}
				endpoint, err := hm.PrepareIdentity(ctx)
				if err != nil {
					familyTransient = true
					problems[i] = err.Error()
					continue
				}
				parentSeg, err := readSeg(parent)
				if err != nil {
					problems[i] = err.Error()
					continue
				}
				if pm == nil {
					pm = lineage.NewNative(endpoint, ss[parent].Key)
				}
				pid, _, err := pm.ObserveBinding(lineage.Replica{Key: ss[parent].Key, Endpoint: endpoint, Binding: in.BindingID(), Location: hm.Name, AgentVersion: ss[parent].AgentVersion, Time: parentSeg.Header.Created}, &parentSeg)
				if err != nil {
					problems[i] = err.Error()
					continue
				}
				// A parent whose graph cannot be written cannot carry a fork's ancestry either:
				// say so now, before reading both rollouts to verify the fork.
				if err := pm.Writable(); err != nil {
					problems[i] = fmt.Sprintf("native fork ancestry: %v", err)
					continue
				}
				previous := manifests[parent]
				manifests[parent] = pm // a clone of its own (above)

				var (
					seg   ir.Segment
					proof []agent.NativeInheritance
				)
				if hasSegVerifier {
					seg, err = readSeg(i)
					if err != nil {
						problems[i] = err.Error()
						continue
					}
					proof, err = segVerifier.VerifyNativeForkSegments(ctx, h, in, ss[parent], s, parentSeg, seg)
				} else {
					proof, err = verifier.VerifyNativeFork(ctx, h, in, ss[parent], s)
					if err == nil {
						seg, err = readSeg(i)
					}
				}
				if err != nil {
					problems[i] = err.Error()
					continue
				}
				m, err := pm.AdoptNativeFork(pid, lineage.Replica{Key: s.Key, Endpoint: endpoint, Binding: in.BindingID(), Location: hm.Name, AgentVersion: s.AgentVersion, Time: seg.Header.Created}, proof, &seg)
				if err != nil {
					problems[i] = fmt.Sprintf("native fork ancestry: %v", err)
					if pm.Writable() != nil || errors.Is(err, lineage.ErrTooLarge) {
						manifests[parent] = previous
					}
					continue
				}
				manifests[i] = m
				changed = true
			}
			if !changed {
				break
			}
		}
		for _, i := range comp {
			s := ss[i]
			if s.NativeParent != "" && manifests[i] == nil && problems[i] == "" && !orphaned[i] {
				problems[i] = "native fork ancestry is unresolved or cyclic; preserve a separate branch"
			}
		}
		if cacheable && !familyTransient && ctx.Err() == nil {
			members := make(map[string]forkMember, len(comp))
			for _, idx := range comp {
				members[ss[idx].Key.String()+"\x00"+ss[idx].Path] = forkMember{
					manifest: manifests[idx].Clone(),
					problem:  problems[idx],
				}
			}
			forkFamilies.put(familyID, forkFamilyEntry{fingerprint: fp, members: members})
		}
	}
}
