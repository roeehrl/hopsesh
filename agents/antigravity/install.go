package antigravity

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// RewriteFile rewrites a placed file for the target: the paths in it (the folder, the
// gemini folder agy links its outputs in, in each form agy writes them: plain, as a
// file:// URI, escaped in JSON) and, for a copy kept beside the original, the ids. A
// conversation file is rewritten row by row: every message the rows hold, field by field
// (pb.Rewrite), and the columns agy copies out of a step (its metadata, error, permissions
// and task details) taken again from the rewritten step. Other text files are rewritten
// as text (JSON lines as JSON); binary files are copied as they are.
func (m *Module) RewriteFile(ctx context.Context, h agent.Host, in agent.Install, f agent.PlacedFile, data []byte, p agent.Placement, rw agent.TextRewriter) ([]byte, error) {
	ren := renames(p, f)
	switch {
	case strings.HasPrefix(f.ToRel, "hopsesh/"+string(id)+"/sessions/"):
		c, err := parseConvFile(f.From.Rel, data)
		if err != nil {
			return nil, err
		}
		if c.Header.Root == "" && c.Header.Store != "" {
			m.recordStore(p.Key.Session, c.Header.Store)
		}
		fromStore := c.Header.Store
		toStore := targetStoreName(p, fromStore)
		maps := rewriteMaps(in, p, fromStore, toStore)
		for _, cid := range append([]string{c.Header.ID, c.Header.Root, c.Header.Parent}, c.Header.Children...) {
			addRename(ren, p, cid)
		}
		if len(ren) > 0 {
			knownIDs := append(slices.Clone(c.Header.Trajectories), trajectoryIDs(c.Rows)...)
			if c.Header.Root == "" {
				knownIDs = append(knownIDs, c.Header.Children...)
			}
			m.learnTrajectories(p, knownIDs)
		}
		if err := m.addTrajectories(ren, p); err != nil {
			return nil, err
		}
		if err := rewriteConv(ctx, h, in, &c, fromStore, toStore, maps, ren, rw); err != nil {
			return nil, fmt.Errorf("%s: %w", f.From.Rel, err)
		}
		return c.encode()
	}
	fromStore, toStore := m.fileStores(f, p)
	maps := rewriteMaps(in, p, fromStore, toStore)
	if err := m.addTrajectories(ren, p); err != nil {
		return nil, err
	}
	switch {
	case isAnnotation(f.ToRel):
		out := idText(rw.Text(string(data), maps), ren)
		if p.Title != "" && path.Base(f.ToRel) == string(p.Key.Session)+".pbtxt" {
			b, err := withTitle([]byte(out), p.Title)
			if err != nil {
				return nil, err
			}
			out = string(b)
		}
		return []byte(rw.Secrets(out)), nil // the title is often the first prompt
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		// A picture, an archive: no path is rewritten in it, and a secret in it is
		// counted but cannot be redacted.
		if rw.HasSecrets(data) && rw.Secrets(string(data)) != string(data) {
			return nil, fmt.Errorf("%s holds a likely secret hopsesh cannot redact (not text); move it without --redact", f.From.Rel)
		}
		return data, nil
	}
	s := string(data)
	if strings.HasSuffix(f.ToRel, ".jsonl") {
		out, err := rw.JSON(s, maps)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.From.Rel, err)
		}
		return []byte(rw.Secrets(idText(out, ren))), nil
	}
	return []byte(rw.Secrets(idText(rw.Text(s, maps), ren))), nil
}

func (m *Module) recordStore(sid agent.SessionID, storeName string) {
	if sid == "" || storeName == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stores == nil {
		m.stores = map[agent.SessionID]string{}
	}
	m.stores[sid] = storeName
}

func (m *Module) sourceStore(sid agent.SessionID) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stores[sid]
}

func targetStoreName(p agent.Placement, fromStore string) string {
	if slicesHasStore(p.TargetStore) {
		return p.TargetStore
	}
	return fromStore
}

func storeOfRel(rel string) string {
	parts := strings.SplitN(rel, "/", 3)
	if len(parts) == 3 && slicesHasStore(parts[0]) && (parts[1] == "annotations" || parts[1] == "brain") {
		return parts[0]
	}
	return ""
}

func (m *Module) fileStores(f agent.PlacedFile, p agent.Placement) (fromStore, toStore string) {
	fromStore = storeOfRel(f.From.Rel)
	toStore = storeOfRel(f.ToRel)
	if fromStore == "" {
		fromStore = m.sourceStore(p.Key.Session)
	}
	if toStore == "" {
		toStore = targetStoreName(p, fromStore)
	}
	return fromStore, toStore
}

func rewriteMaps(in agent.Install, p agent.Placement, fromStore, toStore string) []agent.Mapping {
	var raw []agent.Mapping
	if fromStore != "" && toStore != "" && fromStore != toStore {
		tgtGemini := in.Root(rootGemini)
		srcGemini := tgtGemini
		for _, pm := range p.Mappings {
			if pm.To == tgtGemini && pm.From != "" {
				srcGemini = pm.From
				break
			}
		}
		if srcGemini != "" && tgtGemini != "" {
			srcSep, tgtSep := "/", "/"
			if strings.Contains(srcGemini, `\`) {
				srcSep = `\`
			}
			if strings.Contains(tgtGemini, `\`) {
				tgtSep = `\`
			}
			sm := agent.Mapping{
				From: strings.TrimRight(srcGemini, `/\`) + srcSep + fromStore,
				To:   strings.TrimRight(tgtGemini, `/\`) + tgtSep + toStore,
			}
			if srcSep != tgtSep {
				sm.ToSep = tgtSep
			}
			raw = append(raw, sm)
		}
	}
	raw = append(raw, p.Mappings...)
	return pathMappings(raw)
}

// learnTrajectories records the new trajectory ids of a copy kept beside the original:
// each a UUID made from the copy's id and the old one (derivedID), so a recovery makes
// the same.
func (m *Module) learnTrajectories(p agent.Placement, old []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.trajectories == nil {
		m.trajectories = map[agent.SessionID]map[string]string{}
	}
	t := m.trajectories[p.Key.Session]
	if t == nil {
		t = map[string]string{}
		m.trajectories[p.Key.Session] = t
	}
	for _, o := range old {
		if len(o) >= 8 && o != string(p.SourceID) && o != string(p.Key.Session) {
			t[o] = derivedID(string(p.Key.Session), o)
		}
	}
}

// addTrajectories adds to a copy's renames the trajectory ids its conversation files
// gave (learnTrajectories). A copy's file rewritten before them fails: its trajectory
// ids would be left.
func (m *Module) addTrajectories(ren map[string]string, p agent.Placement) error {
	if len(ren) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.trajectories[p.Key.Session]
	if !ok {
		return fmt.Errorf("antigravity: the conversation file of %s is rewritten after its other files", p.Key.Session)
	}
	for o, n := range t {
		if _, has := ren[o]; !has {
			ren[o] = n
		}
	}
	return nil
}

// isAnnotation reports whether a placed file is a store's annotation.
func isAnnotation(rel string) bool {
	parts := strings.Split(rel, "/")
	return len(parts) == 3 && parts[1] == "annotations" && strings.HasSuffix(parts[2], ".pbtxt")
}

// renames are the new ids of a copy kept beside the original (none for a move): the
// conversation's, and that of the conversation whose file f is (a subagent's).
func renames(p agent.Placement, f agent.PlacedFile) map[string]string {
	ren := map[string]string{}
	if p.SourceID == "" || p.SourceID == p.Key.Session {
		return ren
	}
	ren[string(p.SourceID)] = string(p.Key.Session)
	for _, part := range strings.Split(f.From.Rel, "/") {
		addRename(ren, p, strings.TrimSuffix(strings.TrimSuffix(strings.TrimSuffix(part, ".jsonl"), ".pbtxt"), ".json"))
	}
	return ren
}

// addRename adds a subagent's conversation's new id (derivedID), for an id that looks like
// one of Antigravity's.
func addRename(ren map[string]string, p agent.Placement, cid string) {
	if p.SourceID == "" || p.SourceID == p.Key.Session || cid == "" || ren[cid] != "" || !uuidRE(cid) {
		return
	}
	if cid == string(p.Key.Session) {
		return
	}
	ren[cid] = derivedID(string(p.Key.Session), cid)
}

// uuidRE reports whether s has a UUID's form.
func uuidRE(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}

// idText renames ids in text.
func idText(s string, ren map[string]string) string {
	if len(ren) == 0 {
		return s
	}
	pairs := make([]string, 0, 2*len(ren))
	for o, n := range ren {
		pairs = append(pairs, o, n)
	}
	return strings.NewReplacer(pairs...).Replace(s)
}

// pathMappings are a move's mappings with the forms agy also writes paths in: a file://
// URI (percent-encoded or not), and a JSON string's (escaped) where it differs from the
// path. A URI is mapped with its scheme, so it is matched before the path inside it: that
// path alone would become a Windows one (file://C:\src, which is no URI).
func pathMappings(maps []agent.Mapping) []agent.Mapping {
	out := slices.Clone(maps)
	for _, m := range maps {
		if m.From == m.To {
			continue
		}
		f, t := uriEscape(m.From), uriEscape(m.To)
		out = append(out, agent.Mapping{From: "file://" + f, To: "file://" + t})
		if pf, pt := uriSlash(m.From), uriSlash(m.To); pf != f {
			out = append(out, agent.Mapping{From: "file://" + pf, To: "file://" + pt})
		}
		if f != m.From {
			out = append(out, agent.Mapping{From: f, To: t})
		}
		if f, t := jsonEscape(m.From), jsonEscape(m.To); f != m.From || t != m.To {
			out = append(out, agent.Mapping{From: f, To: t})
		}
	}
	return out
}

// uriEscape is a path as a file:// URI holds it (without the scheme).
func uriEscape(p string) string { return (&url.URL{Path: uriSlash(p)}).EscapedPath() }

// uriSlash is uriEscape's path before it is percent-encoded: C:\src is /C:/src.
func uriSlash(p string) string {
	slash := strings.ReplaceAll(p, `\`, "/")
	if len(slash) > 1 && slash[1] == ':' {
		slash = "/" + slash
	}
	return slash
}

// jsonEscape is a string as a JSON string holds it (without the quotes).
func jsonEscape(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

// pathForms are the old and new paths of the mappings (pathMappings: each form agy
// writes) for pb.Rewrite.
func pathForms(maps []agent.Mapping) (old, new []string) {
	for _, m := range maps {
		if m.From == m.To || m.From == "" {
			continue
		}
		old, new = append(old, m.From), append(new, m.To)
	}
	return old, new
}

// rewriteConv rewrites a conversation's rows: the paths in every message and the
// project, and for a copy kept beside the original the ids.
func rewriteConv(ctx context.Context, h agent.Host, in agent.Install, c *convFile, fromStore, toStore string, maps []agent.Mapping, ren map[string]string, rw agent.TextRewriter) error {
	old, new := pathForms(maps)
	paths := pb.Rewriter{Old: old, New: new,
		Text: func(s string) string { return rw.Text(s, maps) },
		JSON: func(s string) (string, error) { return rw.JSON(s, maps) }}
	var oldIDs, newIDs []string
	for o, n := range ren {
		oldIDs, newIDs = append(oldIDs, o), append(newIDs, n)
	}
	ids := pb.Rewriter{Old: oldIDs, New: newIDs, Text: func(s string) string { return idText(s, ren) }}
	// rewrite applies both to one message (name "" is one the schema does not know), then
	// hands the core every piece of text in it that holds a likely secret, to count it and
	// redact it when the move does.
	rewrite := func(b []byte, name, at string) ([]byte, error) {
		var err error
		for _, r := range []pb.Rewriter{paths, ids} {
			if len(r.Old) == 0 {
				continue
			}
			if name == "" {
				b, err = pb.RewriteUnknown(b, at, r)
			} else {
				b, err = pb.Rewrite(b, name, r)
			}
			if err != nil {
				return nil, err
			}
		}
		return pb.Secrets(b, name, at, rw.HasSecrets, rw.Secrets)
	}
	for _, t := range convTables {
		for _, r := range c.Rows[t.name] {
			for i, v := range r {
				if s, ok := v.(string); ok && rw.HasSecrets([]byte(s)) {
					r[i] = rw.Secrets(s)
				}
			}
		}
	}
	h2 := &c.Header
	if toStore != "" {
		h2.Store = toStore
	}
	h2.ID, h2.Root, h2.Parent = renamed(h2.ID, ren), renamed(h2.Root, ren), renamed(h2.Parent, ren)
	for i, x := range h2.Children {
		h2.Children[i] = renamed(x, ren)
	}
	for i, x := range h2.Files {
		h2.Files[i] = rewriteStoreRel(renameRel(x, ren), toStore)
	}
	for i, x := range h2.Trajectories {
		h2.Trajectories[i] = renamed(x, ren)
	}
	switchStore := toStore != "" && fromStore != "" && toStore != fromStore
	srcCol := col("trajectory_meta", "source")
	for _, r := range c.Rows["trajectory_meta"] {
		for _, i := range []int{col("trajectory_meta", "trajectory_id"), col("trajectory_meta", "cascade_id")} {
			if s, ok := r[i].(string); ok {
				r[i] = idText(s, ren)
			}
		}
		if switchStore && srcCol >= 0 && srcCol < len(r) {
			if srcVal, ok := r[srcCol].(int64); ok && srcVal != int64(pb.TrajectorySubagent) {
				r[srcCol] = int64(rootSourceFor(toStore))
			}
		}
	}
	for _, r := range c.Rows["trajectory_metadata_blob"] {
		b, ok := r[1].([]byte)
		if !ok {
			continue
		}
		nb, err := rewrite(b, pb.TrajectoryMessage, "trajectory")
		if err != nil {
			return err
		}
		if nb, err = projectHere(h, in, nb, toStore); err != nil {
			return err
		}
		r[1] = nb
	}
	steps := c.Rows["steps"]
	payload := col("steps", "step_payload")
	for _, r := range steps {
		at := fmt.Sprintf("step %v", r[col("steps", "idx")])
		oldPayload, _ := r[payload].([]byte)
		var newPayload []byte
		if oldPayload != nil {
			var err error
			if newPayload, err = rewrite(oldPayload, pb.StepMessage, at); err != nil {
				return err
			}
			r[payload] = newPayload
		}
		// The columns agy copies out of the step: taken again from the rewritten step
		// when they are the step's field, else rewritten on their own.
		for _, dc := range derivedColumns {
			i := col("steps", dc.name)
			v, ok := r[i].([]byte)
			if !ok {
				continue // NULL stays NULL
			}
			if was, has := pb.FieldBytes(oldPayload, dc.field); has && bytes.Equal(was, v) {
				if now, has := pb.FieldBytes(newPayload, dc.field); has {
					r[i] = slices.Clone(now)
					continue
				}
			}
			nv, err := rewrite(v, "", at+" "+dc.name)
			if err != nil {
				return err
			}
			r[i] = nv
		}
		if v, ok := r[col("steps", "render_info")].([]byte); ok {
			nv, err := rewrite(v, "", at+" render_info")
			if err != nil {
				return err
			}
			r[col("steps", "render_info")] = nv
		}
	}
	for _, r := range c.Rows["gen_metadata"] {
		if b, ok := r[1].([]byte); ok {
			nb, err := rewrite(b, pb.GeneratorMessage, fmt.Sprintf("generation %v", r[0]))
			if err != nil {
				return err
			}
			r[1] = nb // size stays: agy's own count, not the blob's length
		}
	}
	for _, t := range []string{"executor_metadata", "parent_references", "battle_mode_infos"} {
		for _, r := range c.Rows[t] {
			if b, ok := r[1].([]byte); ok {
				nb, err := rewrite(b, "", fmt.Sprintf("%s %v", t, r[0]))
				if err != nil {
					return err
				}
				r[1] = nb
			}
		}
	}
	return nil
}

// derivedColumns are the steps columns agy fills from a field of the step.
var derivedColumns = []struct {
	name  string
	field protowire.Number
}{
	{"metadata", 5},
	{"error_details", 31},
	{"permissions", 133},
	{"task_details", 148},
}

func renamed(s string, ren map[string]string) string {
	if n := ren[s]; n != "" {
		return n
	}
	return s
}

// projectHere is a trajectory with its project, when that project is not set up on the
// target (no {gemini}/config/projects/<id>.json there), changed to the one agy gives a
// conversation outside a project: agy may not open a conversation of a project it does
// not know. hopsesh never writes the projects' settings.
func projectHere(h agent.Host, in agent.Install, b []byte, toStore string) ([]byte, error) {
	defProj := defaultProjectFor(toStore)
	t, err := pb.ReadTrajectory(b)
	if err != nil {
		return b, err
	}
	if t.ProjectID == "" || t.ProjectID == defaultProject || t.ProjectID == defaultAppProject {
		if t.ProjectID != "" && t.ProjectID != defProj {
			return pb.SetBytes(b, 18, []byte(defProj))
		}
		return b, nil
	}
	if ok, _ := projectSetUp(h, in, t.ProjectID); ok {
		return b, nil
	}
	return pb.SetBytes(b, 18, []byte(defProj))
}

// projectSetUp reports whether a project is set up in the install's gemini folder.
func projectSetUp(h agent.Host, in agent.Install, project string) (bool, error) {
	root := in.Root(rootGemini)
	if !idRE.MatchString(project) || root == "" {
		return false, nil
	}
	_, err := h.FS().Stat(h.Path().Join(root, "config", "projects", project+".json"))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// InstallsViaVendor reports true: the placed files are the conversation's files and
// hopsesh's copy of its rows, from which AfterInstall makes the databases.
func (*Module) InstallsViaVendor() bool { return true }

// placedFamily is the conversation files placed for a conversation: its own and its
// subagents', in the order their databases are made (subagents first, deepest first).
func placedFamily(h agent.Host, in agent.Install, sid agent.SessionID) ([]convFile, error) {
	read := func(p string) (convFile, error) {
		fi, err := h.FS().Stat(p)
		if err != nil {
			return convFile{}, err
		}
		data, err := h.FS().ReadFile(p, fi.Size()+1)
		if err != nil {
			return convFile{}, err
		}
		return parseConvFile(p, data)
	}
	root, err := read(anchorOf(h, in, sid))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: no placed copy of the Antigravity conversation %s", agent.ErrNotFound, sid)
		}
		return nil, err
	}
	if root.Header.ID != string(sid) {
		return nil, fmt.Errorf("the placed copy of %s holds the conversation %s", sid, root.Header.ID)
	}
	out := []convFile{root}
	for _, cid := range root.Header.Children {
		c, err := read(h.Path().Join(in.Root(rootGemini), childRel(string(sid), cid)))
		if err != nil {
			return nil, err
		}
		if c.Header.ID != cid || c.Header.Store != root.Header.Store {
			return nil, fmt.Errorf("the placed copy of the subagent's conversation %s does not match its root's", cid)
		}
		out = append(out, c)
	}
	slices.Reverse(out)
	return out, nil
}

// AfterInstall makes the placed conversation's databases from its files: each subagent's,
// then its own, each only where none is and no program has that conversation open, in a
// file written beside it and then linked in (agent.SQLMaker), mode 0600. One already there
// with the same rows (an install run again) is left; one with other rows is ErrDiverged.
func (m *Module) AfterInstall(ctx context.Context, h agent.Host, in agent.Install, key agent.SessionKey, _ agent.Placement) error {
	fam, err := placedFamily(h, in, key.Session)
	if err != nil {
		return err
	}
	st, ok := storeOf(h, in, fam[0].Header.Store)
	if !ok {
		return fmt.Errorf("the store %s is not in this gemini folder", fam[0].Header.Store)
	}
	sq, err := sqlOf(h)
	if err != nil {
		return err
	}
	mk, ok := sq.(agent.SQLMaker)
	if !ok {
		return fmt.Errorf("%w: hopsesh cannot make Antigravity's conversations on that machine", agent.ErrUnsupported)
	}
	ids := make([]agent.SessionID, len(fam))
	for i, c := range fam {
		ids[i] = agent.SessionID(c.Header.ID)
	}
	live, err := m.Live(ctx, h, in, ids)
	if err != nil {
		return err
	}
	convs, err := conversations(h, st)
	if err != nil {
		return err
	}
	for _, c := range fam {
		if s := live[agent.SessionID(c.Header.ID)].State; s == agent.Live || s == agent.Unknown {
			return fmt.Errorf("%w: a program has the Antigravity conversation %s open (or hopsesh cannot tell), so hopsesh does not write it", agent.ErrLive, c.Header.ID)
		}
	}
	// A run cut short by an error takes out the databases it made, so none is left
	// without its root (one made before an interruption is found again on recovery).
	var made []string
	done := false
	defer func() {
		if !done {
			for _, db := range made {
				_ = mk.RemoveDB(ctx, db)
			}
		}
	}()
	for _, c := range fam {
		cid := c.Header.ID
		db := st.db(h, cid)
		if convs[cid] == nil {
			err := mk.MakeDB(ctx, db, conversationSQL, c.tables(), 0o600)
			if err == nil {
				made = append(made, db)
				continue
			}
			if !errors.Is(err, fs.ErrExist) {
				return fmt.Errorf("making the conversation %s: %w", cid, err)
			}
		}
		now, err := readConv(ctx, h, db)
		if err != nil {
			return err
		}
		if now.stamp() != c.stamp() {
			err := fmt.Errorf("%w: the Antigravity conversation %s is already here with other content", agent.ErrDiverged, cid)
			if cid != string(key.Session) {
				// Only the copy's own divergence means this run made nothing.
				err = fmt.Errorf("its subagent's conversation %s is already here with other content", cid)
			}
			return err
		}
	}
	done = true
	if len(made) > 0 {
		_ = mk.RemoveDB(ctx, st.summariesDB(h))
	}
	return nil
}

// Backup saves a conversation and its subagents' as a conversation file (with its
// subagents' rows after its own), under hopsesh's folder in the gemini folder.
func (m *Module) Backup(ctx context.Context, h agent.Host, in agent.Install, sid agent.SessionID) (string, agent.SessionStamp, error) {
	st, err := locate(h, in, sid)
	if err != nil {
		return "", "", err
	}
	fam, err := familyOf(ctx, h, st, string(sid))
	if err != nil {
		return "", "", err
	}
	name := h.Path().Base(st.Dir)
	var buf bytes.Buffer
	var stamp agent.SessionStamp
	for i, cid := range fam {
		hdr := convHeader{ID: cid, Store: name}
		if i == 0 {
			hdr.Children = fam[1:]
		} else {
			hdr.Root = string(sid)
		}
		b, err := exportConv(ctx, h, st, hdr)
		if err != nil {
			return "", "", err
		}
		if i == 0 {
			c, _ := parseConvFile("", b)
			stamp = c.stamp()
		}
		buf.Write(b)
		buf.WriteString(backupSeparator)
	}
	sum := sha256.Sum256(buf.Bytes())
	p := h.Path().Join(in.Root(rootGemini), "hopsesh", string(id), "backups", string(sid)+"-"+hex.EncodeToString(sum[:6])+".jsonl")
	if err := h.FS().WriteFile(p, buf.Bytes(), 0o600); err != nil {
		return "", "", err
	}
	return p, stamp, nil
}

// backupSeparator ends each conversation file in a backup.
const backupSeparator = "{\"end\":true}\n"

// readBackup is a backup's conversation files, the root's first.
func readBackup(h agent.Host, p string) ([]convFile, error) {
	fi, err := h.FS().Stat(p)
	if err != nil {
		return nil, err
	}
	data, err := h.FS().ReadFile(p, fi.Size()+1)
	if err != nil {
		return nil, err
	}
	var out []convFile
	for _, part := range strings.Split(string(data), backupSeparator) {
		if strings.TrimSpace(part) == "" {
			continue
		}
		c, err := parseConvFile(p, []byte(part))
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, &agent.FormatError{Path: p, Err: errors.New("the backup holds no conversation")}
	}
	return out, nil
}

// Delete removes a conversation's database and its subagents' while no program has any
// of them open and its stamp is still expect. Its brain/ folder and annotation are files
// the move placed: undo removes those itself.
func (m *Module) Delete(ctx context.Context, h agent.Host, in agent.Install, sid agent.SessionID, expect agent.SessionStamp) error {
	if expect == "" {
		return fmt.Errorf("%w: a delete names the state it deletes", agent.ErrDenied)
	}
	st, err := locate(h, in, sid)
	if err != nil {
		return err
	}
	fam, err := familyOf(ctx, h, st, string(sid))
	if err != nil {
		return err
	}
	if fam2, err := placedFamily(h, in, sid); err == nil {
		for _, c := range fam2 {
			if !slices.Contains(fam, c.Header.ID) {
				fam = append(fam, c.Header.ID)
			}
		}
	}
	ids := make([]agent.SessionID, len(fam))
	for i, cid := range fam {
		ids[i] = agent.SessionID(cid)
	}
	live, err := m.Live(ctx, h, in, ids)
	if err != nil {
		return err
	}
	for _, cid := range ids {
		if s := live[cid].State; s == agent.Live || s == agent.Unknown {
			return fmt.Errorf("%w: a program has the Antigravity conversation %s open (or hopsesh cannot tell)", agent.ErrLive, cid)
		}
	}
	now, err := m.SessionStamp(ctx, h, in, sid)
	if err != nil {
		return err
	}
	if now != expect {
		return fmt.Errorf("%w: the Antigravity conversation %s changed", agent.ErrDiverged, sid)
	}
	sq, err := sqlOf(h)
	if err != nil {
		return err
	}
	mk, ok := sq.(agent.SQLMaker)
	if !ok {
		return fmt.Errorf("%w: hopsesh cannot remove Antigravity's conversations on that machine", agent.ErrUnsupported)
	}
	convs, err := conversations(h, st)
	if err != nil {
		return err
	}
	// Subagents' first: the conversation itself goes last, so a delete cut short is
	// finished by running it again.
	for i := len(fam) - 1; i >= 0; i-- {
		if convs[fam[i]] == nil {
			continue
		}
		if err := mk.RemoveDB(ctx, st.db(h, fam[i])); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	_ = mk.RemoveDB(ctx, st.summariesDB(h))
	return nil
}

// CleanupTargets enumerates subagent IDs and companion files/directories (annotations,
// presence locks, brain/ folders, virtual anchors, and lineage sidecars) belonging to sid.
func (m *Module) CleanupTargets(ctx context.Context, h agent.Host, in agent.Install, sid agent.SessionID) (children []agent.SessionID, paths []string, err error) {
	st, err := locate(h, in, sid)
	if err != nil {
		return nil, nil, err
	}
	fam, err := familyOf(ctx, h, st, string(sid))
	if err != nil {
		return nil, nil, err
	}
	if fam2, err := placedFamily(h, in, sid); err == nil {
		for _, c := range fam2 {
			if !slices.Contains(fam, c.Header.ID) {
				fam = append(fam, c.Header.ID)
			}
		}
	}
	for i, cid := range fam {
		if i > 0 {
			children = append(children, agent.SessionID(cid))
		}
		anchor := anchorOf(h, in, agent.SessionID(cid))
		paths = append(paths,
			st.annotation(h, cid),
			st.presence(h, cid),
			h.Path().Join(st.Dir, "brain", cid),
			anchor,
			anchor+".hopsesh.json",
			anchor+".hopsesh-tree.json",
		)
	}
	return children, paths, nil
}

// Restore makes a backed-up conversation's databases again (AfterInstall's way): one
// there with the backup's rows is left, one with other rows is ErrDiverged.
func (m *Module) Restore(ctx context.Context, h agent.Host, in agent.Install, sid agent.SessionID, backup string) (agent.SessionStamp, error) {
	fam, err := readBackup(h, backup)
	if err != nil {
		return "", err
	}
	if fam[0].Header.ID != string(sid) {
		return "", fmt.Errorf("the backup %s holds the conversation %s, not %s", backup, fam[0].Header.ID, sid)
	}
	st, ok := storeOf(h, in, fam[0].Header.Store)
	if !ok {
		return "", fmt.Errorf("the store %s is not in this gemini folder", fam[0].Header.Store)
	}
	sq, err := sqlOf(h)
	if err != nil {
		return "", err
	}
	mk, ok := sq.(agent.SQLMaker)
	if !ok {
		return "", fmt.Errorf("%w: hopsesh cannot make Antigravity's conversations on that machine", agent.ErrUnsupported)
	}
	convs, err := conversations(h, st)
	if err != nil {
		return "", err
	}
	slices.Reverse(fam) // subagents' first
	for _, c := range fam {
		db := st.db(h, c.Header.ID)
		if convs[c.Header.ID] == nil {
			if err := mk.MakeDB(ctx, db, conversationSQL, c.tables(), 0o600); err == nil {
				continue
			} else if !errors.Is(err, fs.ErrExist) {
				return "", err
			}
		}
		now, err := readConv(ctx, h, db)
		if err != nil {
			return "", err
		}
		if now.stamp() != c.stamp() {
			return "", fmt.Errorf("%w: the Antigravity conversation %s is here with other content", agent.ErrDiverged, c.Header.ID)
		}
	}
	_ = mk.RemoveDB(ctx, st.summariesDB(h))
	return fam[len(fam)-1].stamp(), nil
}

// PlanChangeDir refuses: hopsesh does not change an Antigravity conversation's folder in place.
// The folder is in many of its rows (every tool call's paths, the workspace links), which
// agy also keeps in its list cache; rewriting them under agy is not something hopsesh
// does without having seen agy take it. agy can open the conversation with another
// folder added, which is the way to carry on elsewhere.
func (m *Module) PlanChangeDir(_ context.Context, h agent.Host, in agent.Install, s agent.Summary, dir string) (agent.DirPlan, error) {
	main := s.Path
	if main == "" {
		main = anchorOf(h, in, s.Key.Session)
	}
	return agent.DirPlan{From: s.CWD, To: dir, Method: agent.DirAgent, Main: main,
		Blockers: []string{fmt.Sprintf("hopsesh does not change an Antigravity conversation's folder; resume it with the folder added instead: agy -r %s --add-dir %s", s.Key.Session, dir)}}, nil
}

// ChangeDir is refused (PlanChangeDir).
func (m *Module) ChangeDir(_ context.Context, _ agent.Host, _ agent.Install, s agent.Summary, p agent.DirPlan) error {
	return fmt.Errorf("%w: hopsesh does not change an Antigravity conversation's folder; resume with --add-dir: agy -r %s --add-dir %s", agent.ErrUnsupported, s.Key.Session, p.To)
}

// InSession returns nothing: agy has no command that changes an open conversation's folder.
func (*Module) InSession(agent.Install, string) string { return "" }
