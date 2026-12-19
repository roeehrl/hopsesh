package grok

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

const (
	keyManifest          = "agentHost:sessionManifest"
	keyListingProjection = "agentHost:listingProjection"
	prefixBlob           = "agentKv:blob:"
	prefixPrompt         = "agentHost:prompt:"
	prefixTurns          = "agentHost:turns:"
	prefixArchives       = "agentHost:archives:"
	prefixHeldTurn       = "agentHost:heldTurn:"

	daemonExecConfigPrefix    = "agentHostDaemon:execConfig:"
	daemonSubagentChildPrefix = "agentHostDaemon:subagentChild:"
	daemonDeletePendingPrefix = "agentHostDaemon:sessionDeletePending:"
	daemonCreateOwnerPrefix   = "agentHostDaemon:sessionCreateOwner:"

	maxMetaBytes = 262144
)

var (
	errFormat     = errors.New("unsupported Grok Build session format")
	sessionIDRE   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	hex64RE       = regexp.MustCompile(`^[0-9a-f]{64}$`)
	slugNonAlnum  = regexp.MustCompile(`[^a-zA-Z0-9]+`)
	listIndexFmt  = "%s%012d"
)

func validSessionID(s string) bool {
	return sessionIDRE.MatchString(s) && !strings.Contains(s, "..")
}

func daemonDir(h agent.Host, in agent.Install) string {
	return h.Path().Join(in.Root(rootGrok), "agent-host-daemon")
}

func sessionsDir(h agent.Host, in agent.Install) string {
	return h.Path().Join(daemonDir(h, in), "sessions")
}

func sessionDir(h agent.Host, in agent.Install, sid string) string {
	return h.Path().Join(sessionsDir(h, in), sid)
}

func sessionDBPath(h agent.Host, in agent.Install, sid string) string {
	return h.Path().Join(sessionDir(h, in, sid), "session.sqlite")
}

func sessionMetaPath(h agent.Host, in agent.Install, sid string) string {
	return h.Path().Join(sessionDir(h, in, sid), "meta.json")
}

func dataDBPath(h agent.Host, in agent.Install) string {
	return h.Path().Join(daemonDir(h, in), "data.sqlite")
}

func anchorOf(h agent.Host, in agent.Install, sid agent.SessionID) string {
	return h.Path().Join(append([]string{in.Root(rootGrok)}, strings.Split(agent.AnchorRel(id, sid), "/")...)...)
}

func childRel(root, child string) string {
	return strings.TrimSuffix(agent.AnchorRel(id, agent.SessionID(root)), ".jsonl") + ".children/" + child + ".jsonl"
}

func childAnchorOf(h agent.Host, in agent.Install, root, child string) string {
	return h.Path().Join(append([]string{in.Root(rootGrok)}, strings.Split(childRel(root, child), "/")...)...)
}

// projectDirSlug matches Grok Build daemon's project-dir.ts slugifyWorkspacePath.
func projectDirSlug(workspacePath string) string {
	slug := slugNonAlnum.ReplaceAllString(workspacePath, "-")
	slug = strings.Trim(slug, "-")
	if slug == "" {
		sum := sha256.Sum256([]byte(workspacePath))
		return hex.EncodeToString(sum[:])[:7]
	}
	const maxSlug = 255
	const hashLen = 16
	if len(slug) <= maxSlug {
		return slug
	}
	sum := sha256.Sum256([]byte(workspacePath))
	prefix := strings.TrimLeft(slug[:maxSlug-hashLen-1], "-")
	return prefix + "-" + hex.EncodeToString(sum[:])[:hashLen]
}

func sqlOf(h agent.Host) (agent.SQL, error) {
	sql, ok := agent.HostSQL(h)
	if !ok {
		return nil, fmt.Errorf("%w: this machine cannot read Grok Build SQLite databases", agent.ErrUnsupported)
	}
	return sql, nil
}

// sessionMeta is the meta.json sidecar alongside session.sqlite.
type sessionMeta struct {
	SchemaVersion       int      `json:"schemaVersion"`
	SessionID           string   `json:"sessionId"`
	Origin              string   `json:"origin"`
	CreatedAtMs         int64    `json:"createdAtMs"`
	UpdatedAtMs         int64    `json:"updatedAtMs,omitempty"`
	Title               string   `json:"title,omitempty"`
	IsArchived          bool     `json:"isArchived"`
	ArchivedAtMs        int64    `json:"archivedAtMs,omitempty"`
	PinnedAtMs          int64    `json:"pinnedAtMs,omitempty"`
	IsUnread            bool     `json:"isUnread,omitempty"`
	MarksAtMs           int64    `json:"marksAtMs,omitempty"`
	WorkspacePaths      []string `json:"workspacePaths,omitempty"`
	LatestRootBlobIDHex string   `json:"latestRootBlobIdHex"`
}

type listHeads struct {
	Turns    int `json:"turns"`
	Prompt   int `json:"prompt"`
	Archives int `json:"archives"`
}

type sessionManifest struct {
	ManifestVersion      int        `json:"manifestVersion"`
	SessionID            string     `json:"sessionId"`
	Origin               string     `json:"origin"`
	CreatedAtMs          int64      `json:"createdAtMs"`
	MigratedBlobCount    int        `json:"migratedBlobCount"`
	LatestRootBlobIDHex  string     `json:"latestRootBlobIdHex"`
	ListHeads            *listHeads `json:"listHeads,omitempty"`
	LatestStructureIDHex string     `json:"latestStructureIdHex,omitempty"`
	ConversionEpoch      int        `json:"conversionEpoch,omitempty"`
}

type listingProjection struct {
	Title        string `json:"title,omitempty"`
	UpdatedAtMs  int64  `json:"updatedAtMs,omitempty"`
	IsArchived   bool   `json:"isArchived,omitempty"`
	ArchivedAtMs int64  `json:"archivedAtMs,omitempty"`
	PinnedAtMs   int64  `json:"pinnedAtMs,omitempty"`
	IsUnread     bool   `json:"isUnread,omitempty"`
	MarksAtMs    int64  `json:"marksAtMs,omitempty"`
}

type execParent struct {
	ParentSessionID  string `json:"parentSessionId"`
	ParentToolCallID string `json:"parentToolCallId"`
	RootSessionID    string `json:"rootSessionId"`
}

type execSideChat struct {
	ParentSessionID string `json:"parentSessionId"`
	SeedTurnCount   int    `json:"seedTurnCount"`
	AnchorMessageID string `json:"anchorMessageId,omitempty"`
}

type execConfig struct {
	WorkspacePaths   []string      `json:"workspacePaths"`
	WorktreeMainPath string        `json:"worktreeMainPath,omitempty"`
	ProjectDir       string        `json:"projectDir,omitempty"`
	Parent           *execParent   `json:"parent,omitempty"`
	SideChat         *execSideChat `json:"sideChat,omitempty"`
}

type daemonIndex struct {
	configs       map[string]execConfig
	childByParent map[string][]string // parent -> ordered unique child IDs
	toolByChild   map[string]string   // child -> parent tool call ID
	forkParent    map[string]string   // fork child -> parent session ID
	subParent     map[string]string   // subagent child -> parent session ID
	rootOf        map[string]string   // child -> root session ID
	seedTurns     map[string]int      // fork child -> seed turn count
	deletePending map[string]bool
	createOwner   map[string]bool
	anchors       map[string]convHeader
}

func newDaemonIndex() daemonIndex {
	return daemonIndex{
		configs:       map[string]execConfig{},
		childByParent: map[string][]string{},
		toolByChild:   map[string]string{},
		forkParent:    map[string]string{},
		subParent:     map[string]string{},
		rootOf:        map[string]string{},
		seedTurns:     map[string]int{},
		deletePending: map[string]bool{},
		createOwner:   map[string]bool{},
		anchors:       map[string]convHeader{},
	}
}

func (idx *daemonIndex) addChild(parent, child, toolCallID, rootID string) {
	if parent == "" || child == "" || parent == child {
		return
	}
	idx.subParent[child] = parent
	if toolCallID != "" {
		idx.toolByChild[child] = toolCallID
	}
	if rootID != "" {
		idx.rootOf[child] = rootID
	}
	for _, existing := range idx.childByParent[parent] {
		if existing == child {
			return
		}
	}
	idx.childByParent[parent] = append(idx.childByParent[parent], child)
}

func readDaemonIndex(ctx context.Context, h agent.Host, in agent.Install) daemonIndex {
	idx := newDaemonIndex()
	if sql, ok := agent.HostSQL(h); ok {
		db := dataDBPath(h, in)
		// Query only the safe non-secret daemon metadata prefixes.
		rows, err := sql.Query(ctx, db,
			`SELECT key, value FROM ItemTable WHERE key LIKE ? OR key LIKE ? OR key LIKE ? OR key LIKE ?`,
			daemonExecConfigPrefix+"%",
			daemonSubagentChildPrefix+"%",
			daemonDeletePendingPrefix+"%",
			daemonCreateOwnerPrefix+"%",
		)
		if err == nil {
			for _, row := range rows.Rows {
				k := row.String("key")
				val := rowBytes(row["value"])
				switch {
				case strings.HasPrefix(k, daemonExecConfigPrefix):
					sid := strings.TrimPrefix(k, daemonExecConfigPrefix)
					var ec execConfig
					if json.Unmarshal(val, &ec) == nil {
						idx.configs[sid] = ec
						if ec.Parent != nil && ec.Parent.ParentSessionID != "" {
							idx.addChild(ec.Parent.ParentSessionID, sid, ec.Parent.ParentToolCallID, ec.Parent.RootSessionID)
						}
						if ec.SideChat != nil && ec.SideChat.ParentSessionID != "" {
							idx.forkParent[sid] = ec.SideChat.ParentSessionID
							if ec.SideChat.SeedTurnCount > 0 {
								idx.seedTurns[sid] = ec.SideChat.SeedTurnCount
							}
						}
					}
				case strings.HasPrefix(k, daemonSubagentChildPrefix):
					rest := strings.TrimPrefix(k, daemonSubagentChildPrefix)
					if i := strings.IndexByte(rest, ':'); i > 0 {
						parent := rest[:i]
						toolCallID := rest[i+1:]
						var child string
						if json.Unmarshal(val, &child) == nil && child != "" {
							idx.addChild(parent, child, toolCallID, "")
						}
					}
				case strings.HasPrefix(k, daemonDeletePendingPrefix):
					sid := strings.TrimPrefix(k, daemonDeletePendingPrefix)
					idx.deletePending[sid] = true
				case strings.HasPrefix(k, daemonCreateOwnerPrefix):
					rest := strings.TrimPrefix(k, daemonCreateOwnerPrefix)
					if i := strings.IndexByte(rest, ':'); i > 0 {
						idx.createOwner[rest[:i]] = true
					} else if rest != "" {
						idx.createOwner[rest] = true
					}
				}
			}
		}
	}
	// Merge hopsesh-authored anchor headers (used for trees/forks written by hopsesh
	// without mutating the running daemon's data.sqlite), including *.children/*.jsonl.
	mergeAnchor := func(p string) {
		hdr, ok := readConvHeader(h, p)
		if !ok || hdr.ID == "" {
			return
		}
		idx.anchors[hdr.ID] = hdr
		if hdr.Parent != "" {
			idx.addChild(hdr.Parent, hdr.ID, hdr.ParentToolCallID, hdr.Root)
		}
		if hdr.ForkParent != "" {
			idx.forkParent[hdr.ID] = hdr.ForkParent
			if hdr.SeedTurnCount > 0 {
				idx.seedTurns[hdr.ID] = hdr.SeedTurnCount
			}
		}
		if _, has := idx.configs[hdr.ID]; !has && len(hdr.WorkspacePaths) > 0 {
			idx.configs[hdr.ID] = execConfig{WorkspacePaths: hdr.WorkspacePaths}
		}
	}
	anchorDir := h.Path().Join(in.Root(rootGrok), "hopsesh", string(id), "sessions")
	if entries, err := h.FS().ReadDir(anchorDir); err == nil {
		for _, e := range entries {
			if e.IsDir() && strings.HasSuffix(e.Name(), ".children") {
				cdir := h.Path().Join(anchorDir, e.Name())
				if children, cerr := h.FS().ReadDir(cdir); cerr == nil {
					for _, ce := range children {
						if ce.IsDir() || !strings.HasSuffix(ce.Name(), ".jsonl") {
							continue
						}
						mergeAnchor(h.Path().Join(cdir, ce.Name()))
					}
				}
				continue
			}
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			mergeAnchor(h.Path().Join(anchorDir, e.Name()))
		}
	}
	for parent := range idx.childByParent {
		sort.Strings(idx.childByParent[parent])
	}
	return idx
}

func rowBytes(v any) []byte {
	switch x := v.(type) {
	case []byte:
		return x
	case string:
		return []byte(x)
	default:
		return nil
	}
}

func readMeta(h agent.Host, in agent.Install, sid string) (sessionMeta, fs.FileInfo, error) {
	p := sessionMetaPath(h, in, sid)
	fi, err := h.FS().Stat(p)
	if err != nil {
		return sessionMeta{}, nil, err
	}
	if fi.Size() > maxMetaBytes {
		return sessionMeta{}, fi, fmt.Errorf("%w: meta.json too large (%d bytes)", errFormat, fi.Size())
	}
	b, err := h.FS().ReadFile(p, maxMetaBytes)
	if err != nil {
		return sessionMeta{}, fi, err
	}
	var m sessionMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return sessionMeta{}, fi, fmt.Errorf("%w: invalid meta.json: %v", errFormat, err)
	}
	return m, fi, nil
}

// sessionSnapshot holds all ItemTable + cursorDiskKV rows loaded from a session DB
// or a hopsesh convfile.
type sessionSnapshot struct {
	Items map[string][]byte
	KV    map[string][]byte
	Meta  sessionMeta
	HasDB bool
}

func readSessionSnapshot(ctx context.Context, h agent.Host, in agent.Install, sid string) (sessionSnapshot, error) {
	sql, err := sqlOf(h)
	if err != nil {
		return sessionSnapshot{}, err
	}
	db := sessionDBPath(h, in, sid)
	stmts := []agent.Statement{
		{Query: `SELECT key, value FROM ItemTable`},
		{Query: `SELECT key, value FROM cursorDiskKV`},
	}
	res, err := sql.Batch(ctx, db, stmts)
	if err != nil {
		if errors.Is(err, agent.ErrNotInstalled) {
			return sessionSnapshot{}, fmt.Errorf("%w: Grok Build session %s not found", agent.ErrNotFound, sid)
		}
		return sessionSnapshot{}, err
	}
	snap := sessionSnapshot{
		Items: make(map[string][]byte, len(res[0].Rows)),
		KV:    make(map[string][]byte, len(res[1].Rows)),
		HasDB: true,
	}
	for _, r := range res[0].Rows {
		snap.Items[r.String("key")] = rowBytes(r["value"])
	}
	for _, r := range res[1].Rows {
		snap.KV[r.String("key")] = rowBytes(r["value"])
	}
	if m, _, merr := readMeta(h, in, sid); merr == nil {
		snap.Meta = m
	}
	return snap, nil
}

func readSessionMetaFromDB(ctx context.Context, h agent.Host, in agent.Install, sid string) (sessionManifest, listingProjection, bool, error) {
	sql, err := sqlOf(h)
	if err != nil {
		return sessionManifest{}, listingProjection{}, false, err
	}
	db := sessionDBPath(h, in, sid)
	rows, err := sql.Query(ctx, db,
		`SELECT key, value FROM ItemTable WHERE key IN (?, ?) OR key LIKE ?`,
		keyManifest, keyListingProjection, prefixHeldTurn+"%",
	)
	if err != nil {
		if errors.Is(err, agent.ErrNotInstalled) {
			return sessionManifest{}, listingProjection{}, false, agent.ErrNotFound
		}
		return sessionManifest{}, listingProjection{}, false, err
	}
	var man sessionManifest
	var proj listingProjection
	var held bool
	for _, r := range rows.Rows {
		k := r.String("key")
		v := rowBytes(r["value"])
		switch {
		case k == keyManifest:
			if err := json.Unmarshal(v, &man); err != nil {
				return man, proj, held, fmt.Errorf("%w: invalid manifest: %v", errFormat, err)
			}
		case k == keyListingProjection:
			_ = json.Unmarshal(v, &proj)
		case strings.HasPrefix(k, prefixHeldTurn):
			held = true
		}
	}
	return man, proj, held, nil
}

func (s sessionSnapshot) manifest() (sessionManifest, error) {
	raw, ok := s.Items[keyManifest]
	if !ok {
		return sessionManifest{}, fmt.Errorf("%w: missing %s", errFormat, keyManifest)
	}
	var m sessionManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return sessionManifest{}, fmt.Errorf("%w: invalid manifest: %v", errFormat, err)
	}
	if m.ManifestVersion != 1 && m.ManifestVersion != 2 {
		return sessionManifest{}, fmt.Errorf("%w: unsupported manifestVersion %d", errFormat, m.ManifestVersion)
	}
	return m, nil
}

func (s sessionSnapshot) projection() listingProjection {
	var p listingProjection
	if raw, ok := s.Items[keyListingProjection]; ok {
		_ = json.Unmarshal(raw, &p)
	}
	return p
}

func (s sessionSnapshot) heldTurn() bool {
	for k := range s.Items {
		if strings.HasPrefix(k, prefixHeldTurn) {
			return true
		}
	}
	return false
}

// promptBlobIDs returns the ordered prompt message blob IDs (hex) for both v2 (linear)
// and v1 (structure) manifests.
func (s sessionSnapshot) promptBlobIDs(man sessionManifest) ([]string, []string, error) {
	rootBytes, ok := s.KV[prefixBlob+man.LatestRootBlobIDHex]
	if !ok {
		return nil, nil, fmt.Errorf("%w: missing root blob %s", errFormat, man.LatestRootBlobIDHex)
	}
	if man.ManifestVersion == 1 {
		st, err := decodeStateStructure(rootBytes)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: invalid v1 root structure: %v", errFormat, err)
		}
		var prompts, turns []string
		for _, idb := range st.PromptBlobs {
			prompts = append(prompts, hex.EncodeToString(idb))
		}
		for _, idb := range st.Turns {
			turns = append(turns, hex.EncodeToString(idb))
		}
		return prompts, turns, nil
	}
	hdrBytes, _, err := splitRootBlob(rootBytes)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", errFormat, err)
	}
	var rh rootHeader
	if err := json.Unmarshal(hdrBytes, &rh); err != nil {
		return nil, nil, fmt.Errorf("%w: invalid root header JSON: %v", errFormat, err)
	}
	prompts := make([]string, 0, len(rh.PromptPrefix)+(rh.Body[1]-rh.Body[0]))
	prompts = append(prompts, rh.PromptPrefix...)
	for i := rh.Body[0]; i < rh.Body[1]; i++ {
		if idb, ok := s.KV[fmt.Sprintf(listIndexFmt, prefixPrompt, i)]; ok && len(idb) == 32 {
			prompts = append(prompts, hex.EncodeToString(idb))
		}
	}
	turns := make([]string, 0, rh.Turns[1]-rh.Turns[0])
	for i := rh.Turns[0]; i < rh.Turns[1]; i++ {
		if idb, ok := s.KV[fmt.Sprintf(listIndexFmt, prefixTurns, i)]; ok && len(idb) == 32 {
			turns = append(turns, hex.EncodeToString(idb))
		}
	}
	return prompts, turns, nil
}

// SessionStamp returns a deterministic fingerprint of the session's SQLite state.
// meta.json is intentionally excluded because journal Undo removes journaled
// filesystem writes before calling Sessions.Delete.
func (m *Module) SessionStamp(ctx context.Context, h agent.Host, in agent.Install, sid agent.SessionID) (agent.SessionStamp, error) {
	if !validSessionID(string(sid)) {
		return "", agent.ErrNotFound
	}
	man, proj, _, err := readSessionMetaFromDB(ctx, h, in, string(sid))
	if err != nil {
		return "", err
	}
	sum := sha256.New()
	mb, _ := json.Marshal(man)
	_, _ = sum.Write(mb)
	_, _ = sum.Write([]byte{0})
	pb, _ := json.Marshal(proj)
	_, _ = sum.Write(pb)
	return agent.SessionStamp("v1:" + hex.EncodeToString(sum.Sum(nil))), nil
}

func listSessionIDs(h agent.Host, in agent.Install) ([]string, error) {
	entries, err := h.FS().ReadDir(sessionsDir(h, in))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		if !e.IsDir() || !validSessionID(e.Name()) {
			continue
		}
		ids = append(ids, e.Name())
	}
	sort.Strings(ids)
	return ids, nil
}

func countDescendants(parentID string, childByParent map[string][]string) int {
	seen := map[string]bool{parentID: true}
	var walk func(string) int
	walk = func(cur string) int {
		n := 0
		for _, c := range childByParent[cur] {
			if seen[c] {
				continue
			}
			seen[c] = true
			n += 1 + walk(c)
		}
		return n
	}
	return walk(parentID)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func sha256Raw(b []byte) []byte {
	sum := sha256.Sum256(b)
	return sum[:]
}

func fileSig(fi fs.FileInfo) string {
	if fi == nil {
		return "none"
	}
	return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
}
