package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// GraphProfile describes Claude Code's native subagent and fork storage behavior.
func (*Module) GraphProfile(agent.Install) ir.GraphProfile {
	return ir.GraphProfile{
		NativeSubagents: true,
		NativeForks:     true,
		PerChildAppend:  true,
		ParentFirst:     false,
		MaxDepth:        4,
	}
}

// WriteChild writes or appends a child subagent, standalone worktree side-session, or
// native fork into Claude Code's projects directory without mutating Claude Desktop's
// private metadata store.
func (m *Module) WriteChild(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	pa, fsys := h.Path(), h.FS()
	homeRoot := in.Root(home)

	switch req.Mode {
	case ir.WriteAppend:
		return m.writeChildAppend(ctx, h, in, homeRoot, req)
	case ir.WriteNew:
		capacity, err := m.ContextCapacity(ctx, h, in, nil)
		if err != nil {
			return ir.WriteResult{}, err
		}
		if err = capacity.Check(req.Items); err != nil {
			return ir.WriteResult{}, err
		}
		childDir, err := fsys.RealPath(req.Header.CWD)
		if err != nil {
			return ir.WriteResult{}, fmt.Errorf("the working directory %s: %w", req.Header.CWD, err)
		}
		sid := nonEmptyStr(req.SessionID, newUUID())
		childSlug := Slug(childDir)

		w := writer{
			version: in.Version,
			cwd:     childDir,
			branch:  req.Header.GitBranch,
			model:   claudeModel(req.Header.Model),
		}
		var file string
		var returnedID string
		var metaPath string
		var metaBytes []byte

		if req.Edge == ir.EdgeFork {
			w.session = sid
			w.recordID = sid
			w.derivedFrom = nonEmptyStr(req.ForkFromID, req.ParentID)
			file = pa.Join(homeRoot, "projects", childSlug, sid+".jsonl")
			returnedID = sid
		} else {
			rootProj, rootCWD, hasRoot := findRootProjectDir(fsys, pa, homeRoot, req.RootID)
			if !hasRoot && req.RootCWD != "" {
				rootCWD = req.RootCWD
				if rootReal, rerr := fsys.RealPath(req.RootCWD); rerr == nil {
					rootProj = pa.Join(homeRoot, "projects", Slug(rootReal))
				} else {
					rootProj = pa.Join(homeRoot, "projects", Slug(req.RootCWD))
				}
				hasRoot = true
			}
			sameAsRoot := false
			if hasRoot {
				sameAsRoot = pa.Base(rootProj) == childSlug
				if !sameAsRoot && rootCWD != "" {
					if rr, rerr := fsys.RealPath(rootCWD); rerr == nil && rr == childDir {
						sameAsRoot = true
					}
				}
			}
			inSubagents := req.RootID != "" && ((hasRoot && sameAsRoot) ||
				(!hasRoot && (req.Edge == ir.EdgeSubagent || req.Edge == ir.EdgeTeammate)))

			if inSubagents {
				if rootProj == "" {
					rootProj = pa.Join(homeRoot, "projects", childSlug)
				}
				stem := sid
				if !strings.HasPrefix(stem, "agent-") {
					stem = "agent-" + stem
				}
				agentID := strings.TrimPrefix(stem, "agent-")
				w.session = req.RootID
				w.recordID = stem
				w.sidechain = true
				w.agentID = agentID
				file = pa.Join(rootProj, req.RootID, "subagents", stem+".jsonl")
				returnedID = stem

				depth := req.Depth
				if depth < 1 {
					depth = 1
				}
				meta := subagentMetaJSON{
					AgentType:   nonEmptyStr(req.TypeName, "general"),
					Description: nonEmptyStr(req.Role, req.Header.Title, req.Name, stem),
					SpawnDepth:  depth,
				}
				metaBytes, _ = json.Marshal(meta)
				metaPath = pa.Join(rootProj, req.RootID, "subagents", stem+".meta.json")
			} else {
				w.session = sid
				w.recordID = sid
				file = pa.Join(homeRoot, "projects", childSlug, sid+".jsonl")
				returnedID = sid
			}
		}

		if _, err := fsys.Stat(file); err == nil {
			return ir.WriteResult{}, fmt.Errorf("%s already exists", file)
		}
		body := w.records(req)
		if err := fsys.WriteFile(file, body, 0o600); err != nil {
			return ir.WriteResult{}, err
		}
		if metaPath != "" && len(metaBytes) > 0 {
			if err := fsys.WriteFile(metaPath, append(metaBytes, '\n'), 0o600); err != nil {
				return ir.WriteResult{}, err
			}
		}

		fi, err := fsys.Stat(file)
		if err != nil {
			return ir.WriteResult{SessionID: returnedID, Path: file, From: 0, To: int64(len(body))}, err
		}
		sum := agent.Summary{Key: agent.SessionKey{Agent: id, Session: agent.SessionID(returnedID)}, Path: file, CWD: w.cwd}
		seg, err := readSegment(ctx, h, in, sum, ir.Cursor{}, w.sidechain)
		if err != nil {
			return ir.WriteResult{SessionID: returnedID, Path: file, From: 0, To: fi.Size()}, err
		}
		res := ir.WriteResult{
			SessionID: returnedID,
			Path:      file,
			From:      0,
			To:        fi.Size(),
			Cursor:    seg.Cursor,
		}
		for _, n := range seg.Nodes {
			if n.Native != nil {
				if it, ok := w.provenance[n.Native.Anchor]; ok {
					res.Projection = append(res.Projection, ir.ProjectionFor(n, it))
				}
			}
		}
		return res, nil

	default:
		return ir.WriteResult{}, fmt.Errorf("unknown write mode %q", req.Mode)
	}
}

func (m *Module) writeChildAppend(ctx context.Context, h agent.Host, in agent.Install, homeRoot string, req ir.WriteRequest) (ir.WriteResult, error) {
	pa, fsys := h.Path(), h.FS()
	var file string
	var cwd string

	if req.TargetPath != "" {
		if _, ok := pa.Rel(homeRoot, req.TargetPath); !ok {
			return ir.WriteResult{}, fmt.Errorf("%s is outside %s", req.TargetPath, homeRoot)
		}
		if _, err := fsys.Stat(req.TargetPath); err != nil {
			return ir.WriteResult{}, fmt.Errorf("%w: %s", agent.ErrNotFound, req.TargetPath)
		}
		file = req.TargetPath
	} else {
		l, err := m.List(ctx, h, in)
		if err != nil {
			return ir.WriteResult{}, err
		}
		for _, s := range l.Sessions {
			if string(s.Key.Session) == req.SessionID {
				file = s.Path
				cwd = s.CWD
				break
			}
		}
		if file == "" && req.RootID != "" {
			if rootProj, _, ok := findRootProjectDir(fsys, pa, homeRoot, req.RootID); ok {
				for _, stem := range []string{req.SessionID, "agent-" + strings.TrimPrefix(req.SessionID, "agent-")} {
					cand := pa.Join(rootProj, req.RootID, "subagents", stem+".jsonl")
					if _, err := fsys.Stat(cand); err == nil {
						file = cand
						break
					}
				}
			}
		}
		if file == "" {
			return ir.WriteResult{}, fmt.Errorf("%w: %s", agent.ErrNotFound, req.SessionID)
		}
	}

	fi, err := fsys.Stat(file)
	if err != nil {
		return ir.WriteResult{}, err
	}
	if fi.Size() != req.Expect.Offset {
		return ir.WriteResult{}, fmt.Errorf("%w: %s changed since it was read", agent.ErrDiverged, req.SessionID)
	}

	sidechain := strings.Contains(toSlash(file), "/subagents/")
	returnedID := nonEmptyStr(req.SessionID, strings.TrimSuffix(pa.Base(file), ".jsonl"))
	if cwd == "" {
		cwd = req.Header.CWD
	}

	from := fi.Size()
	f, err := fsys.Open(file)
	if err != nil {
		return ir.WriteResult{}, err
	}
	recs, _, err := readRecords(f)
	f.Close()
	if err != nil {
		return ir.WriteResult{}, err
	}
	b, err := activeBranchMode(recs, sidechain)
	if err != nil {
		return ir.WriteResult{}, err
	}

	sessID := returnedID
	if sidechain {
		sessID = nonEmptyStr(req.RootID, pa.Base(pa.Dir(pa.Dir(file))))
	}
	var parentUUID string
	if len(b) > 0 {
		parentUUID = recs[b[len(b)-1]].UUID
	}
	for _, r := range recs {
		if r.SessionID != "" {
			sessID = r.SessionID
		}
		if cwd == "" && r.CWD != "" {
			cwd = r.CWD
		}
	}

	sum := agent.Summary{Key: agent.SessionKey{Agent: id, Session: agent.SessionID(returnedID)}, Path: file, CWD: cwd}
	if req.Expect.Head != "" {
		seg, e := readSegment(ctx, h, in, sum, ir.Cursor{}, sidechain)
		if e != nil {
			return ir.WriteResult{}, e
		}
		if seg.Cursor.Head != req.Expect.Head {
			return ir.WriteResult{}, fmt.Errorf("%w: native head changed", agent.ErrDiverged)
		}
	}

	capacity, err := m.ContextCapacity(ctx, h, in, &sum)
	if err != nil {
		return ir.WriteResult{}, err
	}
	if err = capacity.Check(req.Items); err != nil {
		return ir.WriteResult{}, err
	}

	w := writer{
		session:   sessID,
		recordID:  returnedID,
		version:   in.Version,
		cwd:       cwd,
		branch:    req.Header.GitBranch,
		model:     claudeModel(req.Header.Model),
		parent:    parentUUID,
		sidechain: sidechain,
		agentID:   strings.TrimPrefix(strings.TrimSuffix(pa.Base(file), ".jsonl"), "agent-"),
	}
	body := w.records(req)
	if err := fsys.Append(file, body, agent.AppendOptions{NewLine: true}); err != nil {
		return ir.WriteResult{}, err
	}

	fi, err = fsys.Stat(file)
	if err != nil {
		return ir.WriteResult{SessionID: returnedID, Path: file, From: from, To: from + int64(len(body))}, err
	}
	sum.CWD = cwd
	seg, err := readSegment(ctx, h, in, sum, ir.Cursor{}, sidechain)
	if err != nil {
		return ir.WriteResult{SessionID: returnedID, Path: file, From: from, To: fi.Size()}, err
	}
	res := ir.WriteResult{
		SessionID: returnedID,
		Path:      file,
		From:      from,
		To:        fi.Size(),
		Cursor:    seg.Cursor,
	}
	for _, n := range seg.Nodes {
		if n.Native != nil {
			if it, ok := w.provenance[n.Native.Anchor]; ok {
				res.Projection = append(res.Projection, ir.ProjectionFor(n, it))
			}
		}
	}
	return res, nil
}

// FinalizeGraph writes shared artifacts into Claude Code's hopsesh/trees/<rootID>/notes/
// directory without writing anything into Claude Desktop's private claude-code-sessions/
// or side-session-notes/ trees.
func (m *Module) FinalizeGraph(_ context.Context, h agent.Host, in agent.Install, rootKey agent.SessionKey, _ []agent.WrittenChild, notes []ir.SharedArtifact) error {
	homeRoot := in.Root(home)
	if homeRoot == "" || len(notes) == 0 {
		return nil
	}
	for _, note := range notes {
		rel := strings.TrimPrefix(path.Clean(strings.ReplaceAll(note.RelPath, `\`, "/")), "/")
		if rel == "" || rel == "." || strings.HasPrefix(rel, "../") {
			continue
		}
		dst := h.Path().Join(append([]string{homeRoot, "hopsesh", "trees", string(rootKey.Session), "notes"}, strings.Split(rel, "/")...)...)
		if err := h.FS().WriteFile(dst, note.Content, 0o600); err != nil {
			return fmt.Errorf("writing shared note %s: %w", dst, err)
		}
	}
	return nil
}

func findRootProjectDir(fsys agent.FS, pa agent.Path, homeRoot, rootID string) (projDir, rootCWD string, ok bool) {
	if rootID == "" || homeRoot == "" {
		return "", "", false
	}
	projects := pa.Join(homeRoot, "projects")
	dirs, err := fsys.ReadDir(projects)
	if err != nil {
		return "", "", false
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		pDir := pa.Join(projects, d.Name())
		pFile := pa.Join(pDir, rootID+".jsonl")
		if _, err := fsys.Stat(pFile); err == nil {
			if b, rerr := fsys.ReadFile(pFile, 64*1024); rerr == nil {
				for _, line := range strings.Split(string(b), "\n") {
					var rec struct {
						CWD string `json:"cwd"`
					}
					if json.Unmarshal([]byte(line), &rec) == nil && rec.CWD != "" {
						rootCWD = rec.CWD
						break
					}
				}
			}
			return pDir, rootCWD, true
		}
	}
	return "", "", false
}
