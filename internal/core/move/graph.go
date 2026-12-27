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
	"time"

	"github.com/roeehrl/hopsesh/internal/core/audit"
	"github.com/roeehrl/hopsesh/internal/core/convert"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/launch"
	"github.com/roeehrl/hopsesh/internal/core/scan"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// GraphNodePlan describes one node's planned conversion inside a session tree transfer.
type GraphNodePlan struct {
	SourceID       agent.SessionID `json:"sourceId"`
	TargetID       agent.SessionID `json:"targetId,omitempty"`
	ParentSourceID agent.SessionID `json:"parentSourceId,omitempty"`
	ParentTargetID agent.SessionID `json:"parentTargetId,omitempty"`
	DesktopID      string          `json:"desktopId,omitempty"`
	Edge           ir.EdgeKind     `json:"edge,omitempty"`
	Depth          int             `json:"depth,omitempty"`
	Name           string          `json:"name,omitempty"`
	Title          string          `json:"title,omitempty"`
	Role           string          `json:"role,omitempty"`
	TypeName       string          `json:"typeName,omitempty"`
	SourceCWD      string          `json:"sourceCwd,omitempty"`
	TargetCWD      string          `json:"targetCwd,omitempty"`
	GitBranch      string          `json:"gitBranch,omitempty"`
	AddedDirs      []string        `json:"addedDirs,omitempty"`
	Status         string          `json:"status,omitempty"`
	Live           bool            `json:"live,omitempty"`
	Skipped        bool            `json:"skipped,omitempty"`
	SkipReason     string          `json:"skipReason,omitempty"`
	Action         string          `json:"action,omitempty"`
	ArchivePath    string          `json:"archivePath,omitempty"`
	Report         *convert.Report `json:"report,omitempty"`
}

// GraphPlan holds the complete planned session tree (root, children, optional forks,
// shared notes, and pre-allocated target mappings).
type GraphPlan struct {
	RootID      agent.SessionID     `json:"rootId"`
	TreeID      string              `json:"treeId,omitempty"`
	TreePath    string              `json:"treePath,omitempty"`
	Nodes       []GraphNodePlan     `json:"nodes"`
	SharedNotes []string            `json:"sharedNotes,omitempty"`
	Report      convert.GraphReport `json:"report"`

	summary    agent.GraphSummary
	graph      ir.SessionGraph
	converted  convert.GraphResult
	targetIDs  map[string]agent.SessionID
	targetCWDs map[string]string
	noteDir    string
	rt         *graphRoundTripState
}

// GraphNodeResult records one written node in a completed tree transfer.
type GraphNodeResult struct {
	SourceID agent.SessionID `json:"sourceId"`
	TargetID agent.SessionID `json:"targetId"`
	Edge     ir.EdgeKind     `json:"edge,omitempty"`
	Title    string          `json:"title,omitempty"`
	CWD      string          `json:"cwd,omitempty"`
	Action   string          `json:"action,omitempty"`
	Path     string          `json:"path,omitempty"`
	Archive  string          `json:"archive,omitempty"`
}

// GraphResult describes all nodes and shared notes written during a tree transfer.
type GraphResult struct {
	Nodes     []GraphNodeResult `json:"nodes"`
	NotePaths []string          `json:"notePaths,omitempty"`
}

func buildGraphContinue(
	ctx context.Context,
	p *Plan,
	in Input,
	opt Options,
	srcHost agent.Host,
	targetHost agent.Host,
	gs agent.GraphSummary,
	gr agent.GraphReader,
	rootSeg *ir.Segment,
	fullRootNodes []ir.Node,
	rootCapacity ir.Capacity,
) (*Plan, error) {
	src, tgt := in.Source, in.Target
	spec := tgt.Module.Spec()
	writer := tgt.Module.(agent.Writer)
	cp := p.Continue

	if p.OperationID == "" {
		p.OperationID = inOperation(in, opt)
	}

	// Enforce D6: fail fast on open children unless --skip-live (or a client's fork option) is requested.
	skipped := map[string]string{}
	bySummaryID := make(map[string]agent.GraphNodeSummary, len(gs.Nodes))
	for _, gn := range gs.Nodes {
		bySummaryID[string(gn.Key.Session)] = gn
	}
	for i := 1; i < len(gs.Nodes); i++ {
		gn := gs.Nodes[i]
		sid := string(gn.Key.Session)
		if reason, ancSkipped := skipped[string(gn.ParentID)]; ancSkipped {
			skipped[sid] = "ancestor skipped (" + reason + ")"
			continue
		}
		if gn.Live.State == agent.Live && !opt.Fork {
			switch liveChildGate(ctx, p, in, opt, srcHost, gn) {
			case childSkip:
				skipped[sid] = "live (--skip-live)"
				p.Warnings = append(p.Warnings, fmt.Sprintf("skipping live sub-session %q (%s) per --skip-live", nonEmpty(gn.Title, sid), sid))
			case childBlocks:
				p.Blockers = append(p.Blockers, fmt.Sprintf("sub-session %q (%s) is open on %s; close it or pass --skip-live", nonEmpty(gn.Title, sid), sid, src.Machine.Name))
			}
		}
		if _, isSkipped := skipped[sid]; !isSkipped {
			planMissingChildCWD(p, in, opt, targetHost, gn, skipped)
		}
	}

	skipSet := make(map[string]bool, len(skipped))
	for sid := range skipped {
		skipSet[sid] = true
	}
	gOpts := agent.GraphOptions{
		IncludeChildren: opt.IncludeChildren(),
		IncludeForks:    opt.WithForks,
		OnlyChildren:    opt.OnlyChildren,
		Summary:         &gs,
		Skip:            skipSet,
		Progress: func(done, total int, _ string) {
			if total <= 0 {
				return
			}
			emitProgress(ctx, Env{}, ProgressUpdate{
				Label:   fmt.Sprintf("reading sub-sessions (%d / %d)…", done, total),
				Phase:   "plan",
				Done:    done,
				Total:   total,
				Percent: 15 + done*40/total,
			})
		},
	}
	fullGraph, err := gr.ReadGraph(ctx, srcHost, src.Install, in.Session, nil, gOpts)
	if err != nil {
		return nil, fmt.Errorf("reading session graph: %w", err)
	}

	// Filter out skipped nodes cleanly and keep a connected tree.
	keptNodes := make([]ir.SessionNode, 0, len(fullGraph.Nodes))
	for _, n := range fullGraph.Nodes {
		if _, isSkipped := skipped[n.ID]; isSkipped {
			continue
		}
		if n.ParentID != "" {
			if _, pSkipped := skipped[n.ParentID]; pSkipped {
				skipped[n.ID] = "parent skipped"
				continue
			}
		}
		keptNodes = append(keptNodes, n)
	}
	// Replace root's filtered/tail-selected segment nodes (e.g. if Append/relateContinue trimmed it)
	// and keep root desktop metadata (e.g. AddedDirs) when present on discovery summary.
	for i := range keptNodes {
		if keptNodes[i].ID == fullGraph.RootID {
			keptNodes[i].Segment.Nodes = rootSeg.Nodes
			if len(keptNodes[i].Workspace.AddedDirs) == 0 && len(gs.Nodes) > 0 {
				keptNodes[i].Workspace.AddedDirs = gs.Nodes[0].Workspace.AddedDirs
			}
			break
		}
	}

	emitProgress(ctx, Env{}, ProgressUpdate{Label: "checking destination and history…", Phase: "plan", Percent: 56})
	rt, err := prepareGraphRoundTrip(ctx, p, in, opt, srcHost, targetHost, gs, &fullGraph, keptNodes, skipped, bySummaryID, rootCapacity)
	if err != nil {
		return nil, err
	}
	if len(skipped) > 0 {
		filtered := keptNodes[:0]
		for _, n := range keptNodes {
			if _, isSkipped := skipped[n.ID]; isSkipped {
				continue
			}
			if n.ParentID != "" {
				if pReason, pSkipped := skipped[n.ParentID]; pSkipped {
					skipped[n.ID] = "parent skipped (" + pReason + ")"
					delete(rt.children, n.ID)
					continue
				}
			}
			filtered = append(filtered, n)
		}
		keptNodes = filtered
	}

	filteredGraph := ir.SessionGraph{
		RootID:      fullGraph.RootID,
		Nodes:       keptNodes,
		Notes:       fullGraph.Notes,
		SharedTasks: fullGraph.SharedTasks,
	}
	if err := filteredGraph.Validate(); err != nil {
		return nil, fmt.Errorf("validating filtered session graph: %w", err)
	}

	targetIDs := map[string]agent.SessionID{
		fullGraph.RootID: p.Placement.Key.Session,
	}
	targetCWDs := map[string]string{
		fullGraph.RootID: p.Target.CWD,
	}
	for _, n := range filteredGraph.Nodes {
		if n.ID == fullGraph.RootID {
			continue
		}
		pc := rt.children[n.ID]
		if pc == nil {
			continue
		}
		targetIDs[n.ID] = pc.targetID
		targetCWDs[n.ID] = pc.targetCWD
	}

	noteDir := sharedNotesDir(targetHost.Path(), tgt.Install.Main(), spec.ID, p.Placement.Key.Session)
	sharedNotes := make([]string, 0, len(filteredGraph.Notes))
	for _, note := range filteredGraph.Notes {
		rel := strings.TrimPrefix(path.Clean(strings.ReplaceAll(note.RelPath, `\`, "/")), "/")
		if rel == "" || rel == "." || strings.HasPrefix(rel, "../") {
			continue
		}
		sharedNotes = append(sharedNotes, targetHost.Path().Join(append([]string{noteDir}, strings.Split(rel, "/")...)...))
	}

	var redact func([]byte) ([]byte, int)
	if opt.Redact {
		redact = scan.Redact
	}
	prof := writer.Profile(tgt.Install)
	fidelity := opt.Fidelity
	if opt.Bounded {
		fidelity = convert.History
	}

	specs := make(map[string]convert.GraphNodeSpec, len(filteredGraph.Nodes))
	rootMaps := p.Placement.Mappings
	for _, n := range filteredGraph.Nodes {
		tid := targetIDs[n.ID]
		tcwd := targetCWDs[n.ID]
		archivePath := targetHost.Path().Join(tgt.Install.Main(), "hopsesh", "archives", string(tid)+".jsonl")

		nodeCap := rootCapacity
		skipConv := false
		if n.ID == filteredGraph.RootID {
			skipConv = rt.rootAction == graphActionSame
		} else if pc := rt.children[n.ID]; pc != nil {
			nodeCap = pc.capacity
			skipConv = pc.relation == graphActionSame
		}
		limitVal := nodeCap.Allowance()
		ns := convert.GraphNodeSpec{
			TargetID:     string(tid),
			DesktopID:    bySummaryID[n.ID].DesktopID,
			TargetCWD:    tcwd,
			TargetBranch: nonEmpty(n.Workspace.GitBranch, cp.header.GitBranch),
			Window:       nodeCap.EffectiveWindow(),
			Limit:        &limitVal,
			Capacity:     nodeCap,
			ArchivePath:  archivePath,
			Mappings:     rootMaps,
			SkipConvert:  skipConv,
		}
		if skipConv {
			ns.ArchivePath = ""
		}
		if n.ID == filteredGraph.RootID {
			ns.ExtraRules = instructionRules(p, srcHost, src, in.Session.CWD, opt)
			ns.Missing = instructionGaps(src.Module.Spec(), spec, tcwd)
		} else if n.Workspace.CWD != "" && n.Workspace.CWD != tcwd {
			ns.Mappings = append(append([]agent.Mapping(nil), rootMaps...), agent.Mapping{From: n.Workspace.CWD, To: tcwd})
		}
		if !skipConv {
			if err := agent.CheckSpace(targetHost.FS(), archivePath, int64(len(n.Segment.Nodes)*128+1024)); err != nil {
				p.Blockers = append(p.Blockers, err.Error())
			}
		}
		specs[n.ID] = ns
	}

	// Archive for the root preserves fullNodes even if ContinuePlan appends a delta.
	rootArchiveNodes := fullRootNodes
	if len(rootArchiveNodes) == 0 {
		rootArchiveNodes = rootSeg.Nodes
	}
	gReq := convert.GraphRequest{
		Graph:            filteredGraph,
		From:             cp.From,
		FromVersion:      in.Session.AgentVersion,
		To:               spec.Name,
		SourceLoc:        src.Machine.Name,
		TargetLoc:        tgt.Machine.Name,
		TargetOS:         p.Target.OS,
		Fidelity:         fidelity,
		Native:           opt.Native && prof.NativeReplay,
		IncludeGenerated: true,
		Note:             opt.Note,
		ToolNames:        spec.Tools,
		SubagentHint:     subagentHintFor(spec.ID),
		SharedNotes:      sharedNotes,
		Limits:           opt.Limits,
		Redact:           redact,
		Nodes:            specs,
		Ctx:              ctx,
		Progress: func(done, total int, _ string) {
			if total <= 0 {
				return
			}
			emitProgress(ctx, Env{}, ProgressUpdate{
				Label:   fmt.Sprintf("converting sub-sessions (%d / %d)…", done, total),
				Phase:   "plan",
				Done:    done,
				Total:   total,
				Percent: 60 + done*35/total,
			})
		},
	}
	gRes, err := convert.GraphConvert(gReq)
	if err != nil {
		return nil, err
	}

	// Re-build archives using full node histories when delta trimmed root or an appended child.
	if len(rootArchiveNodes) != len(rootSeg.Nodes) && rt.rootAction != graphActionSame {
		rootSpec := specs[filteredGraph.RootID]
		bf := briefingFor(p, srcHost, src, in.Session, spec, tgt.Machine.Name, p.Target.CWD, opt)
		bf.Roster = rosterLinks(filteredGraph, targetIDs, targetCWDs, specs)
		bf.SharedNotes = sharedNotes
		bf.SubagentHint = gReq.SubagentHint
		if arch, aerr := convert.Archive(rootArchiveNodes, convert.Request{
			Nodes:    rootArchiveNodes,
			From:     cp.From,
			To:       spec.Name,
			Fidelity: fidelity,
			Mappings: rootSpec.Mappings,
			Redact:   redact,
			Briefing: bf,
			Limits:   opt.Limits,
		}); aerr == nil {
			rootConv := gRes.Nodes[filteredGraph.RootID]
			rootConv.Archive = arch
			gRes.Nodes[filteredGraph.RootID] = rootConv
		}
	}
	for id, pc := range rt.children {
		if pc.relation == graphActionAppend && len(pc.fullNodes) != len(pc.deltaNodes) {
			cspec := specs[id]
			if conv, ok := gRes.Nodes[id]; ok {
				if arch, aerr := convert.Archive(pc.fullNodes, convert.Request{
					Nodes:    pc.fullNodes,
					From:     cp.From,
					To:       spec.Name,
					Fidelity: fidelity,
					Mappings: cspec.Mappings,
					Redact:   redact,
					Limits:   opt.Limits,
				}); aerr == nil {
					conv.Archive = arch
					gRes.Nodes[id] = conv
				}
			}
		}
	}

	if rt.rootAction != graphActionSame {
		rootConv := gRes.Nodes[filteredGraph.RootID]
		cp.items = rootConv.Result.Items
		cp.archive = rootConv.Archive
		cp.Report = rootConv.Result.Report
		for _, it := range cp.items {
			if it.Node == "hopsesh/briefing" || strings.Contains(it.Text, "[hopsesh] This conversation was moved") {
				cp.Briefing = it.Text
			}
		}
	} else {
		cp.items = nil
		cp.archive = nil
		cp.Report = convert.Report{Fidelity: fidelity, Capacity: rootCapacity}
	}

	// Each node's report goes on its node (np.Report below), so the plan's totals leave
	// out the per-node list instead of printing every report twice.
	report := gRes.Report
	report.PerNode = nil
	gp := &GraphPlan{
		RootID:      in.Session.Key.Session,
		TreeID:      rt.treeID,
		SharedNotes: sharedNotes,
		Report:      report,
		summary:     gs,
		graph:       filteredGraph,
		converted:   gRes,
		targetIDs:   targetIDs,
		targetCWDs:  targetCWDs,
		noteDir:     noteDir,
		rt:          rt,
	}

	// Build summary node plans covering both converted nodes and any skipped nodes.
	nodeByID := make(map[string]ir.SessionNode, len(filteredGraph.Nodes))
	for _, n := range filteredGraph.Nodes {
		nodeByID[n.ID] = n
	}
	for _, gn := range gs.Nodes {
		sid := string(gn.Key.Session)
		np := GraphNodePlan{
			SourceID:       gn.Key.Session,
			ParentSourceID: gn.ParentID,
			DesktopID:      gn.DesktopID,
			Edge:           gn.Edge,
			Depth:          gn.Depth,
			Name:           gn.Name,
			Title:          gn.Title,
			Role:           gn.Role,
			TypeName:       gn.TypeName,
			SourceCWD:      gn.Workspace.CWD,
			GitBranch:      gn.Workspace.GitBranch,
			AddedDirs:      gn.Workspace.AddedDirs,
			Status:         gn.Status,
			Live:           gn.Live.State == agent.Live,
		}
		if reason, isSkipped := skipped[sid]; isSkipped {
			np.Skipped = true
			np.SkipReason = reason
			np.Action = "skip"
			gp.Nodes = append(gp.Nodes, np)
			continue
		}
		np.TargetID = targetIDs[sid]
		if gn.ParentID != "" {
			np.ParentTargetID = targetIDs[string(gn.ParentID)]
		}
		np.TargetCWD = targetCWDs[sid]
		if gn.Key.Session == in.Session.Key.Session {
			np.Action = rt.rootAction
		} else if pc := rt.children[sid]; pc != nil {
			np.Action = pc.relation
		} else {
			np.Action = graphActionNew
		}
		np.ArchivePath = specs[sid].ArchivePath
		if np.Action != graphActionSame {
			if conv, ok := gRes.Nodes[sid]; ok {
				rep := conv.Result.Report
				np.Report = &rep
			}
		}
		gp.Nodes = append(gp.Nodes, np)
	}

	p.Graph = gp
	planContinueWarnings(p, in, opt)
	planRoundTrip(p, in, opt)
	p.NewName = launch.SessionName(p.Title, tgt.Machine.Name)
	prompt := ""
	if opt.Go {
		prompt = "Continue."
	}
	p.resumeOpts = agent.ResumeOptions{
		RemoteControl: opt.RemoteControl && agent.Has(tgt.Module, agent.CapRemoteControl),
		Name:          p.NewName,
		Prompt:        prompt,
		App:           opt.App && agent.Has(tgt.Module, agent.CapApp),
	}
	p.appRemoteControl()
	if p.resumeOpts.App {
		if tgt.Install.Profile != nil && !tgt.Install.Profile.Default {
			p.Blockers = append(p.Blockers, "desktop opening cannot select an account profile; use a terminal")
		}
		if checker, ok := tgt.Module.(agent.AppChecker); ok {
			if err := checker.CheckApp(tgt.Install, p.Placement.Key, p.resumeOpts); err != nil {
				p.Blockers = append(p.Blockers, err.Error())
			}
		}
	}
	p.Resume = tgt.Module.Resume(tgt.Install, p.Placement.Key, p.Placement, p.resumeOpts)
	if p.Placement.TargetStore != "" && len(p.Resume.Argv) == 0 {
		appendUniqueWarning(p, storeLandingWarning(tgt.Module, tgt.Install, p.Placement.TargetStore))
	}
	emitProgress(ctx, Env{}, ProgressUpdate{Label: "finalizing plan…", Phase: "plan", Percent: 98})
	planNative(ctx, p, in, opt)
	return p, nil
}

func applyGraphContinue(
	ctx context.Context,
	p *Plan,
	in Input,
	env Env,
	j *journal.Journal,
	h agent.Host,
	res *Result,
	step func(string),
) (*Result, error) {
	tgt := in.Target
	src := in.Source
	cp := p.Continue
	gp := p.Graph
	spec := tgt.Module.Spec()

	if err := verifyGraphPreflight(ctx, p, in, h); err != nil {
		return res, err
	}

	gw, hasGW := tgt.Module.(agent.GraphWriter)
	var gprof ir.GraphProfile
	if hasGW {
		gprof = gw.GraphProfile(tgt.Install)
	}

	// Preserve archives for every node being written or rolled over.
	for _, np := range gp.Nodes {
		if np.Skipped || np.Action == graphActionSame || np.ArchivePath == "" {
			continue
		}
		conv := gp.converted.Nodes[string(np.SourceID)]
		if err := agent.CheckSpace(h.FS(), np.ArchivePath, int64(len(conv.Archive))); err != nil {
			return res, err
		}
		if err := h.FS().WriteFile(np.ArchivePath, conv.Archive, 0o600); err != nil {
			return res, fmt.Errorf("preserving archive for %s: %w", np.SourceID, err)
		}
	}

	// Keep native copy for root on cross-machine transfers if planned and root is being written.
	var nativeDst string
	var nativeHead ir.Cursor
	if np := p.native; np != nil && (gp.rt == nil || gp.rt.rootAction != graphActionSame) {
		name := src.Module.Spec().Name
		step("keeping the " + name + " session here too")
		if np.NoWork {
			nativeDst = np.SyncTo.Path
			nativeHead = np.ExpectedDestination[nativeDst]
		} else if dst, _, nh, err := install(ctx, np, p.nativeIn, env, j, &Result{}, func(string) {}); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("the %s session was not also kept here: %v", name, err))
		} else if err := keptByVendor(ctx, np, p.nativeIn.Target, j); err != nil {
			res.Warnings = append(res.Warnings, fmt.Sprintf("the %s session was not also kept here: %v", name, err))
		} else {
			nativeDst, nativeHead = dst, nh
		}
	}

	var ordered []ir.SessionNode
	var err error
	if gprof.ParentFirst {
		ordered, err = gp.graph.TopologicalRootFirst()
	} else {
		ordered, err = gp.graph.TopologicalChildrenFirst()
	}
	if err != nil {
		return res, err
	}

	actualIDs := make(map[string]string, len(gp.targetIDs))
	for k, v := range gp.targetIDs {
		actualIDs[k] = string(v)
	}

	var (
		rootWrite       ir.WriteResult
		writtenChildren []agent.WrittenChild
		writtenResults  = make(map[string]ir.WriteResult, len(ordered))
		nodeResults     []GraphNodeResult
		totalBytes      int64
		totalFiles      int
	)

	step(fmt.Sprintf("writing %d session(s) for %s", len(ordered), spec.Name))
	emitProgress(ctx, env, ProgressUpdate{Label: fmt.Sprintf("writing sessions (0 / %d)", len(ordered)), Phase: "write", Done: 0, Total: len(ordered), Percent: 5})
	for nodeIdx, gn := range ordered {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		if len(ordered) > 0 {
			pct := 5 + nodeIdx*85/len(ordered)
			emitProgress(ctx, env, ProgressUpdate{
				Label:   fmt.Sprintf("writing sessions (%d / %d) for %s", nodeIdx+1, len(ordered), spec.Name),
				Phase:   "write",
				Done:    nodeIdx + 1,
				Total:   len(ordered),
				Percent: pct,
			})
		}
		conv := gp.converted.Nodes[gn.ID]
		tid := actualIDs[gn.ID]
		tcwd := gp.targetCWDs[gn.ID]
		isRoot := gn.ID == gp.graph.RootID

		var pc *plannedChildLineage
		if !isRoot && gp.rt != nil {
			pc = gp.rt.children[gn.ID]
		}
		var archPath string
		for _, np := range gp.Nodes {
			if string(np.SourceID) == gn.ID {
				archPath = np.ArchivePath
				break
			}
		}

		// Untouched root or child: skip native write and archive generation (0 tokens, 0 bytes).
		if isRoot && gp.rt != nil && gp.rt.rootAction == graphActionSame && p.SyncTo != nil {
			rootWrite = ir.WriteResult{
				SessionID: string(p.SyncTo.Key.Session),
				Path:      p.SyncTo.Path,
				Cursor:    p.ExpectedDestination[p.SyncTo.Path],
			}
			writtenResults[gn.ID] = rootWrite
			nodeResults = append(nodeResults, GraphNodeResult{
				SourceID: agent.SessionID(gn.ID),
				TargetID: p.SyncTo.Key.Session,
				Edge:     gn.Edge,
				Title:    gn.Title,
				CWD:      tcwd,
				Action:   graphActionSame,
				Path:     p.SyncTo.Path,
			})
			continue
		}
		if !isRoot && pc != nil && pc.relation == graphActionSame {
			nodeResults = append(nodeResults, GraphNodeResult{
				SourceID: agent.SessionID(gn.ID),
				TargetID: pc.targetID,
				Edge:     gn.Edge,
				Title:    gn.Title,
				CWD:      tcwd,
				Action:   graphActionSame,
				Path:     pc.targetPath,
			})
			writtenChildren = append(writtenChildren, agent.WrittenChild{
				SourceID:  agent.SessionID(gn.ID),
				TargetID:  pc.targetID,
				ParentID:  agent.SessionID(actualIDs[gn.ParentID]),
				Edge:      gn.Edge,
				Name:      gn.Name,
				Title:     gn.Title,
				Role:      gn.Role,
				TypeName:  gn.TypeName,
				CWD:       tcwd,
				GitBranch: gn.Workspace.GitBranch,
				Path:      pc.targetPath,
				Unchanged: true,
			})
			continue
		}

		hdr := ir.Header{
			CWD:       tcwd,
			Title:     nonEmpty(gn.Title, p.Title),
			GitBranch: nonEmpty(gn.Workspace.GitBranch, cp.header.GitBranch),
			Model:     gn.Segment.Header.Model,
			Created:   gn.Segment.Header.Created,
		}
		if isRoot {
			hdr = cp.header
			hdr.CWD = tcwd
		}

		req := ir.WriteRequest{
			OperationID: p.OperationID + ":" + gn.ID,
			Mode:        ir.WriteNew,
			SessionID:   tid,
			TargetStore: p.Placement.TargetStore,
			AddedDirs:   gn.Workspace.AddedDirs,
			Header:      hdr,
			Items:       conv.Result.Items,
			Capacity:    &conv.Result.Report.Capacity,
		}
		if isRoot {
			req.OperationID = p.OperationID
			if cp.Relation == RelationAppend {
				req.Mode, req.Expect = ir.WriteAppend, cp.expect
			}
			if err := operationRequest(env, p, req, nativeDst, nativeHead); err != nil {
				return res, err
			}
		} else {
			req.ParentID = actualIDs[gn.ParentID]
			req.RootID = actualIDs[gp.graph.RootID]
			req.RootCWD = p.Target.CWD
			req.Depth = gn.Depth
			req.Edge = gn.Edge
			req.Name = gn.Name
			req.Role = gn.Role
			req.TypeName = gn.TypeName
			if pc != nil && pc.relation == graphActionAppend {
				req.Mode = ir.WriteAppend
				req.Expect = pc.expect
				req.TargetPath = pc.targetPath
			}
			if gn.Edge == ir.EdgeFork {
				req.ForkFromID = actualIDs[gn.ParentID]
			}
		}

		key := agent.SessionKey{Agent: spec.ID, Profile: tgt.Install.ProfileID(), Session: agent.SessionID(tid)}
		if err := recordVendorWrite(j, tgt.Module, tgt.Machine.Name, key, req); err != nil {
			return res, err
		}

		var w ir.WriteResult
		if !isRoot && hasGW {
			w, err = gw.WriteChild(ctx, h, tgt.Install, req)
		} else {
			w, err = tgt.Module.(agent.Writer).Write(ctx, h, tgt.Install, req)
		}
		if err == nil {
			err = recordVendorWritten(ctx, j, tgt, h, key, req, w)
		}
		if err != nil {
			err = fmt.Errorf("writing %s (%s): %w", gn.ID, tid, err)
			if isRoot {
				err = errRootWrite{err}
			}
			return res, err
		}
		if w.SessionID != "" {
			actualIDs[gn.ID] = w.SessionID
			key.Session = agent.SessionID(w.SessionID)
		}
		writtenResults[gn.ID] = w
		j.AddKey(key)

		totalFiles++
		totalBytes += w.To - w.From

		action := graphActionNew
		if isRoot && gp.rt != nil {
			action = gp.rt.rootAction
		} else if !isRoot && pc != nil {
			action = pc.relation
		}
		nodeResults = append(nodeResults, GraphNodeResult{
			SourceID: agent.SessionID(gn.ID),
			TargetID: key.Session,
			Edge:     gn.Edge,
			Title:    gn.Title,
			CWD:      tcwd,
			Action:   action,
			Path:     w.Path,
			Archive:  archPath,
		})

		if isRoot {
			rootWrite = w
			adoptWritten(p, in, j, rootWrite)
		} else {
			writtenChildren = append(writtenChildren, agent.WrittenChild{
				SourceID:    agent.SessionID(gn.ID),
				TargetID:    key.Session,
				ParentID:    agent.SessionID(actualIDs[gn.ParentID]),
				Edge:        gn.Edge,
				Name:        gn.Name,
				Title:       gn.Title,
				Role:        gn.Role,
				TypeName:    gn.TypeName,
				CWD:         tcwd,
				GitBranch:   gn.Workspace.GitBranch,
				Path:        w.Path,
				ArchivePath: archPath,
				Result:      w,
			})
		}
	}

	if hasGW {
		if err := gw.FinalizeGraph(ctx, h, tgt.Install, p.Placement.Key, writtenChildren, gp.graph.Notes); err != nil {
			return res, fmt.Errorf("finalizing session graph: %w", err)
		}
	} else if len(gp.graph.Notes) > 0 && gp.noteDir != "" {
		for _, note := range gp.graph.Notes {
			rel := strings.TrimPrefix(path.Clean(strings.ReplaceAll(note.RelPath, `\`, "/")), "/")
			if rel == "" || rel == "." || strings.HasPrefix(rel, "../") {
				continue
			}
			dst := h.Path().Join(append([]string{gp.noteDir}, strings.Split(rel, "/")...)...)
			if err := h.FS().WriteFile(dst, note.Content, 0o600); err != nil {
				return res, fmt.Errorf("writing shared note %s: %w", dst, err)
			}
		}
	}

	res.Files = totalFiles
	res.Bytes = totalBytes
	res.Graph = &GraphResult{
		Nodes:     nodeResults,
		NotePaths: gp.SharedNotes,
	}

	emitProgress(ctx, env, ProgressUpdate{Label: "recording session tree lineage", Phase: "lineage", Percent: 94})
	if gp.rt == nil || gp.rt.rootAction != graphActionSame {
		if err := operationNative(env, p, rootWrite.Path, rootWrite.Cursor, res); err != nil {
			return res, err
		}
		if env.Failpoint != nil {
			if err := env.Failpoint("native-written"); err != nil {
				return res, errFailpoint{err}
			}
		}
	}

	env.Audit.Write(audit.Entry{
		Action:  "continue.graph",
		Host:    p.Source.Location,
		Session: p.Placement.Key.String(),
		Detail: map[string]any{
			"from":    p.Key.String(),
			"nodes":   len(nodeResults),
			"notes":   len(gp.SharedNotes),
			"journal": j.ID,
		},
	})

	emitProgress(ctx, env, ProgressUpdate{Label: "recording session tree lineage", Phase: "lineage", Percent: 94})
	if gp.rt == nil || gp.rt.rootAction != graphActionSame {
		if err := recordContinuation(ctx, p, in, j, rootWrite, nativeDst, nativeHead, res); err != nil {
			return res, err
		}
	}
	if err := recordGraphLineageAndTree(ctx, p, in, j, rootWrite, writtenResults, res); err != nil {
		return res, err
	}
	pl := p.Placement
	pl.Name = cp.header.Title
	emitProgress(ctx, env, ProgressUpdate{Label: "recording session tree lineage", Phase: "lineage", Percent: 94})
	if gp.rt == nil || gp.rt.rootAction != graphActionSame {
		if pi, ok := tgt.Module.(agent.PostInstaller); ok && !agent.InstallsViaVendor(tgt.Module) {
			if err := pi.AfterInstall(ctx, h, tgt.Install, pl.Key, pl); err != nil {
				res.Warnings = append(res.Warnings, "after writing: "+err.Error())
			}
		}
	}
	if n := missingCWDSkips(gp); n > 0 {
		res.Warnings = append(res.Warnings, fmt.Sprintf("left out %d finished subagent(s) whose working directory is missing (listed in the plan); pass --include-missing-cwd to bring them too", n))
	}
	finishResume(ctx, p, tgt, h, res)
	if err := j.SealWith(ctx, reachOf(ctx, p, in)); err != nil {
		res.Warnings = append(res.Warnings, "could not record what this changed, for a safe undo: "+err.Error())
	}
	emitProgress(ctx, env, ProgressUpdate{Label: "done", Phase: "done", Percent: 100})
	step("done")
	return res, nil
}

// missingCWDSkips counts the subagents a plan leaves out because their folder is gone.
func missingCWDSkips(gp *GraphPlan) int {
	n := 0
	for _, np := range gp.Nodes {
		if np.Skipped && strings.HasPrefix(np.SkipReason, skipMissingCWD) {
			n++
		}
	}
	return n
}

func allocateChildID(tgt agent.Module, tin agent.Install, opID, srcNodeID string, seq int) agent.SessionID {
	sample := string(agent.NewSessionID(tgt, tin, time.Now().Add(time.Duration(seq)*time.Millisecond), newID))
	if strings.HasPrefix(sample, "ses_") {
		return agent.SessionID(sample)
	}
	sum := sha256.Sum256([]byte("hopsesh/graph-child\x00" + opID + "\x00" + srcNodeID))
	sum[6] = sum[6]&0x0f | 0x40
	sum[8] = sum[8]&0x3f | 0x80
	return agent.SessionID(fmt.Sprintf("%x-%x-%x-%x-%x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16]))
}

// childCWD is the folder a sub-session that ran in cwd works in on the target, and
// whether it was put onto the root session's folder because its own has no counterpart there.
func childCWD(p *Plan, in Input, cwd string) (string, bool) {
	if cwd == "" {
		return p.Target.CWD, false
	}
	// Same machine: preserve existing local child worktrees and added directories directly.
	if in.Source.Machine.Name == in.Target.Machine.Name {
		if in.Target.Machine.Local && realIntended(cwd) == realIntended(p.Target.CWD) {
			return p.Target.CWD, false
		}
		return cwd, false
	}
	if cwd == in.Session.CWD {
		return p.Target.CWD, false
	}
	if mapped := mapWithMappings(cwd, p.Placement.Mappings); mapped != cwd {
		return mapped, false
	}
	return p.Target.CWD, true
}

func resolveChildCWD(p *Plan, in Input, n ir.SessionNode, _ agent.Host, targetHost agent.Host) string {
	cwd, ontoRoot := childCWD(p, in, n.Workspace.CWD)
	if ontoRoot {
		p.Warnings = append(p.Warnings, fmt.Sprintf("sub-session %q (%s) ran in %s; mapped onto %s on %s", nonEmpty(n.Title, n.ID), n.ID, n.Workspace.CWD, p.Target.CWD, in.Target.Machine.Name))
		return p.Target.CWD
	}
	if cwd != p.Target.CWD && p.Options.IncludeMissingCWD && targetHost != nil && dirMissing(targetHost.FS(), cwd) {
		appendUniqueWarning(p, fmt.Sprintf("sub-session %q (%s) ran in %s, which %s; mapped onto %s per --include-missing-cwd", nonEmpty(n.Title, n.ID), n.ID, cwd, missingPhrase(in), p.Target.CWD))
		return p.Target.CWD
	}
	return cwd
}

// skipMissingCWD is the skip reason of a finished subagent whose working directory is gone.
const skipMissingCWD = "working directory missing"

// planMissingChildCWD finds a sub-session whose working directory has no folder on the
// target (a worktree removed after its subagent finished, say), so the transfer never meets
// it while writing. With --include-missing-cwd it travels onto the root's folder
// (resolveChildCWD says so); otherwise a finished subagent stays behind with a warning and
// any other sub-session blocks the plan.
func planMissingChildCWD(p *Plan, in Input, opt Options, targetHost agent.Host, gn agent.GraphNodeSummary, skipped map[string]string) {
	if targetHost == nil {
		return
	}
	sid := string(gn.Key.Session)
	src := nonEmpty(gn.Workspace.CWD, gn.Summary.CWD)
	cwd, ontoRoot := childCWD(p, in, src)
	if ontoRoot || cwd == p.Target.CWD || !dirMissing(targetHost.FS(), cwd) {
		return
	}
	title := nonEmpty(gn.Title, nonEmpty(gn.Name, sid))
	switch {
	case opt.IncludeMissingCWD:
	case finishedSubagent(gn):
		skipped[sid] = skipMissingCWD + ": " + cwd
		p.Warnings = append(p.Warnings, fmt.Sprintf("skipping finished subagent %q (%s): its working directory %s %s; pass --include-missing-cwd to bring it into %s", title, sid, cwd, missingPhrase(in), p.Target.CWD))
	default:
		p.Blockers = append(p.Blockers, fmt.Sprintf("sub-session %q (%s) ran in %s, which %s; restore that folder, pass --include-missing-cwd to bring it into %s, or leave it out with --children", title, sid, cwd, missingPhrase(in), p.Target.CWD))
	}
}

// missingPhrase says a child's folder is missing: gone, on the machine it ran on, or not
// there, on another machine (where it is the folder mapped from the one it ran in).
func missingPhrase(in Input) string {
	if in.Source.Machine.Name == in.Target.Machine.Name {
		return "no longer exists"
	}
	return "is not on " + in.Target.Machine.Name
}

// finishedSubagent: a delegated subagent or teammate that is no longer running, whose
// transcript is a record of finished work rather than a session to continue.
func finishedSubagent(gn agent.GraphNodeSummary) bool {
	return (gn.Edge == ir.EdgeSubagent || gn.Edge == ir.EdgeTeammate) && gn.Live.State != agent.Live
}

// dirMissing reports whether p is known not to exist; other errors (such as a folder the
// agent may not read) are not taken for a missing folder.
func dirMissing(fsys agent.FS, p string) bool {
	_, err := fsys.Stat(p)
	return errors.Is(err, fs.ErrNotExist)
}

func mapWithMappings(s string, ms []agent.Mapping) string {
	// Longest From first so specific worktrees beat prefixes.
	sorted := slices.Clone(ms)
	slices.SortStableFunc(sorted, func(a, b agent.Mapping) int { return len(b.From) - len(a.From) })
	for _, m := range sorted {
		if m.From != "" && strings.HasPrefix(s, m.From) {
			rest := s[len(m.From):]
			if rest == "" || strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, `\`) {
				return m.To + rest
			}
		}
	}
	return s
}

func rosterLinks(g ir.SessionGraph, targetIDs map[string]agent.SessionID, targetCWDs map[string]string, specs map[string]convert.GraphNodeSpec) []ir.SubagentLink {
	ordered, err := g.TopologicalRootFirst()
	if err != nil {
		return nil
	}
	out := make([]ir.SubagentLink, 0, len(ordered))
	for _, n := range ordered {
		if n.ID == g.RootID {
			continue
		}
		out = append(out, ir.SubagentLink{
			ID:          string(targetIDs[n.ID]),
			SourceID:    n.ID,
			Name:        n.Name,
			Title:       n.Title,
			Role:        n.Role,
			TypeName:    n.TypeName,
			Edge:        n.Edge,
			Status:      n.Status,
			CWD:         targetCWDs[n.ID],
			GitBranch:   n.Workspace.GitBranch,
			ArchivePath: specs[n.ID].ArchivePath,
		})
	}
	return out
}

func sharedNotesDir(pa agent.Path, mainRoot string, agentID agent.ID, rootSession agent.SessionID) string {
	if agentID == "claude" {
		return pa.Join(mainRoot, "hopsesh", "trees", string(rootSession), "notes")
	}
	return pa.Join(mainRoot, "hopsesh", string(agentID), "trees", string(rootSession), "notes")
}

func subagentHintFor(targetID agent.ID) string {
	switch targetID {
	case "antigravity":
		return "Converted sub-sessions are attached as native subagents; use manage_subagents to inspect them and send_message to wake or message any child."
	case "claude":
		return "Subagents and side-sessions are restored under subagents/ or their worktree paths; read their preserved archives or shared notes as needed."
	default:
		return "Converted sub-sessions and shared notes are linked above; check their preserved archives for full per-session transcripts."
	}
}
