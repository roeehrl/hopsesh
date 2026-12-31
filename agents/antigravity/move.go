package antigravity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// A conversation moves as files: its conversation file (convfile.go) at its anchor,
// {gemini}/hopsesh/antigravity/sessions/<id>.jsonl, each subagent's beside it in
// <id>.children/, and, at their places in the store, its brain/ folders and annotations.
// The core places them all (journaled); then AfterInstall makes each conversation's
// database from its file, subagents first, only where no database of that id is and no
// program holds its presence lock. agy picks up only *.db files, so it never sees a
// conversation without its outputs. Nothing else in the store is written: not the
// summaries cache, history.jsonl or cache/last_conversations.json, which agy rebuilds.
//
// A copy kept beside the original (keep-both, a fork) comes in under the id the core
// minted for it; its subagents' conversations and its trajectories get new ids made from
// the old ones and the new id, so running the install again (a recovery) makes the same
// ones, and every occurrence of an old id in the rows and the paths changes.

var (
	_ agent.Materializer    = (*Module)(nil)
	_ agent.FileRewriter    = (*Module)(nil)
	_ agent.VendorInstaller = (*Module)(nil)
	_ agent.SessionStore    = (*Module)(nil)
	_ agent.SessionIDMinter = (*Module)(nil)
	_ agent.DirChanger      = (*Module)(nil)
)

// defaultProject is the project agy gives a conversation started outside one.
const defaultProject = "default-cli-project"

// childRel is a subagent's conversation file, beside its root's anchor.
func childRel(root, child string) string {
	return strings.TrimSuffix(agent.AnchorRel(id, agent.SessionID(root)), ".jsonl") + ".children/" + child + ".jsonl"
}

// storeOf is the store a store folder name names.
func storeOf(h agent.Host, in agent.Install, name string) (store, bool) {
	for _, s := range stores(h, in) {
		if h.Path().Base(s.Dir) == name {
			return s, true
		}
	}
	return store{}, false
}

// skippedBrain are the folders of a conversation's brain/ that do not move: the git
// worktrees of its subagents, which a move does not set up again.
var skippedBrain = []string{".system_generated/worktrees"}

// layout is every file of a conversation and its subagents', the main file first: the
// conversation files (made from the databases), the annotations and the brain/ files.
func (m *Module) layout(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary) (agent.Bundle, store, []string, error) {
	root := string(s.Key.Session)
	st, err := locate(h, in, s.Key.Session)
	if err != nil {
		return agent.Bundle{}, store{}, nil, err
	}
	fam, err := familyOf(ctx, h, st, root)
	if err != nil {
		return agent.Bundle{}, store{}, nil, err
	}
	convs, err := conversations(h, st)
	if err != nil {
		return agent.Bundle{}, store{}, nil, err
	}
	name := h.Path().Base(st.Dir)
	size := func(cid string) int64 {
		if f := convs[cid]; f != nil {
			return f.DB.Size() + max(fileSize(f.WAL), 0)
		}
		return 0
	}
	b := agent.Bundle{Files: []agent.BundleFile{{Root: rootGemini, Rel: agent.AnchorRel(id, s.Key.Session), Role: agent.RoleMain,
		Rewrite: agent.RewriteModule, Virtual: true, Size: size(root)}}}
	for _, cid := range fam[1:] {
		b.Files = append(b.Files, agent.BundleFile{Root: rootGemini, Rel: childRel(root, cid), Role: agent.RoleSide,
			Rewrite: agent.RewriteModule, Virtual: true, Size: size(cid)})
	}
	notes := annotationInfos(h, st)
	skipped := 0
	for i, cid := range fam {
		if fi := notes[cid]; i == 0 || fi != nil {
			// The root's always: it carries the title to the target.
			b.Files = append(b.Files, agent.BundleFile{Root: rootGemini, Rel: name + "/annotations/" + cid + ".pbtxt", Role: agent.RoleSide,
				Rewrite: agent.RewriteModule, Virtual: true, Size: max(fileSize(fi), 64)})
		}
		files, n, err := brainFiles(h, st, cid)
		if err != nil {
			return agent.Bundle{}, store{}, nil, err
		}
		skipped += n
		for _, f := range files {
			b.Files = append(b.Files, agent.BundleFile{Root: rootGemini, Rel: name + "/brain/" + cid + "/" + f.rel, Role: agent.RoleSide,
				Rewrite: agent.RewriteModule, Size: f.size})
		}
	}
	if skipped > 0 {
		b.Warnings = append(b.Warnings, "the git worktrees Antigravity's subagents made for this conversation (in its brain folder) do not move: hopsesh does not set them up again")
	}
	for _, np := range discoverSharedNotePaths(h, in, s.Key.Session) {
		if rel, ok := h.Path().Rel(in.Root(rootGemini), np); ok {
			if fi, serr := h.FS().Stat(np); serr == nil && fi.Mode().IsRegular() {
				b.Files = append(b.Files, agent.BundleFile{
					Root:    rootGemini,
					Rel:     strings.ReplaceAll(rel, `\`, "/"),
					Size:    fi.Size(),
					Role:    agent.RoleSide,
					Rewrite: agent.RewriteModule,
				})
			}
		}
	}
	return b, st, fam, nil
}

type brainFile struct {
	rel  string
	size int64
}

// brainFiles are a conversation's files in brain/<id>/ (none when it has no folder), and
// how many folders were skipped (skippedBrain).
func brainFiles(h agent.Host, st store, cid string) ([]brainFile, int, error) {
	top := h.Path().Join(st.Dir, "brain", cid)
	var out []brainFile
	skipped := 0
	var walk func(dir, rel string) error
	walk = func(dir, rel string) error {
		infos, err := h.FS().ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		for _, fi := range infos {
			r := path.Join(rel, fi.Name())
			switch {
			case fi.IsDir():
				if containsStr(skippedBrain, r) {
					skipped++
					continue
				}
				if err := walk(h.Path().Join(dir, fi.Name()), r); err != nil {
					return err
				}
			case fi.Mode().IsRegular():
				out = append(out, brainFile{rel: r, size: fi.Size()})
			}
		}
		return nil
	}
	if err := walk(top, ""); err != nil {
		return nil, 0, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].rel < out[j].rel })
	return out, skipped, nil
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func fileSize(fi fs.FileInfo) int64 {
	if fi == nil {
		return 0
	}
	return fi.Size()
}

// familyOf is a conversation and its descendants (subagents' conversations, theirs too) in
// its store, the conversation first: the store's summaries cache names each subagent's
// parent, and a conversation the cache lacks is read from its own database.
func familyOf(ctx context.Context, h agent.Host, st store, root string) ([]string, error) {
	convs, err := conversations(h, st)
	if err != nil {
		return nil, err
	}
	rows := summaries(ctx, h, st)
	children := map[string][]string{}
	addEdge := func(p, sid string) {
		if p == "" || sid == "" || p == sid || convs[sid] == nil {
			return
		}
		if !slices.Contains(children[p], sid) {
			children[p] = append(children[p], sid)
		}
	}
	for sid := range convs {
		if sid == root {
			continue
		}
		parent := ""
		rootID := ""
		if r, ok := rows[sid]; ok {
			parent = r.Parent
		} else if c, err := readConv(ctx, h, st.db(h, sid)); err == nil {
			parent = c.Trajectory.ParentID
			rootID = c.Trajectory.RootID
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if parent != "" {
			addEdge(parent, sid)
		} else if rootID == root {
			addEdge(root, sid)
		}
	}
	out := []string{root}
	seen := map[string]bool{root: true}
	for i := 0; i < len(out); i++ {
		dir := h.Path().Join(st.Dir, "brain", out[i], ".system_generated", "subagents")
		if entries, rerr := h.FS().ReadDir(dir); rerr == nil {
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
					continue
				}
				cid := strings.TrimSuffix(e.Name(), ".json")
				if b, rerr := h.FS().ReadFile(h.Path().Join(dir, e.Name()), 16<<20); rerr == nil {
					var sc subagentSidecarJSON
					if json.Unmarshal(b, &sc) == nil && sc.ConversationID != "" {
						cid = sc.ConversationID
					}
				}
				addEdge(out[i], cid)
			}
		}
		kids := children[out[i]]
		sort.Strings(kids)
		for _, k := range kids {
			if !seen[k] {
				seen[k] = true
				out = append(out, k)
			}
		}
	}
	return out, nil
}

// Bundle is the conversation's file and its subagents', its annotation and its brain/
// files. Where nothing reads databases (a peer's package), the files hopsesh placed are
// the bundle, as the conversation file names them.
func (m *Module) Bundle(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary) (agent.Bundle, error) {
	if _, err := sqlOf(h); err != nil {
		return placedBundle(h, in, s)
	}
	b, st, _, err := m.layout(ctx, h, in, s)
	if err != nil {
		return agent.Bundle{}, err
	}
	b.Warnings = append(b.Warnings, moveWarnings(ctx, h, st, s)...)
	return b, nil
}

// moveWarnings are what a move's preview says about an Antigravity conversation: what the
// copy does not carry, and where an app's conversation lands.
func moveWarnings(ctx context.Context, h agent.Host, st store, s agent.Summary) []string {
	out := []string{"agy's list cache, its prompt history and its last-conversation entry are not carried: agy rebuilds the cache when it next starts, and the title moves in the conversation's annotation"}
	if c, err := readConv(ctx, h, st.db(h, string(s.Key.Session))); err == nil && c.Trajectory.ProjectID != "" && c.Trajectory.ProjectID != defaultProject && c.Trajectory.ProjectID != defaultAppProject {
		out = append(out, fmt.Sprintf("the conversation belongs to the Antigravity project %q; where that project is not set up, the copy moves to %s (hopsesh does not copy project settings)", c.Trajectory.ProjectID, defaultProject))
	}
	return out
}

// placedBundle is the bundle a conversation file at the session's anchor names: the files
// hopsesh placed, or a peer's package carries.
func placedBundle(h agent.Host, in agent.Install, s agent.Summary) (agent.Bundle, error) {
	anchor := anchorOf(h, in, s.Key.Session)
	fi, err := h.FS().Stat(anchor)
	if err != nil {
		return agent.Bundle{}, fmt.Errorf("%w: reading Antigravity's conversations needs SQLite on that machine", agent.ErrUnsupported)
	}
	data, err := h.FS().ReadFile(anchor, fi.Size()+1)
	if err != nil {
		return agent.Bundle{}, err
	}
	c, err := parseConvFile(anchor, data)
	if err != nil {
		return agent.Bundle{}, err
	}
	b := agent.Bundle{Files: []agent.BundleFile{{Root: rootGemini, Rel: agent.AnchorRel(id, s.Key.Session), Role: agent.RoleMain, Rewrite: agent.RewriteModule, Size: fi.Size()}}}
	for _, rel := range c.Header.Files {
		if !safeRel(rel) {
			return agent.Bundle{}, &agent.FormatError{Path: anchor, Err: fmt.Errorf("the file %q is not one hopsesh places", rel)}
		}
		fi, err := h.FS().Stat(h.Path().Join(in.Root(rootGemini), rel))
		if err != nil {
			return agent.Bundle{}, err
		}
		b.Files = append(b.Files, agent.BundleFile{Root: rootGemini, Rel: rel, Role: agent.RoleSide, Rewrite: agent.RewriteModule, Size: fi.Size()})
	}
	return b, nil
}

// safeRel reports whether a relative path in a conversation file is one of the places a
// move writes: a conversation file of hopsesh's, a store's brain/ file or annotation.
func safeRel(rel string) bool {
	if rel == "" || path.IsAbs(rel) || path.Clean(rel) != rel || strings.HasPrefix(rel, "../") || strings.Contains(rel, `\`) {
		return false
	}
	if strings.HasPrefix(rel, "hopsesh/"+string(id)+"/sessions/") || strings.HasPrefix(rel, "hopsesh/"+string(id)+"/trees/") {
		return true
	}
	parts := strings.SplitN(rel, "/", 3)
	if len(parts) < 3 || !slicesHasStore(parts[0]) {
		return false
	}
	return parts[1] == "brain" || parts[1] == "annotations" && !strings.Contains(parts[2], "/")
}

func slicesHasStore(name string) bool {
	for _, s := range storeDirs {
		if s.name == name {
			return true
		}
	}
	return false
}

// Materialize makes a virtual file: a conversation's file from its database (in one
// snapshot), or the root's annotation with its title.
func (m *Module) Materialize(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary, f agent.BundleFile) ([]byte, error) {
	root := string(s.Key.Session)
	st, err := locate(h, in, s.Key.Session)
	if err != nil {
		return nil, err
	}
	name := h.Path().Base(st.Dir)
	switch {
	case f.Rel == agent.AnchorRel(id, s.Key.Session):
		b, _, fam, err := m.layout(ctx, h, in, s)
		if err != nil {
			return nil, err
		}
		hdr := convHeader{ID: root, Store: name, Children: fam[1:]}
		for _, x := range b.Files[1:] {
			hdr.Files = append(hdr.Files, x.Rel)
		}
		return exportConv(ctx, h, st, hdr)
	case strings.HasPrefix(f.Rel, strings.TrimSuffix(agent.AnchorRel(id, s.Key.Session), ".jsonl")+".children/"):
		cid := strings.TrimSuffix(path.Base(f.Rel), ".jsonl")
		if !idRE.MatchString(cid) {
			return nil, fmt.Errorf("%s is not a file of the Antigravity conversation %s", f.Rel, root)
		}
		return exportConv(ctx, h, st, convHeader{ID: cid, Store: name, Root: root})
	case f.Rel == name+"/annotations/"+root+".pbtxt":
		b, err := h.FS().ReadFile(st.annotation(h, root), maxAnnotation)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if s.Title == "" {
			if len(b) == 0 {
				b = []byte("archived: false\n")
			}
			return b, nil
		}
		return withTitle(b, s.Title)
	case strings.HasPrefix(f.Rel, name+"/annotations/"):
		return h.FS().ReadFile(h.Path().Join(in.Root(rootGemini), f.Rel), maxAnnotation)
	}
	return nil, fmt.Errorf("%s is not a file of the Antigravity conversation %s", f.Rel, root)
}

// exportConv is a conversation's file, from its database in one snapshot.
func exportConv(ctx context.Context, h agent.Host, st store, hdr convHeader) ([]byte, error) {
	rows, err := readRows(ctx, h, st.db(h, hdr.ID), fileRead, agent.FileSQLLimits(ctx))
	if err != nil {
		return nil, agent.SQLTooLarge(ctx, err, ir.StageNative)
	}
	hdr.UserVersion = convUserVersion
	if hdr.Root == "" { // the root: its family's trajectory ids
		hdr.Trajectories = trajectoryIDs(rows)
		for _, cid := range hdr.Children {
			sq, err := sqlOf(h)
			if err != nil {
				return nil, err
			}
			r, err := sq.Query(ctx, st.db(h, cid), "SELECT trajectory_id FROM trajectory_meta")
			if err != nil {
				return nil, err
			}
			for _, x := range r.Rows {
				if t, ok := x["trajectory_id"].(string); ok && t != "" && !slices.Contains(hdr.Trajectories, t) {
					hdr.Trajectories = append(hdr.Trajectories, t)
				}
			}
		}
	}
	if hdr.Parent == "" {
		if c, err := readConv(ctx, h, st.db(h, hdr.ID)); err == nil {
			hdr.Parent = c.Trajectory.ParentID
		}
	}
	return convFile{Header: hdr, Rows: rows}.encode()
}

// trajectoryIDs are a conversation's trajectory ids, from its rows.
func trajectoryIDs(rows map[string][][]any) []string {
	var out []string
	i := col("trajectory_meta", "trajectory_id")
	for _, r := range rows["trajectory_meta"] {
		if t, ok := r[i].(string); ok && t != "" && !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// PlanMove places every file at its own place on the target, the conversation's id (and
// its subagents' and their folders') changed for a copy kept beside the original. The
// conversation files come first, the root's before its subagents': rewriting the root's
// tells RewriteFile the trajectory ids a copy renames in the other files.
func (m *Module) PlanMove(_, _ agent.Install, s agent.Summary, b agent.Bundle, p agent.Placement) (agent.MovePlan, error) {
	ren := renamesFor(string(s.Key.Session), string(p.Key.Session), familyInBundle(string(s.Key.Session), b))
	var mp agent.MovePlan
	files := slices.Clone(b.Files)
	anchor := agent.AnchorRel(id, s.Key.Session)
	rank := func(f agent.BundleFile) int {
		switch {
		case f.Rel == anchor:
			return 0
		case strings.HasPrefix(f.Rel, "hopsesh/"+string(id)+"/sessions/"):
			return 1
		}
		return 2
	}
	slices.SortStableFunc(files, func(a, b agent.BundleFile) int { return rank(a) - rank(b) })
	toStore := p.TargetStore
	for _, f := range files {
		to := rewriteStoreRel(renameRel(f.Rel, ren), toStore)
		if !safeRel(to) {
			return agent.MovePlan{}, fmt.Errorf("%s is not a file of the Antigravity conversation %s", f.Rel, s.Key.Session)
		}
		mp.Files = append(mp.Files, agent.PlacedFile{From: f, ToRoot: rootGemini, ToRel: to})
	}
	return mp, nil
}

// familyInBundle is a bundle's conversations: its root, and its subagents' from their
// conversation files.
func familyInBundle(root string, b agent.Bundle) []string {
	out := []string{root}
	prefix := strings.TrimSuffix(agent.AnchorRel(id, agent.SessionID(root)), ".jsonl") + ".children/"
	for _, f := range b.Files {
		if cid, ok := strings.CutPrefix(f.Rel, prefix); ok {
			out = append(out, strings.TrimSuffix(cid, ".jsonl"))
		}
	}
	return out
}

// renamesFor are the new ids of a family moved from the id from to the id to: none when
// they are the same; otherwise the root takes to and each subagent's an id made from to
// and its own.
func renamesFor(from, to string, family []string) map[string]string {
	if from == to || to == "" {
		return nil
	}
	ren := map[string]string{from: to}
	for _, cid := range family {
		if cid != from {
			ren[cid] = derivedID(to, cid)
		}
	}
	return ren
}

// derivedID is a UUID (version 4's form) made from a new id and an old one: the same two
// make the same id, so a recovery makes again the ids a first run made.
func derivedID(base, old string) string {
	sum := sha256.Sum256([]byte("hopsesh/antigravity\x00" + base + "\x00" + old))
	return uuidOf(sum[:16])
}

func uuidOf(b []byte) string {
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// NewSessionID is a new conversation id in Antigravity's form, a UUID.
func (*Module) NewSessionID(agent.Install, time.Time) agent.SessionID {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return agent.SessionID(uuidOf(b[:]))
}

// renameRel is a placed file's path with the ids in its folder and file names changed.
func renameRel(rel string, ren map[string]string) string {
	if len(ren) == 0 {
		return rel
	}
	parts := strings.Split(rel, "/")
	for i, p := range parts {
		for _, suffix := range []string{"", ".jsonl", ".pbtxt", ".json", ".children"} {
			if old, ok := strings.CutSuffix(p, suffix); ok && ren[old] != "" {
				parts[i] = ren[old] + suffix
				break
			}
		}
	}
	return strings.Join(parts, "/")
}

// Verify checks the rewritten files before anything is placed: each conversation file
// reads, every step and the trajectory with the partial schema, and its id is the one it
// is placed under.
func (m *Module) Verify(_ context.Context, h agent.Host, mp agent.MovePlan, staged map[string]string, p agent.Placement) error {
	var main bool
	for _, f := range mp.Files {
		if !strings.HasPrefix(f.ToRel, "hopsesh/"+string(id)+"/sessions/") {
			continue
		}
		file := staged[agent.StagedKey(f)]
		fi, err := h.FS().Stat(file)
		if err != nil {
			return err
		}
		data, err := h.FS().ReadFile(file, fi.Size()+1)
		if err != nil {
			return err
		}
		c, err := parseConvFile(file, data)
		if err != nil {
			return err
		}
		if want := strings.TrimSuffix(path.Base(f.ToRel), ".jsonl"); c.Header.ID != want {
			return fmt.Errorf("the conversation file for %s holds the conversation %s", want, c.Header.ID)
		}
		if err := checkRows(c.Rows); err != nil {
			return &agent.FormatError{Path: file, Err: err}
		}
		if f.From.Role == agent.RoleMain {
			main = c.Header.ID == string(p.Key.Session)
		}
	}
	if !main {
		return fmt.Errorf("the move has no conversation file for %s", p.Key.Session)
	}
	return nil
}
