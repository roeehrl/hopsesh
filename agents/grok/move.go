package grok

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Bundle lists a Grok Build session's transportable files: its root convfile anchor,
// any child subagent convfiles, its project agent-transcripts files, and shared tree notes.
func (m *Module) Bundle(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary) (agent.Bundle, error) {
	if err := versionGate(in); err != nil {
		return agent.Bundle{}, err
	}
	root := string(s.Key.Session)
	if !validSessionID(root) {
		return agent.Bundle{}, agent.ErrNotFound
	}
	if _, err := sqlOf(h); err != nil {
		return agent.Bundle{}, err
	}
	idx := readDaemonIndex(ctx, h, in)
	fam := familyIDs(root, idx)
	b := agent.Bundle{
		Files: []agent.BundleFile{{
			Root:    rootGrok,
			Rel:     agent.AnchorRel(id, s.Key.Session),
			Role:    agent.RoleMain,
			Rewrite: agent.RewriteModule,
			Virtual: true,
			Size:    max(s.Size, 1),
		}},
	}
	for _, cid := range fam[1:] {
		b.Files = append(b.Files, agent.BundleFile{
			Root:    rootGrok,
			Rel:     childRel(root, cid),
			Role:    agent.RoleSide,
			Rewrite: agent.RewriteModule,
			Virtual: true,
			Size:    1,
		})
	}
	// Include any existing agent-transcripts files for root + children.
	for _, cid := range fam {
		cwd := s.CWD
		if meta, _, err := readMeta(h, in, cid); err == nil && len(meta.WorkspacePaths) > 0 {
			cwd = meta.WorkspacePaths[0]
		} else if ec, ok := idx.configs[cid]; ok && len(ec.WorkspacePaths) > 0 {
			cwd = ec.WorkspacePaths[0]
		}
		if cwd == "" {
			continue
		}
		relDir := projectTranscriptsRel(cwd, cid)
		absDir := h.Path().Join(append([]string{in.Root(rootGrok)}, strings.Split(relDir, "/")...)...)
		addTreeFiles(h, absDir, relDir, &b.Files)
	}
	// Include shared notes under hopsesh/grok/trees/<root>/notes/.
	notesRel := "hopsesh/" + string(id) + "/trees/" + root + "/notes"
	notesAbs := h.Path().Join(append([]string{in.Root(rootGrok)}, strings.Split(notesRel, "/")...)...)
	addTreeFiles(h, notesAbs, notesRel, &b.Files)
	return b, nil
}

func familyIDs(root string, idx daemonIndex) []string {
	out := []string{root}
	seen := map[string]bool{root: true}
	var walk func(string)
	walk = func(cur string) {
		for _, c := range idx.childByParent[cur] {
			if seen[c] {
				continue
			}
			seen[c] = true
			out = append(out, c)
			walk(c)
		}
	}
	walk(root)
	return out
}

func addTreeFiles(h agent.Host, absDir, relPrefix string, dst *[]agent.BundleFile) {
	entries, err := h.FS().ReadDir(absDir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		abs := h.Path().Join(absDir, name)
		rel := relPrefix + "/" + name
		if e.IsDir() {
			addTreeFiles(h, abs, rel, dst)
			continue
		}
		*dst = append(*dst, agent.BundleFile{
			Root:    rootGrok,
			Rel:     rel,
			Role:    agent.RoleSide,
			Rewrite: agent.RewriteModule,
			Size:    e.Size(),
		})
	}
}

// Materialize builds the virtual convfile bytes for the root or a child subagent.
func (m *Module) Materialize(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary, f agent.BundleFile) ([]byte, error) {
	root := string(s.Key.Session)
	cid := root
	isChild := false
	if strings.Contains(f.Rel, ".children/") {
		base := path.Base(f.Rel)
		cid = strings.TrimSuffix(base, ".jsonl")
		isChild = true
	}
	if !validSessionID(cid) {
		return nil, agent.ErrNotFound
	}
	snap, err := readSessionSnapshot(ctx, h, in, cid)
	if err != nil {
		return nil, err
	}
	idx := readDaemonIndex(ctx, h, in)
	meta := snap.Meta
	if meta.SchemaVersion == 0 {
		meta.SchemaVersion = 1
		meta.SessionID = cid
		meta.Origin = defaultOrigin
		if man, merr := snap.manifest(); merr == nil {
			meta.CreatedAtMs = man.CreatedAtMs
			meta.LatestRootBlobIDHex = man.LatestRootBlobIDHex
		}
		proj := snap.projection()
		meta.Title = proj.Title
		meta.UpdatedAtMs = proj.UpdatedAtMs
		meta.IsArchived = proj.IsArchived
	}
	ws := meta.WorkspacePaths
	if len(ws) == 0 && len(idx.configs[cid].WorkspacePaths) > 0 {
		ws = idx.configs[cid].WorkspacePaths
	}
	if len(ws) == 0 && s.CWD != "" {
		ws = []string{s.CWD}
	}
	hdr := convHeader{
		Format:           convFormat,
		ID:               cid,
		Parent:           idx.subParent[cid],
		ParentToolCallID: idx.toolByChild[cid],
		ForkParent:       idx.forkParent[cid],
		SeedTurnCount:    idx.seedTurns[cid],
		WorkspacePaths:   ws,
		Meta:             meta,
	}
	if isChild {
		hdr.Root = root
		if hdr.Parent == "" {
			hdr.Parent = root
		}
	} else {
		fam := familyIDs(root, idx)
		if len(fam) > 1 {
			hdr.Children = fam[1:]
		}
	}
	cf := convFile{
		Header: hdr,
		Items:  snap.Items,
		KV:     snap.KV,
	}
	return cf.encode()
}

// PlanMove maps every bundle file onto the target root, renaming IDs for keep-both/fork
// copies and remapping project transcript directories to the target workspace slug.
func (*Module) PlanMove(_, dst agent.Install, s agent.Summary, b agent.Bundle, p agent.Placement) (agent.MovePlan, error) {
	return planMoveImpl(dst, s, b, p)
}

func planMoveImpl(dst agent.Install, s agent.Summary, b agent.Bundle, p agent.Placement) (agent.MovePlan, error) {
	oldID := string(s.Key.Session)
	newID := string(p.Key.Session)
	if newID == "" {
		newID = oldID
	}
	rename := oldID != newID
	srcSlug := ""
	dstSlug := ""
	if s.CWD != "" {
		srcSlug = projectDirSlug(s.CWD)
	}
	if p.CWD != "" {
		dstSlug = projectDirSlug(p.CWD)
	}
	mp := agent.MovePlan{
		Files: make([]agent.PlacedFile, 0, len(b.Files)),
	}
	for _, f := range b.Files {
		toRel := f.Rel
		if rename {
			switch {
			case f.Role == agent.RoleMain:
				toRel = agent.AnchorRel(id, p.Key.Session)
			case strings.Contains(f.Rel, ".children/"):
				oldChild := strings.TrimSuffix(path.Base(f.Rel), ".jsonl")
				newChild := remapChildID(newID, oldChild)
				toRel = childRel(newID, newChild)
			case strings.HasPrefix(f.Rel, "hopsesh/"+string(id)+"/trees/"+oldID+"/"):
				toRel = "hopsesh/" + string(id) + "/trees/" + newID + "/" + strings.TrimPrefix(f.Rel, "hopsesh/"+string(id)+"/trees/"+oldID+"/")
			}
		}
		if strings.HasPrefix(toRel, "agent-host-daemon/projects/") {
			parts := strings.Split(toRel, "/")
			if len(parts) >= 5 && parts[3] == "agent-transcripts" {
				if srcSlug != "" && dstSlug != "" && parts[2] == srcSlug {
					parts[2] = dstSlug
				}
				if rename {
					oldCID := parts[4]
					newCID := newID
					if oldCID != oldID {
						newCID = remapChildID(newID, oldCID)
					}
					parts[4] = newCID
					if len(parts) >= 6 && parts[5] == oldCID+".jsonl" {
						parts[5] = newCID + ".jsonl"
					}
				}
				toRel = strings.Join(parts, "/")
			}
		}
		mp.Files = append(mp.Files, agent.PlacedFile{
			From:   f,
			ToRoot: f.Root,
			ToRel:  toRel,
		})
	}
	return mp, nil
}

func remapChildID(newRoot, oldChild string) string {
	sum := sha256.Sum256([]byte("hopsesh:grok:child:" + newRoot + ":" + oldChild))
	sum[6] = (sum[6] & 0x0f) | 0x40
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16])
}

// Verify checks staged convfiles parse cleanly and satisfy manifest invariants.
func (*Module) Verify(_ context.Context, h agent.Host, mp agent.MovePlan, staged map[string]string, _ agent.Placement) error {
	for _, pf := range mp.Files {
		if !pf.From.Virtual && pf.From.Role != agent.RoleMain {
			continue
		}
		sp := staged[agent.StagedKey(pf)]
		if sp == "" {
			return fmt.Errorf("missing staged file for %s", pf.ToRel)
		}
		cf, err := readConvFile(h, sp)
		if err != nil {
			return err
		}
		if _, err := cf.toSnapshot().manifest(); err != nil {
			return err
		}
	}
	return nil
}

// Backup saves the session and its subagent children to a hopsesh backup convfile.
func (m *Module) Backup(ctx context.Context, h agent.Host, in agent.Install, sid agent.SessionID) (string, agent.SessionStamp, error) {
	stamp, err := m.SessionStamp(ctx, h, in, sid)
	if err != nil {
		return "", "", err
	}
	snap, err := readSessionSnapshot(ctx, h, in, string(sid))
	if err != nil {
		return "", "", err
	}
	idx := readDaemonIndex(ctx, h, in)
	fam := familyIDs(string(sid), idx)
	hdr := convHeader{
		Format:           convFormat,
		ID:               string(sid),
		Parent:           idx.subParent[string(sid)],
		ParentToolCallID: idx.toolByChild[string(sid)],
		ForkParent:       idx.forkParent[string(sid)],
		SeedTurnCount:    idx.seedTurns[string(sid)],
		WorkspacePaths:   snap.Meta.WorkspacePaths,
		Meta:             snap.Meta,
	}
	if len(fam) > 1 {
		hdr.Children = fam[1:]
	}
	cf := convFile{Header: hdr, Items: snap.Items, KV: snap.KV}
	data, err := cf.encode()
	if err != nil {
		return "", "", err
	}
	backupRel := "hopsesh/" + string(id) + "/backups/" + string(sid) + ".jsonl"
	backupPath := h.Path().Join(append([]string{in.Root(rootGrok)}, strings.Split(backupRel, "/")...)...)
	if err := h.FS().WriteFile(backupPath, data, 0o600); err != nil {
		return "", "", err
	}
	return backupPath, stamp, nil
}

// Delete removes a Grok Build session's SQLite DB (and any subagent child DBs) only
// while its stamp matches expect and no process holds any of them open.
func (m *Module) Delete(ctx context.Context, h agent.Host, in agent.Install, sid agent.SessionID, expect agent.SessionStamp) error {
	if expect == "" {
		return fmt.Errorf("%w: deleting a Grok Build session requires an expected stamp", agent.ErrDenied)
	}
	idx := readDaemonIndex(ctx, h, in)
	fam := familyIDs(string(sid), idx)
	ids := make([]agent.SessionID, len(fam))
	for i, cid := range fam {
		ids[i] = agent.SessionID(cid)
	}
	live, err := m.Live(ctx, h, in, ids)
	if err == nil {
		for _, cid := range ids {
			if live[cid].State == agent.Live {
				return fmt.Errorf("%w: Grok Build session %s is currently open", agent.ErrDiverged, cid)
			}
		}
	}
	cur, err := m.SessionStamp(ctx, h, in, sid)
	if err != nil {
		return err
	}
	if cur != expect {
		return fmt.Errorf("%w: Grok Build session %s changed since it was recorded", agent.ErrDiverged, sid)
	}
	sql, err := sqlOf(h)
	if err != nil {
		return err
	}
	mk, ok := sql.(agent.SQLMaker)
	if !ok {
		return fmt.Errorf("%w: hopsesh deletes Grok Build sessions only on this machine", agent.ErrUnsupported)
	}
	for i := len(fam) - 1; i >= 0; i-- {
		db := sessionDBPath(h, in, fam[i])
		if err := mk.RemoveDB(ctx, db); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// Restore recreates a Grok Build session from its backup convfile idempotently.
func (m *Module) Restore(ctx context.Context, h agent.Host, in agent.Install, sid agent.SessionID, backup string) (agent.SessionStamp, error) {
	cf, err := readConvFile(h, backup)
	if err != nil {
		return "", err
	}
	cf.Header.ID = string(sid)
	if err := m.installOneSession(ctx, h, in, cf); err != nil {
		return "", err
	}
	return m.SessionStamp(ctx, h, in, sid)
}

// CleanupTargets lists child subagent IDs and non-DB companion files/directories to remove
// when cleaning up an old copy or undoing a move.
func (m *Module) CleanupTargets(ctx context.Context, h agent.Host, in agent.Install, sid agent.SessionID) ([]agent.SessionID, []string, error) {
	root := string(sid)
	if !validSessionID(root) {
		return nil, nil, agent.ErrNotFound
	}
	idx := readDaemonIndex(ctx, h, in)
	fam := familyIDs(root, idx)
	var children []agent.SessionID
	for _, cid := range fam[1:] {
		children = append(children, agent.SessionID(cid))
	}
	var paths []string
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	for _, cid := range fam {
		add(sessionMetaPath(h, in, cid))
		add(sessionDir(h, in, cid))
		if meta, _, err := readMeta(h, in, cid); err == nil && len(meta.WorkspacePaths) > 0 {
			rel := projectTranscriptsRel(meta.WorkspacePaths[0], cid)
			add(h.Path().Join(append([]string{in.Root(rootGrok)}, strings.Split(rel, "/")...)...))
		}
		if cid != root {
			add(childAnchorOf(h, in, root, cid))
		}
	}
	add(anchorOf(h, in, sid))
	childrenDir := strings.TrimSuffix(anchorOf(h, in, sid), ".jsonl") + ".children"
	add(childrenDir)
	sort.Strings(paths)
	return children, paths, nil
}

// PlanChangeDir plans updating a Grok Build session's workspace folder in meta.json.
func (*Module) PlanChangeDir(_ context.Context, h agent.Host, in agent.Install, s agent.Summary, dir string) (agent.DirPlan, error) {
	if s.CWD == dir {
		return agent.DirPlan{From: s.CWD, To: dir, Method: agent.DirRecord}, nil
	}
	metaPath := sessionMetaPath(h, in, string(s.Key.Session))
	return agent.DirPlan{
		From:   s.CWD,
		To:     dir,
		Method: agent.DirRecord,
		Moves:  []agent.FileMove{{From: metaPath, To: metaPath}},
	}, nil
}

// ChangeDir updates meta.json's workspacePaths when the session is closed.
func (m *Module) ChangeDir(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary, p agent.DirPlan) error {
	if p.From == p.To {
		return nil
	}
	live, err := m.Live(ctx, h, in, []agent.SessionID{s.Key.Session})
	if err == nil && live[s.Key.Session].State == agent.Live {
		return errors.New("close this Grok Build conversation before changing its folder")
	}
	meta, _, err := readMeta(h, in, string(s.Key.Session))
	if err != nil {
		return err
	}
	meta.WorkspacePaths = []string{p.To}
	if err := writeMetaFile(h, in, string(s.Key.Session), meta); err != nil {
		return err
	}
	anchor := anchorOf(h, in, s.Key.Session)
	if cf, cerr := readConvFile(h, anchor); cerr == nil {
		cf.Header.WorkspacePaths = []string{p.To}
		cf.Header.Meta = meta
		if b, eerr := cf.encode(); eerr == nil {
			_ = h.FS().WriteFile(anchor, b, 0o600)
		}
	}
	return nil
}

// InSession returns "" because Grok Build has no in-session /cd command.
func (*Module) InSession(agent.Install, string) string { return "" }
