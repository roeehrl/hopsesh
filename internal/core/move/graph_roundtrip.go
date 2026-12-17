package move

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

const (
	graphActionNew      = "new"
	graphActionAppend   = "append"
	graphActionSame     = "same"
	graphActionRollover = "rollover"
	graphActionBehind   = "behind"
	graphActionDiverged = "diverged"
	graphActionSkip     = "skip"
)

type expectedNodeCursor struct {
	summary agent.Summary
	cursor  ir.Cursor
}

type plannedChildLineage struct {
	nodeID          string
	sourceSummary   agent.Summary
	sourceCursor    ir.Cursor
	desktopID       string
	manifest        *lineage.Manifest
	sourceLine      string
	targetLine      string
	sourceReplica   lineage.ReplicaID
	sourceState     lineage.State
	relation        string
	targetID        agent.SessionID
	targetPath      string
	targetCWD       string
	expect          ir.Cursor
	rolloverReplica lineage.ReplicaID
	rolloverKey     agent.SessionKey
	rolloverCursor  ir.Cursor
	fullNodes       []ir.Node
	deltaNodes      []ir.Node
	capacity        ir.Capacity
	needsReturnHop  bool
	snapshotFork    bool
}

type graphRoundTripState struct {
	treeID           string
	baseTree         *lineage.TreeManifest
	rootAction       string
	rootNeedsReturn  bool
	rootReturnTarget lineage.ReplicaID
	children         map[string]*plannedChildLineage
	expectedSource   []expectedNodeCursor
	expectedTarget   []expectedNodeCursor
	appendTargetKeys []agent.SessionKey
}

func prepareGraphRoundTrip(
	ctx context.Context,
	p *Plan,
	in Input,
	opt Options,
	srcHost agent.Host,
	targetHost agent.Host,
	gs agent.GraphSummary,
	fullGraph *ir.SessionGraph,
	keptNodes []ir.SessionNode,
	skipped map[string]string,
	bySummaryID map[string]agent.GraphNodeSummary,
	rootCapacity ir.Capacity,
) (*graphRoundTripState, error) {
	src, tgt := in.Source, in.Target
	spec := tgt.Module.Spec()
	writer := tgt.Module.(agent.Writer)
	writerProf := writer.Profile(tgt.Install)

	var gprof ir.GraphProfile
	if gw, ok := tgt.Module.(agent.GraphWriter); ok {
		gprof = gw.GraphProfile(tgt.Install)
	}

	tgtReader, hasTgtReader := tgt.Module.(agent.Reader)
	var tgtLive agent.LiveDetector
	if d, ok := tgt.Module.(agent.LiveDetector); ok {
		tgtLive = d
	}

	srcFS, err := src.Machine.FS(ctx)
	if err != nil {
		return nil, err
	}
	tgtFS, err := tgt.Machine.FS(ctx)
	if err != nil {
		return nil, err
	}

	srcTree, err := lineage.ReadTree(srcFS, in.Session.Path, opt.Limits)
	if err != nil {
		return nil, fmt.Errorf("reading source tree manifest: %w", err)
	}
	var tgtTree *lineage.TreeManifest
	for _, rootPath := range candidateTargetRootPaths(p, in) {
		if t, rerr := lineage.ReadTree(tgtFS, rootPath, opt.Limits); rerr == nil && t != nil {
			if tgtTree == nil {
				tgtTree = t
			} else if t.TreeID == tgtTree.TreeID {
				_ = tgtTree.Merge(t)
			}
		}
	}

	treeID := p.manifest.TreeID
	if treeID == "" && srcTree != nil {
		treeID = srcTree.TreeID
	}
	if treeID == "" && tgtTree != nil {
		treeID = tgtTree.TreeID
	}
	if treeID == "" {
		treeID = lineage.TreeIDForFamily(p.manifest.Family)
	}
	p.manifest.TreeID = treeID

	baseTree := lineage.NewTree(treeID, p.manifest.Family)
	if srcTree != nil && srcTree.TreeID == treeID && srcTree.RootFamily == p.manifest.Family {
		_ = baseTree.Merge(srcTree)
	}
	if tgtTree != nil && tgtTree.TreeID == treeID && tgtTree.RootFamily == p.manifest.Family {
		_ = baseTree.Merge(tgtTree)
	}

	cp := p.Continue
	rootAction := graphActionNew
	switch {
	case cp.Relation == RelationSame:
		rootAction = graphActionSame
	case cp.Relation == RelationAppend:
		rootAction = graphActionAppend
	case cp.Rollover != nil:
		rootAction = graphActionRollover
	}

	var rootNeedsReturn bool
	var rootReturnTarget lineage.ReplicaID
	if rootAction == graphActionSame && p.SyncTo != nil {
		if _, rid, ok := p.manifest.FindBinding(p.SyncTo.Key, p.Target.ID, tgt.Install.BindingID()); ok {
			if _, departed := p.manifest.Departed(rid); departed {
				rootNeedsReturn = true
				rootReturnTarget = rid
			}
		}
	}

	state := &graphRoundTripState{
		treeID:           treeID,
		baseTree:         baseTree,
		rootAction:       rootAction,
		rootNeedsReturn:  rootNeedsReturn,
		rootReturnTarget: rootReturnTarget,
		children:         make(map[string]*plannedChildLineage),
	}

	freshCap, err := agent.CapacityFor(ctx, tgt.Module, targetHost, tgt.Install, nil)
	if err != nil {
		return nil, err
	}

	usedIDs := map[agent.SessionID]bool{
		p.Placement.Key.Session: true,
	}

	for idx := range keptNodes {
		gn := &keptNodes[idx]
		if gn.ID == fullGraph.RootID {
			continue
		}
		if _, isSkipped := skipped[gn.ID]; isSkipped {
			continue
		}
		gsNode := bySummaryID[gn.ID]
		srcSum := gsNode.Summary
		if srcSum.Key.Agent == "" {
			srcSum.Key.Agent = src.Module.Spec().ID
		}
		if srcSum.Key.Profile == "" {
			srcSum.Key.Profile = src.Install.ProfileID()
		}
		if srcSum.Key.Session == "" {
			srcSum.Key.Session = agent.SessionID(gn.ID)
		}
		if srcSum.Title == "" {
			srcSum.Title = gn.Title
		}
		if srcSum.CWD == "" {
			srcSum.CWD = gn.Workspace.CWD
		}

		state.expectedSource = append(state.expectedSource, expectedNodeCursor{
			summary: srcSum,
			cursor:  gn.Segment.Cursor,
		})

		cm, err := readChildManifest(srcFS, p.Source.ID, src.Install.BindingID(), srcSum, baseTree, opt.Limits)
		if err != nil {
			p.Blockers = append(p.Blockers, fmt.Sprintf("cannot verify lineage for sub-session %q (%s): %v", nonEmpty(gn.Title, gn.ID), gn.ID, err))
			skipped[gn.ID] = "lineage error"
			continue
		}
		if cm.TreeID == "" {
			cm.TreeID = treeID
		}

		srcSegCopy := gn.Segment
		srcRepTemplate := lineage.Replica{
			Endpoint:     p.Source.ID,
			Binding:      src.Install.BindingID(),
			Key:          srcSum.Key,
			Location:     p.Source.Location,
			AgentVersion: nonEmpty(srcSum.AgentVersion, p.Source.Version),
			Time:         gn.Segment.Header.Created,
		}
		childSrcRep, childSrcState, err := cm.ObserveBinding(srcRepTemplate, &srcSegCopy)
		snapshotFork := false
		if err != nil && (opt.Fork || opt.Conflict == ConflictKeepBoth) {
			old, _ := cm.LatestState(childSrcRep)
			line := cm.Fork(p.OperationID+"/rewritten", old.Heads)
			cm.Branch = line
			srcRepTemplate.Line = line
			childSrcRep = cm.Upsert(srcRepTemplate)
			cm.ReplaceProjection(childSrcRep, ir.Cursor{}, nil, old.Heads, []string{"native history changed; separate branch snapshot; inherited representation cannot be verified"})
			srcSegCopy = gn.Segment
			childSrcState, err = cm.Observe(childSrcRep, &srcSegCopy)
			snapshotFork = true
			p.Warnings = append(p.Warnings, fmt.Sprintf("sub-session %q (%s) history changed; transferring it as a separate copy", nonEmpty(gn.Title, gn.ID), gn.ID))
		}
		if err != nil {
			if errors.Is(err, agent.ErrDiverged) {
				p.Blockers = append(p.Blockers, fmt.Sprintf("sub-session %q (%s) native history changed since hopsesh recorded it; pass --keep-both to transfer it separately", nonEmpty(gn.Title, gn.ID), gn.ID))
			} else {
				p.Blockers = append(p.Blockers, fmt.Sprintf("cannot verify sub-session %q (%s): %v", nonEmpty(gn.Title, gn.ID), gn.ID, err))
			}
			skipped[gn.ID] = "history diverged"
			continue
		}
		// Keep enriched Revision coverage on the full node.
		gn.Segment = srcSegCopy
		fullChildNodes := append([]ir.Node(nil), gn.Segment.Nodes...)

		childSrcLine := cm.Branch
		childTgtLine := cm.Branch
		if opt.Fork && !snapshotFork {
			childTgtLine = cm.Fork(p.OperationID, childSrcState.Heads)
			snapshotFork = true
		}

		pc := &plannedChildLineage{
			nodeID:        gn.ID,
			sourceSummary: srcSum,
			sourceCursor:  gn.Segment.Cursor,
			desktopID:     gsNode.DesktopID,
			manifest:      cm,
			sourceLine:    childSrcLine,
			targetLine:    childTgtLine,
			sourceReplica: childSrcRep,
			sourceState:   childSrcState,
			relation:      graphActionNew,
			fullNodes:     fullChildNodes,
			deltaNodes:    fullChildNodes,
			capacity:      freshCap,
			snapshotFork:  snapshotFork,
		}

		sameInstall := p.Source.ID == p.Target.ID &&
			src.Install.BindingID() == tgt.Install.BindingID() &&
			src.Module.Spec().ID == spec.ID &&
			src.Install.ProfileID() == tgt.Install.ProfileID()
		skipTargetMatch := opt.OtherAccount && (!writerProf.PortableAppend || sameInstall)

		// Try matching an existing destination replica in TreeManifest when staying on the same line.
		var dstRep lineage.TreeReplica
		var hasDst bool
		if hasTgtReader && !opt.Fork && !snapshotFork && !opt.NewReplica && !skipTargetMatch {
			dstRep, hasDst = baseTree.FindActiveReplica(cm.Family, p.Target.ID, tgt.Install.BindingID(), spec.ID, tgt.Install.ProfileID(), childTgtLine)
		}

		if hasDst && dstRep.Key.Session != "" && !usedIDs[dstRep.Key.Session] {
			dstSum := agent.Summary{Key: dstRep.Key, Path: dstRep.Path, CWD: dstRep.CWD}
			dstSeg, readErr := tgtReader.Read(ctx, targetHost, tgt.Install, dstSum, ir.Cursor{})
			switch {
			case readErr != nil && (errors.Is(readErr, agent.ErrNotFound) || errors.Is(readErr, fs.ErrNotExist)):
				// Destination child was deleted externally: create a fresh copy.
			case readErr != nil:
				if opt.Conflict == ConflictKeepBoth {
					pc.targetLine = cm.Fork(p.OperationID, childSrcState.Heads)
					pc.snapshotFork = true
					p.Warnings = append(p.Warnings, fmt.Sprintf("sub-session %q (%s) on %s could not be read cleanly (%v); keeping a separate copy", nonEmpty(gn.Title, gn.ID), gn.ID, tgt.Module.Spec().Name, readErr))
				} else {
					pc.relation = graphActionDiverged
					p.Blockers = append(p.Blockers, fmt.Sprintf("sub-session %q (%s) on %s has unreadable state (%v); pass --keep-both", nonEmpty(gn.Title, gn.ID), gn.ID, tgt.Module.Spec().Name, readErr))
				}
			default:
				if dstM, lerr := lineage.Read(tgtFS, dstRep.Path, opt.Limits); lerr == nil && dstM != nil && dstM.Family == cm.Family {
					_ = cm.Merge(dstM)
				}
				_, childDstRep, okBind := cm.FindBinding(dstRep.Key, p.Target.ID, tgt.Install.BindingID())
				var childDstState lineage.State
				var obsErr error
				if okBind {
					childDstState, obsErr = cm.Observe(childDstRep, &dstSeg)
				} else if opt.OtherAccount {
					known := false
					for _, r := range cm.Replicas {
						if r.Key == dstRep.Key && r.Endpoint == p.Target.ID && r.Line == childTgtLine {
							if _, ok := cm.LatestState(r.ID); ok {
								known = true
								break
							}
						}
					}
					if known {
						childDstRep, childDstState, obsErr = cm.ObserveBinding(lineage.Replica{
							Endpoint:     p.Target.ID,
							Binding:      tgt.Install.BindingID(),
							Key:          dstRep.Key,
							Line:         childTgtLine,
							Location:     p.Target.Location,
							AgentVersion: p.Target.Version,
							Time:         dstSeg.Header.Created,
						}, &dstSeg)
						okBind = obsErr == nil
					}
				}
				if !okBind || obsErr != nil {
					if opt.Conflict == ConflictKeepBoth {
						pc.targetLine = cm.Fork(p.OperationID, childSrcState.Heads)
						pc.snapshotFork = true
						p.Warnings = append(p.Warnings, fmt.Sprintf("sub-session %q (%s) destination copy changed outside hopsesh; keeping a separate copy", nonEmpty(gn.Title, gn.ID), gn.ID))
					} else {
						pc.relation = graphActionDiverged
						p.Blockers = append(p.Blockers, fmt.Sprintf("sub-session %q (%s) destination copy has unverified or diverged work; pass --keep-both", nonEmpty(gn.Title, gn.ID), gn.ID))
					}
				} else {
					srcCov := cm.Covered(childSrcState.Heads)
					dstCov := cm.Covered(childDstState.Heads)
					state.expectedTarget = append(state.expectedTarget, expectedNodeCursor{summary: dstSum, cursor: dstSeg.Cursor})

					switch {
					case lineage.Subset(srcCov, dstCov) && lineage.Subset(dstCov, srcCov):
						pc.relation = graphActionSame
						pc.targetID = dstRep.Key.Session
						pc.targetPath = dstRep.Path
						pc.targetCWD = nonEmpty(dstRep.CWD, nonEmpty(dstSeg.Header.CWD, resolveChildCWD(p, in, *gn, srcHost, targetHost)))
						if _, departed := cm.Departed(childDstRep); departed {
							pc.needsReturnHop = true
						}
						usedIDs[pc.targetID] = true

					case lineage.Subset(srcCov, dstCov):
						if opt.Conflict == ConflictKeepBoth {
							pc.targetLine = cm.Fork(p.OperationID, childSrcState.Heads)
							pc.snapshotFork = true
							p.Warnings = append(p.Warnings, fmt.Sprintf("sub-session %q (%s) has newer work on %s; keeping a separate copy", nonEmpty(gn.Title, gn.ID), gn.ID, tgt.Module.Spec().Name))
						} else {
							pc.relation = graphActionBehind
							p.Blockers = append(p.Blockers, fmt.Sprintf("sub-session %q (%s) has newer work on %s; continue it there or pass --keep-both", nonEmpty(gn.Title, gn.ID), gn.ID, tgt.Module.Spec().Name))
						}

					case lineage.Subset(dstCov, srcCov):
						childCap, capErr := agent.CapacityFor(ctx, tgt.Module, targetHost, tgt.Install, &dstSum)
						canAppend := gprof.PerChildAppend && writerProf.PortableAppend && !opt.Bounded && capErr == nil && !childCap.Unknown && childCap.Allowance() >= 4096
						deltaNodes := missingNodes(gn.Segment.Nodes, dstCov)
						if canAppend && len(deltaNodes) == 0 {
							pc.relation = graphActionSame
							pc.targetID = dstRep.Key.Session
							pc.targetPath = dstRep.Path
							pc.targetCWD = nonEmpty(dstRep.CWD, nonEmpty(dstSeg.Header.CWD, resolveChildCWD(p, in, *gn, srcHost, targetHost)))
							if _, departed := cm.Departed(childDstRep); departed {
								pc.needsReturnHop = true
							}
							usedIDs[pc.targetID] = true
						} else if canAppend {
							pc.relation = graphActionAppend
							pc.targetID = dstRep.Key.Session
							pc.targetPath = dstRep.Path
							pc.targetCWD = nonEmpty(dstRep.CWD, nonEmpty(dstSeg.Header.CWD, resolveChildCWD(p, in, *gn, srcHost, targetHost)))
							pc.expect = dstSeg.Cursor
							pc.capacity = childCap
							pc.deltaNodes = deltaNodes
							gn.Segment.Nodes = deltaNodes
							usedIDs[pc.targetID] = true
							state.appendTargetKeys = append(state.appendTargetKeys, dstRep.Key)
							if tgtLive != nil {
								if live, lerr := tgtLive.Live(ctx, targetHost, tgt.Install, []agent.SessionID{dstRep.Key.Session}); lerr == nil && live[dstRep.Key.Session].State == agent.Live {
									p.Blockers = append(p.Blockers, fmt.Sprintf("destination sub-session %q (%s) is open in %s; quit it first", nonEmpty(gn.Title, gn.ID), dstRep.Key.Session, tgt.Module.Spec().Name))
								}
							}
						} else {
							pc.relation = graphActionRollover
							pc.rolloverReplica = childDstRep
							pc.rolloverKey = dstRep.Key
							pc.rolloverCursor = dstSeg.Cursor
							if !gprof.PerChildAppend || !writerProf.PortableAppend {
								p.Warnings = append(p.Warnings, fmt.Sprintf("%s cannot append to existing sub-session %q; starting a new child copy continuing it", spec.Name, nonEmpty(gn.Title, gn.ID)))
							} else {
								p.Warnings = append(p.Warnings, fmt.Sprintf("sub-session %q is too full to append; starting a new child copy continuing it", nonEmpty(gn.Title, gn.ID)))
							}
						}

					default:
						if opt.Conflict == ConflictKeepBoth {
							pc.targetLine = cm.Fork(p.OperationID, childSrcState.Heads)
							pc.snapshotFork = true
							p.Warnings = append(p.Warnings, fmt.Sprintf("sub-session %q (%s) histories diverged; keeping a separate copy", nonEmpty(gn.Title, gn.ID), gn.ID))
						} else {
							pc.relation = graphActionDiverged
							p.Blockers = append(p.Blockers, fmt.Sprintf("sub-session %q (%s) has diverged from %s; pass --keep-both to keep a separate copy", nonEmpty(gn.Title, gn.ID), gn.ID, tgt.Module.Spec().Name))
						}
					}
				}
			}
		}

		if pc.targetID == "" {
			tcwd := resolveChildCWD(p, in, *gn, srcHost, targetHost)
			tid := allocateChildID(tgt.Module, tgt.Install, p.OperationID, gn.ID, idx+1)
			for usedIDs[tid] {
				tid = allocateChildID(tgt.Module, tgt.Install, p.OperationID, fmt.Sprintf("%s:%d", gn.ID, len(usedIDs)), len(usedIDs)+1)
			}
			if spec.ID == "claude" && gn.Edge != ir.EdgeFork && tcwd == p.Target.CWD && !strings.HasPrefix(string(tid), "agent-") {
				tid = agent.SessionID("agent-" + string(tid))
			}
			usedIDs[tid] = true
			pc.targetID = tid
			pc.targetCWD = tcwd
		}

		state.children[gn.ID] = pc
	}

	// If root was untouched ("same") but children need writing or departure return hops need
	// clearing, run through applyGraphContinue with root marked "same" (skipping root write).
	if p.NoWork {
		needsGraphApply := false
		for _, pc := range state.children {
			if pc.relation != graphActionSame {
				needsGraphApply = true
				break
			}
		}
		if !needsGraphApply && len(fullGraph.Notes) > 0 {
			notesBase := sharedNotesDir(targetHost.Path(), tgt.Install.Main(), spec.ID, p.Placement.Key.Session)
			for _, note := range fullGraph.Notes {
				rel := strings.TrimPrefix(strings.ReplaceAll(note.RelPath, `\`, "/"), "/")
				noteDst := targetHost.Path().Join(append([]string{notesBase}, strings.Split(rel, "/")...)...)
				if _, serr := tgtFS.Stat(noteDst); serr != nil {
					needsGraphApply = true
					break
				}
			}
		}
		if needsGraphApply {
			p.NoWork = false
			p.Continue.Report.Capacity = rootCapacity
		}
	}

	return state, nil
}

func candidateTargetRootPaths(p *Plan, in Input) []string {
	var paths []string
	add := func(s string) {
		if s != "" && !slices.Contains(paths, s) {
			paths = append(paths, s)
		}
	}
	if p.SyncTo != nil {
		add(p.SyncTo.Path)
	}
	if p.Continue != nil {
		if p.Continue.AppendTo != nil {
			add(p.Continue.AppendTo.Path)
		}
		if p.Continue.Rollover != nil {
			add(p.Continue.Rollover.Path)
		}
	}
	for _, c := range in.Copies {
		if c.Summary.Key.Agent == in.Target.Module.Spec().ID && c.Summary.Key.Profile == in.Target.Install.ProfileID() {
			add(c.Summary.Path)
		}
	}
	return paths
}

func readChildManifest(srcFS agent.FS, endpoint, binding string, sum agent.Summary, baseTree *lineage.TreeManifest, limits ir.Limits) (*lineage.Manifest, error) {
	if sum.Path != "" {
		m, err := lineage.Read(srcFS, sum.Path, limits)
		if err != nil {
			return nil, err
		}
		if m != nil {
			return m, nil
		}
	}
	var m *lineage.Manifest
	if baseTree != nil {
		if tn, ok := baseTree.FindNodeByKey(endpoint, binding, sum.Key); ok && tn.NodeFamily != "" {
			m = lineage.New(tn.NodeFamily)
		}
	}
	if m == nil {
		m = lineage.NewNative(endpoint, sum.Key)
	}
	m.SetLimits(limits)
	return m, nil
}

func verifyGraphPreflight(ctx context.Context, p *Plan, in Input, targetHost agent.Host) error {
	gp := p.Graph
	if gp == nil || gp.rt == nil {
		return nil
	}
	if d, ok := in.Target.Module.(agent.LiveDetector); ok && len(gp.rt.appendTargetKeys) > 0 {
		ids := make([]agent.SessionID, 0, len(gp.rt.appendTargetKeys))
		for _, k := range gp.rt.appendTargetKeys {
			ids = append(ids, k.Session)
		}
		live, err := d.Live(ctx, targetHost, in.Target.Install, ids)
		if err != nil {
			return fmt.Errorf("cannot recheck destination sub-session activity: %w", err)
		}
		for _, id := range ids {
			if live[id].State == agent.Live {
				return fmt.Errorf("destination sub-session %s is open; quit it first and refresh the plan", id)
			}
		}
	}
	for _, exp := range gp.rt.expectedTarget {
		seg, err := readSegment(ctx, in.Target, exp.summary)
		if err != nil || seg.Cursor != exp.cursor {
			return fmt.Errorf("destination sub-session %s changed since planning; refresh the plan", exp.summary.Key.Session)
		}
	}
	for _, exp := range gp.rt.expectedSource {
		if exp.summary.Path == "" {
			continue
		}
		seg, err := readSegment(ctx, in.Source, exp.summary)
		if err != nil || seg.Cursor != exp.cursor {
			return fmt.Errorf("source sub-session %s changed since planning; refresh the plan", exp.summary.Key.Session)
		}
	}
	return nil
}

func recordGraphLineageAndTree(
	ctx context.Context,
	p *Plan,
	in Input,
	j *journal.Journal,
	rootWrite ir.WriteResult,
	writtenResults map[string]ir.WriteResult,
	res *Result,
) error {
	gp := p.Graph
	if gp == nil || gp.rt == nil {
		return nil
	}
	rt := gp.rt
	tgtFS, err := in.Target.Machine.FS(ctx)
	if err != nil {
		tgtFS = host.LocalFS()
	}
	srcFS, reachErr := in.Source.Machine.FS(ctx)
	if reachErr != nil {
		srcFS = nil
	}

	now := j.Time.UTC()
	rootTargetPath := nonEmpty(rootWrite.Path, func() string {
		if p.SyncTo != nil {
			return p.SyncTo.Path
		}
		return ""
	}())

	// 1. Root receipt (when root was skipped due to "same").
	if rt.rootAction == graphActionSame && p.SyncTo != nil {
		m := p.manifest.Clone()
		m.TreeID = rt.treeID
		if actual, err := lineage.Read(tgtFS, p.SyncTo.Path, p.Options.Limits); err != nil {
			return err
		} else if actual != nil {
			if err := m.Merge(actual); err != nil {
				return err
			}
		}
		if rt.rootNeedsReturn && rt.rootReturnTarget != "" {
			st, ok := m.LatestState(rt.rootReturnTarget)
			if ok {
				_ = m.AppendHop(lineage.Hop{
					Notify: p.Options.Notify,
					ID:     p.OperationID,
					Time:   now,
					From:   p.sourceReplica,
					To:     rt.rootReturnTarget,
					Source: p.sourceState.ID,
					Target: st.ID,
					Kind:   lineage.HopContinue,
				})
			}
		}
		if err := m.Validate(); err != nil {
			return err
		}
		if err := writeNativeReceipt(ctx, j, tgtFS, in.Target, p.Target.Location, p.SyncTo.Path, p.SyncTo.Key, m.ForBranch(p.targetLine).Encode()); err != nil {
			return fmt.Errorf("recording destination receipt: %w", err)
		}
		if srcFS != nil && in.Session.Path != "" {
			if err := j.WriteReceipt(srcFS, p.Source.Location, lineage.PathFor(in.Session.Path), m.ForBranch(p.sourceLine).Encode(), false); err != nil {
				res.Warnings = append(res.Warnings, "destination committed; source receipt acknowledgement pending: "+err.Error())
			}
		}
		p.manifest = m
	}

	// Build family index for ParentFamily links in TreeManifest.
	familyByNodeID := map[string]string{
		gp.graph.RootID: p.manifest.Family,
	}
	for id, pc := range rt.children {
		if pc.manifest != nil {
			familyByNodeID[id] = pc.manifest.Family
		}
	}

	tm := rt.baseTree.Clone()
	if tm == nil {
		tm = lineage.NewTree(rt.treeID, p.manifest.Family)
	}
	tm.UpdatedAt = now
	tm.UpsertNode(lineage.TreeNode{
		NodeFamily: p.manifest.Family,
		Title:      nonEmpty(p.Continue.header.Title, p.Title),
	})
	if in.Session.Key.Session != "" {
		tm.UpsertReplica(p.manifest.Family, lineage.TreeReplica{
			Endpoint:  p.Source.ID,
			Binding:   in.Source.Install.BindingID(),
			Key:       in.Session.Key,
			Path:      in.Session.Path,
			CWD:       in.Session.CWD,
			Line:      p.sourceLine,
			UpdatedAt: now,
		})
	}
	if p.Placement.Key.Session != "" {
		tm.UpsertReplica(p.manifest.Family, lineage.TreeReplica{
			Endpoint:  p.Target.ID,
			Binding:   in.Target.Install.BindingID(),
			Key:       p.Placement.Key,
			Path:      rootTargetPath,
			CWD:       p.Target.CWD,
			Line:      p.targetLine,
			UpdatedAt: now,
		})
		if p.Continue != nil && p.Continue.Rollover != nil {
			tm.MarkReplaced(p.manifest.Family, p.Target.ID, in.Target.Install.BindingID(), p.Continue.Rollover.Key, p.Placement.Key)
		}
	}

	// 2. Per-child lineage receipts + TreeManifest entries.
	ordered, err := gp.graph.TopologicalRootFirst()
	if err != nil {
		return err
	}
	for _, gn := range ordered {
		if gn.ID == gp.graph.RootID {
			continue
		}
		pc := rt.children[gn.ID]
		if pc == nil {
			continue
		}
		w, hasWritten := writtenResults[gn.ID]
		if !hasWritten && pc.relation != graphActionSame {
			continue
		}
		tgtKey := agent.SessionKey{
			Agent:   in.Target.Module.Spec().ID,
			Profile: in.Target.Install.ProfileID(),
			Session: pc.targetID,
		}
		if w.SessionID != "" {
			tgtKey.Session = agent.SessionID(w.SessionID)
		}
		tgtPath := nonEmpty(w.Path, pc.targetPath)

		cm := pc.manifest.Clone()
		cm.TreeID = rt.treeID
		from := pc.sourceReplica
		to := cm.Upsert(lineage.Replica{
			Endpoint:     p.Target.ID,
			Binding:      in.Target.Install.BindingID(),
			Key:          tgtKey,
			Line:         pc.targetLine,
			Location:     p.Target.Location,
			AgentVersion: p.Target.Version,
			Time:         now,
		})

		if pc.relation == graphActionSame {
			if actual, rerr := lineage.Read(tgtFS, tgtPath, p.Options.Limits); rerr == nil && actual != nil && actual.Family == cm.Family {
				_ = cm.Merge(actual)
			}
			if pc.needsReturnHop {
				if st, ok := cm.LatestState(to); ok {
					if aerr := cm.AppendHop(lineage.Hop{
						Notify: p.Options.Notify,
						ID:     p.OperationID,
						Time:   now,
						From:   from,
						To:     to,
						Source: pc.sourceState.ID,
						Target: st.ID,
						Kind:   lineage.HopContinue,
					}); aerr != nil {
						return fmt.Errorf("recording return hop for child %s: %w", gn.ID, aerr)
					}
				}
			}
		} else {
			var loss []string
			if conv, ok := gp.converted.Nodes[gn.ID]; ok {
				loss = conversionLoss(conv.Result.Report)
			}
			st := cm.Deliver(to, w.Cursor, w.Projection, pc.sourceState.Heads, append(append([]string(nil), pc.sourceState.Loss...), loss...))
			var rollover *lineage.Rollover
			if pc.rolloverReplica != "" {
				rollover = &lineage.Rollover{Replica: pc.rolloverReplica, Cursor: pc.rolloverCursor}
			}
			if aerr := cm.AppendHop(lineage.Hop{
				Notify:   p.Options.Notify,
				Rollover: rollover,
				ID:       p.OperationID,
				Time:     now,
				From:     from,
				To:       to,
				Source:   pc.sourceState.ID,
				Target:   st.ID,
				Kind:     lineage.HopContinue,
				Fork:     pc.targetLine != pc.sourceLine,
				Fidelity: string(p.Continue.Fidelity),
				Written:  &lineage.Range{From: w.From, To: w.To},
			}); aerr != nil {
				return fmt.Errorf("recording hop for child %s: %w", gn.ID, aerr)
			}
		}

		if err := cm.Validate(); err != nil {
			return fmt.Errorf("validating lineage for child %s: %w", gn.ID, err)
		}
		if tgtPath != "" && (pc.relation != graphActionSame || pc.needsReturnHop) {
			if err := writeNativeReceipt(ctx, j, tgtFS, in.Target, p.Target.Location, tgtPath, tgtKey, cm.ForBranch(pc.targetLine).Encode()); err != nil {
				return fmt.Errorf("recording destination receipt for child %s: %w", gn.ID, err)
			}
		}
		if srcFS != nil && pc.sourceSummary.Path != "" && (pc.relation != graphActionSame || pc.needsReturnHop) {
			if err := j.WriteReceipt(srcFS, p.Source.Location, lineage.PathFor(pc.sourceSummary.Path), cm.ForBranch(pc.sourceLine).Encode(), false); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("source receipt pending for sub-session %s: %v", gn.ID, err))
			}
		}

		tm.UpsertNode(lineage.TreeNode{
			NodeFamily:   cm.Family,
			ParentFamily: familyByNodeID[gn.ParentID],
			Edge:         gn.Edge,
			Name:         gn.Name,
			Title:        gn.Title,
			Role:         gn.Role,
			TypeName:     gn.TypeName,
			DesktopID:    pc.desktopID,
		})
		tm.UpsertReplica(cm.Family, lineage.TreeReplica{
			Endpoint:  p.Source.ID,
			Binding:   in.Source.Install.BindingID(),
			Key:       pc.sourceSummary.Key,
			Path:      pc.sourceSummary.Path,
			CWD:       pc.sourceSummary.CWD,
			Line:      pc.sourceLine,
			UpdatedAt: now,
		})
		tm.UpsertReplica(cm.Family, lineage.TreeReplica{
			Endpoint:  p.Target.ID,
			Binding:   in.Target.Install.BindingID(),
			Key:       tgtKey,
			Path:      tgtPath,
			CWD:       nonEmpty(pc.targetCWD, p.Target.CWD),
			Line:      pc.targetLine,
			UpdatedAt: now,
		})
		if pc.rolloverKey.Session != "" {
			tm.MarkReplaced(cm.Family, p.Target.ID, in.Target.Install.BindingID(), pc.rolloverKey, tgtKey)
		}
	}

	if err := tm.Validate(); err != nil {
		return fmt.Errorf("validating tree manifest: %w", err)
	}
	encodedTree := tm.Encode()
	if rootTargetPath != "" {
		tgtTreePath := lineage.TreePathFor(rootTargetPath)
		gp.TreeID = rt.treeID
		gp.TreePath = tgtTreePath
		if err := j.WriteFile(tgtFS, p.Target.Location, tgtTreePath, encodedTree, 0o600); err != nil {
			return fmt.Errorf("writing destination tree manifest: %w", err)
		}
	}
	if srcFS != nil && in.Session.Path != "" {
		srcTreePath := lineage.TreePathFor(in.Session.Path)
		if srcTreePath != lineage.TreePathFor(rootTargetPath) || p.Source.Location != p.Target.Location {
			if err := j.WriteFile(srcFS, p.Source.Location, srcTreePath, encodedTree, 0o600); err != nil {
				res.Warnings = append(res.Warnings, "source tree manifest acknowledgement pending: "+err.Error())
			}
		}
	}
	return nil
}

func syncNoWorkTree(ctx context.Context, p *Plan, in Input, j *journal.Journal, res *Result) {
	if p.Graph == nil || p.Graph.rt == nil || p.Graph.rt.baseTree == nil {
		return
	}
	tgtFS, err := in.Target.Machine.FS(ctx)
	if err != nil {
		return
	}
	tm := p.Graph.rt.baseTree.Clone()
	if tm.Validate() != nil {
		return
	}
	if p.SyncTo != nil && p.SyncTo.Path != "" {
		_ = j.WriteFile(tgtFS, p.Target.Location, lineage.TreePathFor(p.SyncTo.Path), tm.Encode(), 0o600)
	}
	if srcFS, serr := in.Source.Machine.FS(ctx); serr == nil && in.Session.Path != "" {
		_ = j.WriteFile(srcFS, p.Source.Location, lineage.TreePathFor(in.Session.Path), tm.Encode(), 0o600)
	}
}
