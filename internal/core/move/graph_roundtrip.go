package move

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path"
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
	targetSummary   agent.Summary // the session an append adds to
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
			Store:        summaryStore(src.Module, srcSum),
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
		_, hasStoreSelector := tgt.Module.(agent.StoreSelector)
		switchingEmptyStore := hasStoreSelector && rootAction == graphActionNew && tgtTree == nil
		skipTargetMatch := opt.OtherAccount && (!writerProf.PortableAppend || sameInstall) || switchingEmptyStore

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
							pc.targetSummary = dstSum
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
	for _, main := range append([]string{sum.Path}, sum.EarlierPaths...) {
		if main == "" {
			continue
		}
		m, err := lineage.Read(srcFS, main, limits)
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
			Store:        placementStore(in.Target.Module, in.Target.Install, p.Placement),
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
		sameFile := p.Source.Location == p.Target.Location && pc.sourceSummary.Path == tgtPath
		if tgtPath != "" {
			if err := writeNativeReceipt(ctx, j, tgtFS, in.Target, p.Target.Location, tgtPath, tgtKey, cm.ForBranch(pc.targetLine).Encode()); err != nil {
				return fmt.Errorf("recording destination receipt for child %s: %w", gn.ID, err)
			}
		}
		if srcFS != nil && pc.sourceSummary.Path != "" && !sameFile {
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
		if err := syncNativeNoWorkTree(ctx, p, in, j, res); err != nil {
			res.Warnings = append(res.Warnings, "tree lineage sync warning: "+err.Error())
		}
		return
	}
	tgtFS, err := in.Target.Machine.FS(ctx)
	if err != nil {
		return
	}
	srcFS, _ := in.Source.Machine.FS(ctx)
	now := j.Time.UTC()
	for _, pc := range p.Graph.rt.children {
		if pc == nil || pc.manifest == nil || pc.targetPath == "" {
			continue
		}
		tgtKey := agent.SessionKey{
			Agent:   in.Target.Module.Spec().ID,
			Profile: in.Target.Install.ProfileID(),
			Session: pc.targetID,
		}
		cm := pc.manifest.Clone()
		cm.TreeID = p.Graph.rt.treeID
		if actual, rerr := lineage.Read(tgtFS, pc.targetPath, p.Options.Limits); rerr == nil && actual != nil && actual.Family == cm.Family {
			_ = cm.Merge(actual)
		}
		to := cm.Upsert(lineage.Replica{
			Endpoint:     p.Target.ID,
			Binding:      in.Target.Install.BindingID(),
			Key:          tgtKey,
			Line:         pc.targetLine,
			Location:     p.Target.Location,
			AgentVersion: p.Target.Version,
			Store:        placementStore(in.Target.Module, in.Target.Install, p.Placement),
			Time:         now,
		})
		if pc.needsReturnHop {
			if st, ok := cm.LatestState(to); ok {
				_ = cm.AppendHop(lineage.Hop{
					Notify: p.Options.Notify,
					ID:     p.OperationID,
					Time:   now,
					From:   pc.sourceReplica,
					To:     to,
					Source: pc.sourceState.ID,
					Target: st.ID,
					Kind:   lineage.HopContinue,
				})
			}
		}
		if cm.Validate() != nil {
			continue
		}
		_ = writeNativeReceipt(ctx, j, tgtFS, in.Target, p.Target.Location, pc.targetPath, tgtKey, cm.ForBranch(pc.targetLine).Encode())
		if srcFS != nil && pc.sourceSummary.Path != "" && !(p.Source.Location == p.Target.Location && pc.sourceSummary.Path == pc.targetPath) {
			_ = j.WriteReceipt(srcFS, p.Source.Location, lineage.PathFor(pc.sourceSummary.Path), cm.ForBranch(pc.sourceLine).Encode(), false)
		}
	}
	tm := p.Graph.rt.baseTree.Clone()
	if tm.Validate() != nil {
		return
	}
	if p.SyncTo != nil && p.SyncTo.Path != "" {
		_ = j.WriteFile(tgtFS, p.Target.Location, lineage.TreePathFor(p.SyncTo.Path), tm.Encode(), 0o600)
	}
	if srcFS != nil && in.Session.Path != "" {
		_ = j.WriteFile(srcFS, p.Source.Location, lineage.TreePathFor(in.Session.Path), tm.Encode(), 0o600)
	}
}

func fillGraphNodeSummary(n agent.GraphNodeSummary, mod agent.Module, install agent.Install, fallbackCWD string) agent.Summary {
	s := n.Summary
	if s.Key.Agent == "" {
		s.Key.Agent = mod.Spec().ID
	}
	if s.Key.Profile == "" {
		s.Key.Profile = install.ProfileID()
	}
	if s.Key.Session == "" {
		s.Key.Session = n.Key.Session
	}
	if s.Title == "" {
		s.Title = nonEmpty(n.Title, n.Name)
	}
	if s.CWD == "" {
		s.CWD = nonEmpty(n.Workspace.CWD, fallbackCWD)
	}
	return s
}

func matchGraphChildren(srcNodes, tgtNodes []agent.GraphNodeSummary, planned map[string]agent.SessionID) []int {
	matches := make([]int, len(srcNodes))
	for i := range matches {
		matches[i] = -1
	}
	used := make([]bool, len(tgtNodes))
	for i, sn := range srcNodes {
		if i == 0 || sn.Edge == ir.EdgeFork {
			continue
		}
		wantID := sn.Key.Session
		if tid := planned[string(sn.Key.Session)]; tid != "" {
			wantID = tid
		}
		for j, tn := range tgtNodes {
			if j == 0 || tn.Edge == ir.EdgeFork || used[j] {
				continue
			}
			if tn.Key.Session == wantID || tn.Key.Session == sn.Key.Session {
				matches[i] = j
				used[j] = true
				break
			}
		}
	}
	for i, sn := range srcNodes {
		if i == 0 || sn.Edge == ir.EdgeFork || matches[i] >= 0 {
			continue
		}
		for j, tn := range tgtNodes {
			if j == 0 || tn.Edge == ir.EdgeFork || used[j] {
				continue
			}
			if tn.Edge == sn.Edge && tn.Depth == sn.Depth && nonEmpty(tn.Name, tn.Title) == nonEmpty(sn.Name, sn.Title) {
				matches[i] = j
				used[j] = true
				break
			}
		}
	}
	for i, sn := range srcNodes {
		if i == 0 || sn.Edge == ir.EdgeFork || matches[i] >= 0 {
			continue
		}
		for j, tn := range tgtNodes {
			if j == 0 || tn.Edge == ir.EdgeFork || used[j] {
				continue
			}
			if tn.Edge == sn.Edge && tn.Depth == sn.Depth {
				matches[i] = j
				used[j] = true
				break
			}
		}
	}
	return matches
}

func recordNativeGraphLineage(
	ctx context.Context,
	p *Plan,
	in Input,
	j *journal.Journal,
	mainDst string,
	rootM *lineage.Manifest,
	res *Result,
) error {
	srcGD, okSrc := in.Source.Module.(agent.GraphDiscoverer)
	tgtGD, okTgt := in.Target.Module.(agent.GraphDiscoverer)
	if !okSrc || !okTgt || rootM == nil {
		return nil
	}
	srcHost, err := in.Source.Machine.For(ctx, in.Source.Module.Spec(), in.Source.Install, nil)
	if err != nil {
		return err
	}
	tgtHost, err := in.Target.Machine.For(ctx, in.Target.Module.Spec(), in.Target.Install, nil)
	if err != nil {
		return err
	}
	srcFS, _ := in.Source.Machine.FS(ctx)
	tgtFS, err := in.Target.Machine.FS(ctx)
	if err != nil {
		tgtFS = host.LocalFS()
	}

	gOpts := agent.GraphOptions{
		IncludeChildren: p.Options.IncludeChildren(),
		IncludeForks:    false,
		OnlyChildren:    p.Options.OnlyChildren,
	}
	srcGS, err := srcGD.DiscoverGraph(ctx, srcHost, in.Source.Install, in.Session, gOpts)
	if err != nil {
		return err
	}
	srcTree, _ := lineage.ReadTree(srcFS, in.Session.Path, p.Options.Limits)
	tgtTree, _ := lineage.ReadTree(tgtFS, mainDst, p.Options.Limits)
	if len(srcGS.Nodes) <= 1 && srcTree == nil && tgtTree == nil && len(srcGS.NotePaths) == 0 {
		return nil
	}

	treeID := rootM.TreeID
	if treeID == "" && srcTree != nil && srcTree.RootFamily == rootM.Family {
		treeID = srcTree.TreeID
	}
	if treeID == "" && tgtTree != nil && tgtTree.RootFamily == rootM.Family {
		treeID = tgtTree.TreeID
	}
	if treeID == "" {
		treeID = lineage.TreeIDForFamily(rootM.Family)
	}
	if rootM.TreeID != treeID {
		rootM.TreeID = treeID
		if err := rootM.Validate(); err != nil {
			return err
		}
		if err := writeNativeReceipt(ctx, j, tgtFS, in.Target, p.Target.Location, mainDst, p.Placement.Key, rootM.ForBranch(p.targetLine).Encode()); err != nil {
			return fmt.Errorf("updating destination tree id: %w", err)
		}
		if srcFS != nil && in.Session.Path != "" && !(p.Source.Location == p.Target.Location && in.Session.Path == mainDst) {
			if err := j.WriteReceipt(srcFS, p.Source.Location, lineage.PathFor(in.Session.Path), rootM.ForBranch(p.sourceLine).Encode(), false); err != nil {
				res.Warnings = append(res.Warnings, "destination committed; source receipt treeId pending: "+err.Error())
			}
		}
	}
	p.manifest = rootM.Clone()

	if tgtTree != nil && (tgtTree.TreeID != treeID || tgtTree.RootFamily != rootM.Family) {
		if p.Options.Conflict == ConflictReplace && mainDst != "" {
			_ = j.SetAside(p.Target.Location, lineage.TreePathFor(mainDst))
		}
		tgtTree = nil
	}
	now := j.Time.UTC()
	tm := lineage.NewTree(treeID, rootM.Family)
	if srcTree != nil && srcTree.TreeID == treeID && srcTree.RootFamily == rootM.Family {
		_ = tm.Merge(srcTree)
	}
	if tgtTree != nil && tgtTree.TreeID == treeID && tgtTree.RootFamily == rootM.Family {
		_ = tm.Merge(tgtTree)
	}
	tm.UpdatedAt = now
	tm.UpsertNode(lineage.TreeNode{
		NodeFamily: rootM.Family,
		Title:      nonEmpty(p.Placement.Title, p.Title),
	})
	if in.Session.Key.Session != "" && in.Session.Path != "" {
		tm.UpsertReplica(rootM.Family, lineage.TreeReplica{
			Endpoint:  p.Source.ID,
			Binding:   in.Source.Install.BindingID(),
			Key:       in.Session.Key,
			Path:      in.Session.Path,
			CWD:       in.Session.CWD,
			Line:      p.sourceLine,
			UpdatedAt: now,
		})
	}
	if p.Placement.Key.Session != "" && mainDst != "" {
		tm.UpsertReplica(rootM.Family, lineage.TreeReplica{
			Endpoint:  p.Target.ID,
			Binding:   in.Target.Install.BindingID(),
			Key:       p.Placement.Key,
			Path:      mainDst,
			CWD:       p.Target.CWD,
			Line:      p.targetLine,
			UpdatedAt: now,
		})
	}

	tgtSummary := agent.Summary{Key: p.Placement.Key, Path: mainDst, CWD: p.Target.CWD}
	tgtGS, err := tgtGD.DiscoverGraph(ctx, tgtHost, in.Target.Install, tgtSummary, gOpts)
	if err != nil {
		return err
	}
	planned := map[string]agent.SessionID{}
	if p.Graph != nil {
		for _, np := range p.Graph.Nodes {
			if np.TargetID != "" {
				planned[string(np.SourceID)] = np.TargetID
			}
		}
	}
	matches := matchGraphChildren(srcGS.Nodes, tgtGS.Nodes, planned)
	presentTgtKeys := map[agent.SessionKey]bool{}
	for jIdx, tn := range tgtGS.Nodes {
		if jIdx == 0 || tn.Edge == ir.EdgeFork {
			continue
		}
		presentTgtKeys[fillGraphNodeSummary(tn, in.Target.Module, in.Target.Install, p.Target.CWD).Key] = true
	}

	familyByNodeID := map[string]string{
		string(in.Session.Key.Session): rootM.Family,
	}
	for i, sn := range srcGS.Nodes {
		if i == 0 || sn.Edge == ir.EdgeFork {
			continue
		}
		ti := matches[i]
		if ti < 0 {
			continue
		}
		tn := tgtGS.Nodes[ti]
		srcSum := fillGraphNodeSummary(sn, in.Source.Module, in.Source.Install, in.Session.CWD)
		tgtSum := fillGraphNodeSummary(tn, in.Target.Module, in.Target.Install, p.Target.CWD)

		srcSeg, err := readSegment(ctx, in.Source, srcSum)
		if err != nil {
			return fmt.Errorf("reading source sub-session %s: %w", srcSum.Key.Session, err)
		}
		tgtSeg, err := readSegment(ctx, in.Target, tgtSum)
		if err != nil {
			return fmt.Errorf("reading target sub-session %s: %w", tgtSum.Key.Session, err)
		}

		srcM, err := lineage.Read(srcFS, srcSum.Path, p.Options.Limits)
		if err != nil {
			return err
		}
		tgtM, err := lineage.Read(tgtFS, tgtSum.Path, p.Options.Limits)
		if err != nil {
			return err
		}

		if srcM == nil {
			if node, ok := tm.FindNodeByKey(p.Source.ID, in.Source.Install.BindingID(), srcSum.Key); ok && node.NodeFamily != "" {
				srcM = lineage.New(node.NodeFamily)
			} else if node, ok := tm.FindNodeByKey(p.Target.ID, in.Target.Install.BindingID(), tgtSum.Key); ok && node.NodeFamily != "" {
				srcM = lineage.New(node.NodeFamily)
			} else {
				srcM = lineage.NewNative(p.Source.ID, srcSum.Key)
			}
			srcM.SetLimits(p.Options.Limits)
		}

		srcRepTemplate := lineage.Replica{
			Endpoint:     p.Source.ID,
			Binding:      in.Source.Install.BindingID(),
			Key:          srcSum.Key,
			Location:     p.Source.Location,
			AgentVersion: nonEmpty(srcSum.AgentVersion, p.Source.Version),
			Store:        summaryStore(in.Source.Module, srcSum),
			Time:         srcSeg.Header.Created,
		}
		srcRep, srcState, obsErr := srcM.ObserveBinding(srcRepTemplate, &srcSeg)
		snapshotFork := false
		if obsErr != nil && (p.Options.Fork || p.Options.Conflict == ConflictKeepBoth) {
			old, _ := srcM.LatestState(srcRep)
			line := srcM.Fork(p.OperationID+"/rewritten", old.Heads)
			srcM.Branch = line
			srcRepTemplate.Line = line
			srcRep = srcM.Upsert(srcRepTemplate)
			srcM.ReplaceProjection(srcRep, ir.Cursor{}, nil, old.Heads, []string{"native history changed; separate branch snapshot; inherited representation cannot be verified"})
			srcState, obsErr = srcM.Observe(srcRep, &srcSeg)
			snapshotFork = true
		}
		if obsErr != nil {
			return fmt.Errorf("observing source sub-session %s: %w", srcSum.Key.Session, obsErr)
		}

		srcLine := srcM.Branch
		tgtLine := srcM.Branch
		if tgtM != nil {
			if tgtM.Family == srcM.Family {
				if merr := srcM.Merge(tgtM); merr != nil {
					return merr
				}
			} else if tgtSum.Path != "" && p.Options.Conflict == ConflictReplace {
				_ = j.SetAside(p.Target.Location, lineage.PathFor(tgtSum.Path))
			}
		}
		if p.sourceLine != p.targetLine && !snapshotFork {
			tgtLine = srcM.Fork(p.OperationID, srcState.Heads)
		}

		var projection []ir.Projection
		if p.Options.OtherAccount {
			if mapper, ok := in.Target.Module.(agent.SanitizedProjection); ok {
				projection, err = mapper.ProjectSanitized(srcSeg, tgtSeg)
			} else {
				projection, err = nativeProjection(srcSeg, tgtSeg)
			}
		} else {
			projection, err = nativeProjection(srcSeg, tgtSeg)
		}
		if err != nil {
			return err
		}

		cm := srcM.Clone()
		cm.TreeID = treeID
		loss := append([]string(nil), srcState.Loss...)
		if p.Options.OtherAccount {
			loss = append(loss, "native reasoning omitted for another account")
		}
		to := cm.Upsert(lineage.Replica{
			Endpoint:     p.Target.ID,
			Binding:      in.Target.Install.BindingID(),
			Key:          tgtSum.Key,
			Line:         tgtLine,
			Location:     p.Target.Location,
			AgentVersion: p.Target.Version,
			Store:        placementStore(in.Target.Module, in.Target.Install, p.Placement),
			Time:         now,
		})
		st := cm.ReplaceProjection(to, tgtSeg.Cursor, projection, srcState.Heads, loss)
		if err := cm.AppendHop(lineage.Hop{
			Notify: p.Options.Notify,
			ID:     p.OperationID,
			Time:   now,
			From:   srcRep,
			To:     to,
			Source: srcState.ID,
			Target: st.ID,
			Kind:   lineage.HopMove,
			Fork:   tgtLine != srcLine,
		}); err != nil {
			return fmt.Errorf("recording hop for sub-session %s: %w", srcSum.Key.Session, err)
		}
		if err := cm.Validate(); err != nil {
			return fmt.Errorf("validating lineage for sub-session %s: %w", srcSum.Key.Session, err)
		}

		sameChildFile := p.Source.Location == p.Target.Location && srcSum.Path == tgtSum.Path
		if tgtSum.Path != "" {
			if err := writeNativeReceipt(ctx, j, tgtFS, in.Target, p.Target.Location, tgtSum.Path, tgtSum.Key, cm.ForBranch(tgtLine).Encode()); err != nil {
				return fmt.Errorf("recording destination receipt for sub-session %s: %w", tgtSum.Key.Session, err)
			}
		}
		if srcFS != nil && srcSum.Path != "" && !sameChildFile {
			if err := j.WriteReceipt(srcFS, p.Source.Location, lineage.PathFor(srcSum.Path), cm.ForBranch(srcLine).Encode(), false); err != nil {
				res.Warnings = append(res.Warnings, fmt.Sprintf("source receipt pending for sub-session %s: %v", srcSum.Key.Session, err))
			}
		}

		parentFam := familyByNodeID[string(sn.ParentID)]
		if parentFam == "" {
			parentFam = rootM.Family
		}
		familyByNodeID[string(sn.Key.Session)] = cm.Family
		tm.UpsertNode(lineage.TreeNode{
			NodeFamily:   cm.Family,
			ParentFamily: parentFam,
			Edge:         ir.EdgeKind(nonEmpty(string(sn.Edge), string(ir.EdgeSubagent))),
			Name:         sn.Name,
			Title:        nonEmpty(sn.Title, srcSum.Title),
			Role:         sn.Role,
			TypeName:     sn.TypeName,
			DesktopID:    sn.DesktopID,
		})
		tm.UpsertReplica(cm.Family, lineage.TreeReplica{
			Endpoint:  p.Source.ID,
			Binding:   in.Source.Install.BindingID(),
			Key:       srcSum.Key,
			Path:      srcSum.Path,
			CWD:       srcSum.CWD,
			Line:      srcLine,
			UpdatedAt: now,
		})
		tm.UpsertReplica(cm.Family, lineage.TreeReplica{
			Endpoint:  p.Target.ID,
			Binding:   in.Target.Install.BindingID(),
			Key:       tgtSum.Key,
			Path:      tgtSum.Path,
			CWD:       tgtSum.CWD,
			Line:      tgtLine,
			UpdatedAt: now,
		})
		if node, ok := tm.FindNodeByFamily(cm.Family); ok {
			for _, rep := range node.Replicas {
				if rep.ReplacedBy == nil && rep.Endpoint == p.Target.ID && rep.Binding == in.Target.Install.BindingID() &&
					rep.Key.Agent == tgtSum.Key.Agent && rep.Key.Profile == tgtSum.Key.Profile &&
					rep.Key != tgtSum.Key && !presentTgtKeys[rep.Key] {
					tm.MarkReplaced(cm.Family, p.Target.ID, in.Target.Install.BindingID(), rep.Key, tgtSum.Key)
				}
			}
		}
	}

	if err := tm.Validate(); err != nil {
		return fmt.Errorf("validating tree manifest: %w", err)
	}
	encodedTree := tm.Encode()
	if mainDst != "" {
		if err := j.WriteFile(tgtFS, p.Target.Location, lineage.TreePathFor(mainDst), encodedTree, 0o600); err != nil {
			return fmt.Errorf("writing destination tree manifest: %w", err)
		}
	}
	if srcFS != nil && in.Session.Path != "" {
		if lineage.TreePathFor(in.Session.Path) != lineage.TreePathFor(mainDst) || p.Source.Location != p.Target.Location {
			if err := j.WriteFile(srcFS, p.Source.Location, lineage.TreePathFor(in.Session.Path), encodedTree, 0o600); err != nil {
				res.Warnings = append(res.Warnings, "source tree manifest acknowledgement pending: "+err.Error())
			}
		}
	}
	return nil
}

func syncNativeNoWorkTree(ctx context.Context, p *Plan, in Input, j *journal.Journal, res *Result) error {
	if p.SyncTo == nil || p.SyncTo.Path == "" {
		return nil
	}
	srcGD, okSrc := in.Source.Module.(agent.GraphDiscoverer)
	tgtGD, okTgt := in.Target.Module.(agent.GraphDiscoverer)
	if !okSrc || !okTgt || p.manifest == nil {
		return nil
	}
	srcFS, _ := in.Source.Machine.FS(ctx)
	tgtFS, err := in.Target.Machine.FS(ctx)
	if err != nil {
		return err
	}
	srcTree, _ := lineage.ReadTree(srcFS, in.Session.Path, p.Options.Limits)
	tgtTree, _ := lineage.ReadTree(tgtFS, p.SyncTo.Path, p.Options.Limits)
	srcHost, err := in.Source.Machine.For(ctx, in.Source.Module.Spec(), in.Source.Install, nil)
	if err != nil {
		return err
	}
	tgtHost, err := in.Target.Machine.For(ctx, in.Target.Module.Spec(), in.Target.Install, nil)
	if err != nil {
		return err
	}
	gOpts := agent.GraphOptions{IncludeChildren: p.Options.IncludeChildren(), IncludeForks: false, OnlyChildren: p.Options.OnlyChildren}
	srcGS, err := srcGD.DiscoverGraph(ctx, srcHost, in.Source.Install, in.Session, gOpts)
	if err != nil {
		return err
	}
	tgtGS, err := tgtGD.DiscoverGraph(ctx, tgtHost, in.Target.Install, *p.SyncTo, gOpts)
	if err != nil {
		return err
	}
	if len(srcGS.Nodes) <= 1 && srcTree == nil && tgtTree == nil {
		return nil
	}

	rootM := p.manifest
	treeID := rootM.TreeID
	if treeID == "" && srcTree != nil && srcTree.RootFamily == rootM.Family {
		treeID = srcTree.TreeID
	}
	if treeID == "" && tgtTree != nil && tgtTree.RootFamily == rootM.Family {
		treeID = tgtTree.TreeID
	}
	if treeID == "" {
		treeID = lineage.TreeIDForFamily(rootM.Family)
	}
	tm := lineage.NewTree(treeID, rootM.Family)
	if srcTree != nil && srcTree.TreeID == treeID && srcTree.RootFamily == rootM.Family {
		_ = tm.Merge(srcTree)
	}
	if tgtTree != nil && tgtTree.TreeID == treeID && tgtTree.RootFamily == rootM.Family {
		_ = tm.Merge(tgtTree)
	}
	now := j.Time.UTC()
	tm.UpdatedAt = now
	tm.UpsertNode(lineage.TreeNode{NodeFamily: rootM.Family, Title: p.Title})
	matches := matchGraphChildren(srcGS.Nodes, tgtGS.Nodes, nil)
	for i, sn := range srcGS.Nodes {
		if i == 0 || sn.Edge == ir.EdgeFork || matches[i] < 0 {
			continue
		}
		tn := tgtGS.Nodes[matches[i]]
		srcSum := fillGraphNodeSummary(sn, in.Source.Module, in.Source.Install, in.Session.CWD)
		tgtSum := fillGraphNodeSummary(tn, in.Target.Module, in.Target.Install, p.Target.CWD)
		srcM, _ := lineage.Read(srcFS, srcSum.Path, p.Options.Limits)
		tgtM, _ := lineage.Read(tgtFS, tgtSum.Path, p.Options.Limits)
		var cm *lineage.Manifest
		switch {
		case srcM != nil && tgtM != nil && srcM.Family == tgtM.Family:
			cm = srcM.Clone()
			if err := cm.Merge(tgtM); err != nil {
				continue
			}
		case srcM != nil:
			cm = srcM.Clone()
		case tgtM != nil:
			cm = tgtM.Clone()
		}
		if cm == nil {
			continue
		}
		cm.TreeID = treeID
		if cm.Validate() == nil {
			_ = writeNativeReceipt(ctx, j, tgtFS, in.Target, p.Target.Location, tgtSum.Path, tgtSum.Key, cm.ForBranch(cm.Branch).Encode())
			if srcFS != nil && srcSum.Path != "" && !(p.Source.Location == p.Target.Location && srcSum.Path == tgtSum.Path) {
				_ = j.WriteReceipt(srcFS, p.Source.Location, lineage.PathFor(srcSum.Path), cm.ForBranch(cm.Branch).Encode(), false)
			}
		}
	}
	if err := tm.Validate(); err != nil {
		return err
	}
	_ = j.WriteFile(tgtFS, p.Target.Location, lineage.TreePathFor(p.SyncTo.Path), tm.Encode(), 0o600)
	if srcFS != nil && in.Session.Path != "" && !(p.Source.Location == p.Target.Location && in.Session.Path == p.SyncTo.Path) {
		_ = j.WriteFile(srcFS, p.Source.Location, lineage.TreePathFor(in.Session.Path), tm.Encode(), 0o600)
	}
	return nil
}

func forkOperationID(base, forkID string, idx int) string {
	if base == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(base + "\x00" + forkID))
	cand := fmt.Sprintf("%s-f%d-%x", base, idx, sum[:4])
	if len(cand) <= 100 && validOperation.MatchString(cand) {
		return cand
	}
	return fmt.Sprintf("fork-%d-%x", idx, sum[:16])
}

func targetIDFromFiles(mp agent.MovePlan, srcID, targetRoot agent.SessionID) agent.SessionID {
	suffix := "/" + string(srcID) + ".jsonl"
	for _, f := range mp.Files {
		if strings.HasSuffix(f.From.Rel, suffix) {
			name := strings.TrimSuffix(path.Base(f.ToRel), ".jsonl")
			if name != "" {
				return agent.SessionID(name)
			}
		}
	}
	return srcID
}

func planNativeGraph(ctx context.Context, p *Plan, in Input, opt Options, srcHost agent.Host) error {
	src, tgt := in.Source, in.Target
	if src.Module.Spec().ID != tgt.Module.Spec().ID {
		return nil
	}
	gd, ok := src.Module.(agent.GraphDiscoverer)
	if !ok || (!opt.IncludeChildren() && !opt.WithForks) {
		return nil
	}
	gs, err := gd.DiscoverGraph(ctx, srcHost, src.Install, in.Session, agent.GraphOptions{
		IncludeChildren: opt.IncludeChildren(),
		IncludeForks:    opt.WithForks,
		OnlyChildren:    opt.OnlyChildren,
	})
	if err != nil || (len(gs.Nodes) <= 1 && len(gs.NotePaths) == 0) {
		return nil
	}
	action := "move"
	if p.NoWork {
		action = graphActionSame
	} else if len(p.SetAside) > 0 {
		action = "update"
	}
	gp := &GraphPlan{
		RootID:  in.Session.Key.Session,
		summary: gs,
	}
	depths := make(map[agent.SessionID]int, len(gs.Nodes))
	for _, gn := range gs.Nodes {
		depths[gn.Key.Session] = gn.Depth
	}
	hasForks := false
	for i, gn := range gs.Nodes {
		if i > 0 && gn.Edge == ir.EdgeFork {
			hasForks = true
			continue
		}
		np := GraphNodePlan{
			SourceID:       gn.Key.Session,
			ParentSourceID: gn.ParentID,
			DesktopID:      gn.DesktopID,
			Edge:           gn.Edge,
			Depth:          depths[gn.Key.Session],
			Name:           gn.Name,
			Title:          gn.Title,
			Role:           gn.Role,
			TypeName:       gn.TypeName,
			SourceCWD:      gn.Workspace.CWD,
			TargetCWD:      p.Target.CWD,
			GitBranch:      gn.Workspace.GitBranch,
			AddedDirs:      gn.Workspace.AddedDirs,
			Status:         gn.Status,
			Live:           gn.Live.State == agent.Live,
			Action:         action,
		}
		if i == 0 {
			np.TargetID = p.Placement.Key.Session
		} else {
			if gn.ParentID != "" {
				np.ParentTargetID = targetIDFromFiles(p.Files, gn.ParentID, p.Placement.Key.Session)
			}
			if gn.Live.State == agent.Live && !opt.Fork {
				switch liveChildGate(ctx, p, in, opt, srcHost, gn) {
				case childSkip:
					if agent.InstallsViaVendor(src.Module) {
						appendUniqueWarning(p, fmt.Sprintf("bundled live sub-session %q (%s) moves as a snapshot with the root conversation under --skip-live", nonEmpty(gn.Title, string(gn.Key.Session)), gn.Key.Session))
					} else {
						np.Skipped = true
						np.SkipReason = "live (--skip-live)"
						np.Action = graphActionSkip
						appendUniqueWarning(p, fmt.Sprintf("skipping live sub-session %q (%s) per --skip-live", nonEmpty(gn.Title, string(gn.Key.Session)), gn.Key.Session))
					}
				case childBlocks:
					p.Blockers = append(p.Blockers, fmt.Sprintf("sub-session %q (%s) is open on %s; close it or pass --skip-live", nonEmpty(gn.Title, string(gn.Key.Session)), gn.Key.Session, src.Machine.Name))
				}
			}
			if !np.Skipped {
				np.TargetID = targetIDFromFiles(p.Files, gn.Key.Session, p.Placement.Key.Session)
			}
		}
		gp.Nodes = append(gp.Nodes, np)
	}

	// Map shared notes to target paths if placed natively.
	for _, f := range p.Files.Files {
		if strings.Contains(f.ToRel, "/notes/") {
			gp.SharedNotes = append(gp.SharedNotes, tgt.Machine.Path().Join(tgt.Install.Root(f.ToRoot), fromSlash(tgt.Machine.Path(), f.ToRel)))
		}
	}

	if hasForks && opt.WithForks {
		var tgtCopies []Copy
		if tgtHost, herr := tgt.Machine.For(ctx, tgt.Module.Spec(), tgt.Install, nil); herr == nil {
			if listing, lerr := tgt.Module.List(ctx, tgtHost, tgt.Install); lerr == nil {
				tgtFS, _ := tgt.Machine.FS(ctx)
				for _, ts := range listing.Sessions {
					var lin *lineage.Manifest
					if tgtFS != nil && ts.Path != "" {
						lin, _ = lineage.Read(tgtFS, ts.Path, opt.Limits)
					}
					tgtCopies = append(tgtCopies, Copy{Summary: ts, Lineage: lin})
				}
			}
		}
		srcFS, _ := src.Machine.FS(ctx)
		forkIdx := 0
		for _, gn := range gs.Nodes {
			if gn.Edge != ir.EdgeFork {
				continue
			}
			if gn.Live.State == agent.Live && !opt.Fork && opt.SkipLive {
				appendUniqueWarning(p, fmt.Sprintf("skipping live branch %q (%s) per --skip-live", nonEmpty(gn.Title, string(gn.Key.Session)), gn.Key.Session))
				gp.Nodes = append(gp.Nodes, GraphNodePlan{
					SourceID:       gn.Key.Session,
					ParentSourceID: gn.ParentID,
					ParentTargetID: p.Placement.Key.Session,
					DesktopID:      gn.DesktopID,
					Edge:           ir.EdgeFork,
					Depth:          1,
					Name:           gn.Name,
					Title:          nonEmpty(gn.Title, string(gn.Key.Session)),
					Role:           gn.Role,
					TypeName:       gn.TypeName,
					SourceCWD:      nonEmpty(gn.Workspace.CWD, in.Session.CWD),
					TargetCWD:      p.Target.CWD,
					GitBranch:      gn.Workspace.GitBranch,
					AddedDirs:      gn.Workspace.AddedDirs,
					Status:         gn.Status,
					Live:           true,
					Skipped:        true,
					SkipReason:     "live (--skip-live)",
					Action:         graphActionSkip,
				})
				continue
			}
			forkIdx++
			fin := in
			fin.Session = gn.Summary
			if fin.Session.Key.Agent == "" {
				fin.Session.Key.Agent = src.Module.Spec().ID
			}
			if fin.Session.Key.Profile == "" {
				fin.Session.Key.Profile = src.Install.ProfileID()
			}
			if fin.Session.CWD == "" {
				fin.Session.CWD = nonEmpty(gn.Workspace.CWD, in.Session.CWD)
			}
			if fin.Session.Title == "" {
				fin.Session.Title = nonEmpty(gn.Title, gn.Name)
			}
			fin.Live = gn.Live
			fin.Lineage = nil
			if srcFS != nil && fin.Session.Path != "" {
				fin.Lineage, _ = lineage.Read(srcFS, fin.Session.Path, opt.Limits)
			}
			fin.Copies = tgtCopies
			if fin.Session.CWD != "" && fin.Session.CWD != in.Session.CWD {
				if sts, gerr := src.Machine.GitProbe(ctx, []string{fin.Session.CWD}, in.Worktrees); gerr == nil && len(sts) > 0 {
					fin.Git = &sts[0]
					fin.GitErr = sts[0].Error
				} else {
					fin.Git = nil
				}
			}
			fopt := opt
			fopt.WithForks = false
			fopt.OnlyChildren = nil
			fopt.TargetSession = ""
			if src.Machine.Name == tgt.Machine.Name && fin.Session.CWD != "" &&
				(opt.TargetDir == "" || realIntended(opt.TargetDir) == realIntended(in.Session.CWD)) {
				fopt.TargetDir = fin.Session.CWD
			}
			fopt.OperationID = forkOperationID(p.OperationID, string(gn.Key.Session), forkIdx)
			fp, ferr := Build(ctx, fin, fopt)
			if ferr != nil {
				return ferr
			}
			p.nativeForks = append(p.nativeForks, fp)
			p.nativeForkInputs = append(p.nativeForkInputs, fin)
			for _, b := range fp.Blockers {
				if !slices.Contains(p.Blockers, b) {
					p.Blockers = append(p.Blockers, b)
				}
			}
			for _, w := range fp.Warnings {
				appendUniqueWarning(p, w)
			}
			p.Bytes += fp.Bytes
			fAction := "move"
			if fp.NoWork {
				fAction = graphActionSame
			} else if len(fp.SetAside) > 0 {
				fAction = "update"
			}
			gp.Nodes = append(gp.Nodes, GraphNodePlan{
				SourceID:       gn.Key.Session,
				TargetID:       fp.Placement.Key.Session,
				ParentSourceID: gn.ParentID,
				ParentTargetID: p.Placement.Key.Session,
				DesktopID:      gn.DesktopID,
				Edge:           ir.EdgeFork,
				Depth:          1,
				Name:           gn.Name,
				Title:          nonEmpty(gn.Title, string(gn.Key.Session)),
				Role:           gn.Role,
				TypeName:       gn.TypeName,
				SourceCWD:      fin.Session.CWD,
				TargetCWD:      fp.Target.CWD,
				GitBranch:      gn.Workspace.GitBranch,
				AddedDirs:      gn.Workspace.AddedDirs,
				Status:         gn.Status,
				Live:           gn.Live.State == agent.Live,
				Action:         fAction,
			})
		}
	}

	if p.NoWork {
		for _, fp := range p.nativeForks {
			if !fp.NoWork {
				p.NoWork = false
				break
			}
		}
	}
	p.Graph = gp
	return nil
}

func applyNativeForks(ctx context.Context, p *Plan, in Input, env Env, j *journal.Journal, tgtHost agent.Host, res *Result, step func(string)) error {
	if p.Graph != nil && len(p.nativeForks) == 0 {
		populateNativeGraphResult(p, in, "", res)
		return nil
	}
	if len(p.nativeForks) == 0 {
		return nil
	}
	forkMainDsts := make([]string, len(p.nativeForks))
	forkSrcLines := make([]string, len(p.nativeForks))
	forkTgtLines := make([]string, len(p.nativeForks))
	forkManifests := make([]*lineage.Manifest, len(p.nativeForks))
	for i, fp := range p.nativeForks {
		fin := p.nativeForkInputs[i]
		forkStart := 85 + i*12/len(p.nativeForks)
		forkEnd := 85 + (i+1)*12/len(p.nativeForks)
		forkEnv := env
		forkEnv.ProgressDetail = nil
		forkCtx := WithProgressDetail(ctx, func(u ProgressUpdate) {
			u.Percent = forkStart + u.Percent*(forkEnd-forkStart)/100
			u.Label = fmt.Sprintf("fork %d / %d: %s", i+1, len(p.nativeForks), u.Label)
			emitProgress(ctx, env, u)
		})
		emitProgress(ctx, env, ProgressUpdate{
			Label:   fmt.Sprintf("transferring fork %d / %d (%s)", i+1, len(p.nativeForks), fp.Title),
			Phase:   "forks",
			Done:    i + 1,
			Total:   len(p.nativeForks),
			Percent: forkStart,
		})
		j.AddKey(fp.Placement.Key)
		if err := applyRepo(forkCtx, fp, fin, forkEnv, j, res, step); err != nil {
			return err
		}
		if fp.NoWork && fp.SyncTo != nil {
			if err := recordSync(ctx, fp, fin, j, res); err != nil {
				return err
			}
			forkMainDsts[i] = fp.SyncTo.Path
			forkSrcLines[i] = fp.sourceLine
			forkTgtLines[i] = fp.targetLine
			forkManifests[i] = fp.manifest
			continue
		}
		fres := &Result{}
		forkDst, forkSrcHead, forkTgtHead, err := install(forkCtx, fp, fin, forkEnv, j, fres, step)
		if err != nil {
			return err
		}
		res.Files += fres.Files
		res.Bytes += fres.Bytes
		res.Secrets.Merge(fres.Secrets)
		res.SetAside = append(res.SetAside, fres.SetAside...)
		if err := vendorInstall(ctx, fin.Target, tgtHost, j, fp.Placement); err != nil {
			return err
		}
		if err := recordLineage(ctx, fp, fin, j, forkDst, forkSrcHead, forkTgtHead, res); err != nil {
			return err
		}
		if pi, ok := fin.Target.Module.(agent.PostInstaller); ok && !agent.InstallsViaVendor(fin.Target.Module) {
			if err := pi.AfterInstall(ctx, tgtHost, fin.Target.Install, fp.Placement.Key, fp.Placement); err != nil {
				res.Warnings = append(res.Warnings, "after installing fork: "+err.Error())
			}
		}
		forkMainDsts[i] = forkDst
		forkSrcLines[i] = fp.sourceLine
		forkTgtLines[i] = fp.targetLine
		forkManifests[i] = fp.manifest
	}
	rootDst := ""
	if p.SyncTo != nil {
		rootDst = p.SyncTo.Path
	} else {
		for _, f := range p.Files.Files {
			if f.From.Role == agent.RoleMain {
				rootDst = in.Target.Machine.Path().Join(in.Target.Install.Root(f.ToRoot), fromSlash(in.Target.Machine.Path(), f.ToRel))
				break
			}
		}
	}
	if err := recordNativeGraphForks(ctx, p, in, j, rootDst, p.manifest, forkMainDsts, forkSrcLines, forkTgtLines, forkManifests, res); err != nil {
		return fmt.Errorf("recording fork tree lineage: %w", err)
	}
	populateNativeGraphResult(p, in, rootDst, res)
	return nil
}

func recordNativeGraphForks(
	ctx context.Context,
	p *Plan,
	in Input,
	j *journal.Journal,
	mainDst string,
	rootM *lineage.Manifest,
	forkDsts, forkSrcLines, forkTgtLines []string,
	forkManifests []*lineage.Manifest,
	res *Result,
) error {
	if rootM == nil || len(p.nativeForks) == 0 {
		return nil
	}
	srcFS, _ := in.Source.Machine.FS(ctx)
	tgtFS, err := in.Target.Machine.FS(ctx)
	if err != nil {
		tgtFS = host.LocalFS()
	}
	srcTree, _ := lineage.ReadTree(srcFS, in.Session.Path, p.Options.Limits)
	tgtTree, _ := lineage.ReadTree(tgtFS, mainDst, p.Options.Limits)
	treeID := rootM.TreeID
	if treeID == "" && srcTree != nil && srcTree.RootFamily == rootM.Family {
		treeID = srcTree.TreeID
	}
	if treeID == "" && tgtTree != nil && tgtTree.RootFamily == rootM.Family {
		treeID = tgtTree.TreeID
	}
	if treeID == "" {
		treeID = lineage.TreeIDForFamily(rootM.Family)
	}
	tm := lineage.NewTree(treeID, rootM.Family)
	if srcTree != nil && srcTree.TreeID == treeID && srcTree.RootFamily == rootM.Family {
		_ = tm.Merge(srcTree)
	}
	if tgtTree != nil && tgtTree.TreeID == treeID && tgtTree.RootFamily == rootM.Family {
		_ = tm.Merge(tgtTree)
	}
	now := j.Time.UTC()
	tm.UpdatedAt = now
	tm.UpsertNode(lineage.TreeNode{NodeFamily: rootM.Family, Title: nonEmpty(p.Placement.Title, p.Title)})
	if in.Session.Key.Session != "" && in.Session.Path != "" {
		tm.UpsertReplica(rootM.Family, lineage.TreeReplica{Endpoint: p.Source.ID, Binding: in.Source.Install.BindingID(), Key: in.Session.Key, Path: in.Session.Path, CWD: in.Session.CWD, Line: p.sourceLine, UpdatedAt: now})
	}
	if p.Placement.Key.Session != "" && mainDst != "" {
		tm.UpsertReplica(rootM.Family, lineage.TreeReplica{Endpoint: p.Target.ID, Binding: in.Target.Install.BindingID(), Key: p.Placement.Key, Path: mainDst, CWD: p.Target.CWD, Line: p.targetLine, UpdatedAt: now})
	}
	for i, fp := range p.nativeForks {
		fin := p.nativeForkInputs[i]
		fm := forkManifests[i]
		if fm == nil {
			continue
		}
		tm.UpsertNode(lineage.TreeNode{
			NodeFamily:   fm.Family,
			ParentFamily: rootM.Family,
			Edge:         ir.EdgeFork,
			Title:        fp.Title,
		})
		if fin.Session.Key.Session != "" && fin.Session.Path != "" {
			tm.UpsertReplica(fm.Family, lineage.TreeReplica{
				Endpoint:  p.Source.ID,
				Binding:   fin.Source.Install.BindingID(),
				Key:       fin.Session.Key,
				Path:      fin.Session.Path,
				CWD:       fin.Session.CWD,
				Line:      forkSrcLines[i],
				UpdatedAt: now,
			})
		}
		if fp.Placement.Key.Session != "" && forkDsts[i] != "" {
			tm.UpsertReplica(fm.Family, lineage.TreeReplica{
				Endpoint:  p.Target.ID,
				Binding:   fin.Target.Install.BindingID(),
				Key:       fp.Placement.Key,
				Path:      forkDsts[i],
				CWD:       fp.Target.CWD,
				Line:      forkTgtLines[i],
				UpdatedAt: now,
			})
		}
	}
	if err := tm.Validate(); err != nil {
		return err
	}
	encoded := tm.Encode()
	if mainDst != "" {
		if err := j.WriteFile(tgtFS, p.Target.Location, lineage.TreePathFor(mainDst), encoded, 0o600); err != nil {
			return err
		}
	}
	if srcFS != nil && in.Session.Path != "" && (lineage.TreePathFor(in.Session.Path) != lineage.TreePathFor(mainDst) || p.Source.Location != p.Target.Location) {
		if err := j.WriteFile(srcFS, p.Source.Location, lineage.TreePathFor(in.Session.Path), encoded, 0o600); err != nil {
			res.Warnings = append(res.Warnings, "source tree manifest acknowledgement pending: "+err.Error())
		}
	}
	return nil
}

func populateNativeGraphResult(p *Plan, in Input, mainDst string, res *Result) {
	if p.Graph == nil {
		return
	}
	if mainDst == "" && p.SyncTo != nil {
		mainDst = p.SyncTo.Path
	}
	gr := &GraphResult{
		NotePaths: slices.Clone(p.Graph.SharedNotes),
	}
	for _, np := range p.Graph.Nodes {
		if np.Skipped {
			continue
		}
		pathOut := ""
		if np.SourceID == p.Graph.RootID {
			pathOut = mainDst
		}
		gr.Nodes = append(gr.Nodes, GraphNodeResult{
			SourceID: np.SourceID,
			TargetID: np.TargetID,
			Edge:     np.Edge,
			Title:    np.Title,
			CWD:      np.TargetCWD,
			Action:   np.Action,
			Path:     pathOut,
		})
	}
	res.Graph = gr
}
