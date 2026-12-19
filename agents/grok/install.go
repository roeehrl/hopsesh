package grok

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// InstallsViaVendor marks AfterInstall as the step that actually materializes
// session.sqlite + meta.json from hopsesh's staged convfile anchors.
func (*Module) InstallsViaVendor() bool { return true }

func (m *Module) recordRemap(root agent.SessionID, oldID, newID string) {
	if root == "" || oldID == "" || newID == "" || oldID == newID {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.familyRemaps == nil {
		m.familyRemaps = map[agent.SessionID]map[string]string{}
	}
	if m.familyRemaps[root] == nil {
		m.familyRemaps[root] = map[string]string{}
	}
	m.familyRemaps[root][oldID] = newID
}

func (m *Module) lookupRemap(root agent.SessionID) map[string]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := m.familyRemaps[root]
	if len(src) == 0 {
		return nil
	}
	cp := make(map[string]string, len(src))
	for k, v := range src {
		cp[k] = v
	}
	return cp
}

// RewriteFile rewrites paths, session IDs (for keep-both/fork copies), and secrets,
// re-hashing every modified content-addressed blob bottom-up so Grok Build's strict
// manifest/root/SHA-256 invariants always hold.
func (m *Module) RewriteFile(_ context.Context, _ agent.Host, _ agent.Install, f agent.PlacedFile, data []byte, p agent.Placement, rw agent.TextRewriter) ([]byte, error) {
	if f.From.Virtual && strings.HasSuffix(f.ToRel, ".jsonl") {
		cf, err := parseConvFile(f.From.Rel, data)
		if err != nil {
			return nil, err
		}
		oldID := cf.Header.ID
		newID := string(p.Key.Session)
		isChild := strings.Contains(f.ToRel, ".children/")
		if isChild {
			newID = strings.TrimSuffix(path.Base(f.ToRel), ".jsonl")
			cf.Header.Root = string(p.Key.Session)
		}
		if oldID != newID {
			m.recordRemap(p.Key.Session, oldID, newID)
			for _, cid := range cf.Header.Children {
				m.recordRemap(p.Key.Session, cid, remapChildID(string(p.Key.Session), cid))
			}
		}
		remaps := m.lookupRemap(p.Key.Session)
		rewriteStr := func(s string) string {
			s = rw.Text(s, p.Mappings)
			s = applyIDRemap(s, remaps)
			return rw.Secrets(s)
		}
		if err := rewriteConvFile(&cf, newID, p, remaps, rw, rewriteStr); err != nil {
			return nil, fmt.Errorf("%s: %w", f.From.Rel, err)
		}
		return cf.encode()
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		if rw.HasSecrets(data) && rw.Secrets(string(data)) != string(data) {
			return nil, fmt.Errorf("%s holds a likely secret hopsesh cannot redact (not text)", f.From.Rel)
		}
		return data, nil
	}
	remaps := m.lookupRemap(p.Key.Session)
	s := string(data)
	if strings.HasSuffix(f.ToRel, ".jsonl") {
		out, err := rw.JSON(s, p.Mappings)
		if err != nil {
			return nil, err
		}
		return []byte(rw.Secrets(applyIDRemap(out, remaps))), nil
	}
	return []byte(rw.Secrets(applyIDRemap(rw.Text(s, p.Mappings), remaps))), nil
}

func applyIDRemap(s string, remaps map[string]string) string {
	for oldID, newID := range remaps {
		if oldID != "" && newID != "" && oldID != newID {
			s = strings.ReplaceAll(s, oldID, newID)
		}
	}
	return s
}

// rewriteConvFile rewrites paths, IDs, and secrets inside ItemTable + cursorDiskKV and
// recomputes every affected SHA-256 content address bottom-up.
func rewriteConvFile(cf *convFile, newID string, p agent.Placement, remaps map[string]string, rw agent.TextRewriter, rewriteStr func(string) string) error {
	cf.Header.ID = newID
	if cf.Header.Parent != "" {
		if repl, ok := remaps[cf.Header.Parent]; ok {
			cf.Header.Parent = repl
		}
	}
	if cf.Header.ForkParent != "" {
		if repl, ok := remaps[cf.Header.ForkParent]; ok {
			cf.Header.ForkParent = repl
		}
	}
	for i, c := range cf.Header.Children {
		if repl, ok := remaps[c]; ok {
			cf.Header.Children[i] = repl
		}
	}
	// Rewrite workspace paths in header and meta.
	if p.CWD != "" {
		cf.Header.WorkspacePaths = []string{p.CWD}
		cf.Header.Meta.WorkspacePaths = []string{p.CWD}
	} else {
		for i, w := range cf.Header.WorkspacePaths {
			cf.Header.WorkspacePaths[i] = rw.Text(w, p.Mappings)
		}
		for i, w := range cf.Header.Meta.WorkspacePaths {
			cf.Header.Meta.WorkspacePaths[i] = rw.Text(w, p.Mappings)
		}
	}
	if p.Title != "" && cf.Header.Root == "" {
		cf.Header.Meta.Title = p.Title
	} else if cf.Header.Meta.Title != "" {
		cf.Header.Meta.Title = rewriteStr(cf.Header.Meta.Title)
	}

	man, err := cf.toSnapshot().manifest()
	if err != nil {
		return err
	}
	oldRootHex := man.LatestRootBlobIDHex
	blobRemap := map[string][]byte{} // old hex -> new raw 32B ID
	newBlobs := map[string][]byte{}

	// Helper to replace a blob while tracking old->new SHA-256 mapping.
	updateBlob := func(oldHex string, updated []byte) (string, []byte) {
		newRaw := sha256Raw(updated)
		newHex := hex.EncodeToString(newRaw)
		newBlobs[prefixBlob+newHex] = updated
		blobRemap[oldHex] = newRaw
		return newHex, newRaw
	}

	// Classify blobs by structure references instead of heuristic wire decoding
	// (ConversationStep and ConversationTurnStructure share wire tags 1 and 2).
	turnSet := make(map[string]bool)
	userMsgSet := make(map[string]bool)
	stepSet := make(map[string]bool)
	if _, turnIDs, terr := cf.toSnapshot().promptBlobIDs(man); terr == nil {
		for _, tid := range turnIDs {
			turnSet[tid] = true
		}
	}
	for k, v := range cf.KV {
		if strings.HasPrefix(k, prefixTurns) && len(v) == 32 {
			turnSet[hex.EncodeToString(v)] = true
		}
	}
	for tid := range turnSet {
		raw, ok := cf.KV[prefixBlob+tid]
		if !ok {
			continue
		}
		pt, derr := decodeTurn(raw)
		if derr != nil || pt.Agent == nil {
			continue
		}
		if len(pt.Agent.UserMessage) == 32 {
			userMsgSet[hex.EncodeToString(pt.Agent.UserMessage)] = true
		}
		for _, sraw := range pt.Agent.Steps {
			if len(sraw) == 32 {
				stepSet[hex.EncodeToString(sraw)] = true
			}
		}
	}

	// Pass 1: Prompt JSON blobs and leaf protobuf blobs (UserMessage, ConversationStep).
	for k, v := range cf.KV {
		if !strings.HasPrefix(k, prefixBlob) {
			continue
		}
		hx := strings.TrimPrefix(k, prefixBlob)
		if hx == oldRootHex || turnSet[hx] {
			continue
		}
		switch {
		case len(v) > 0 && v[0] == '{':
			// Prompt JSON message blob.
			out, err := rw.JSON(string(v), p.Mappings)
			if err != nil {
				out = rw.Text(string(v), p.Mappings)
			}
			out = rw.Secrets(applyIDRemap(out, remaps))
			updateBlob(hx, []byte(out))
		case stepSet[hx]:
			if rv, changed, rerr := rewriteStepBlob(v, rewriteStr); rerr == nil && changed {
				updateBlob(hx, rv)
			} else {
				updateBlob(hx, v)
			}
		case userMsgSet[hx]:
			if rv, changed, rerr := rewriteUserMessageBlob(v, rewriteStr, blobRemap); rerr == nil && changed {
				updateBlob(hx, rv)
			} else {
				updateBlob(hx, v)
			}
		default:
			updateBlob(hx, v)
		}
	}

	// Pass 2: Turn blobs (remapping 32-byte UserMessage / Step blob pointers).
	for tid := range turnSet {
		v, ok := cf.KV[prefixBlob+tid]
		if !ok || tid == oldRootHex {
			continue
		}
		if rv, _, rerr := rewriteTurnBlob(v, blobRemap); rerr == nil {
			updateBlob(tid, rv)
		} else {
			updateBlob(tid, v)
		}
	}

	// Pass 3: List pointers (agentHost:prompt:*, agentHost:turns:*, agentHost:archives:*).
	newKV := make(map[string][]byte, len(newBlobs)+16)
	for k, v := range newBlobs {
		newKV[k] = v
	}
	for k, v := range cf.KV {
		if strings.HasPrefix(k, prefixBlob) {
			continue
		}
		if len(v) == 32 && (strings.HasPrefix(k, prefixPrompt) || strings.HasPrefix(k, prefixTurns) || strings.HasPrefix(k, prefixArchives)) {
			if repl, ok := blobRemap[hex.EncodeToString(v)]; ok {
				newKV[k] = repl
				continue
			}
		}
		newKV[k] = v
	}

	// Pass 4: Root blob (v2 linear or v1 structure).
	oldRoot := cf.KV[prefixBlob+oldRootHex]
	newRootHex := oldRootHex
	if len(oldRoot) > 0 {
		if man.ManifestVersion == 2 {
			hdrBytes, scalars, serr := splitRootBlob(oldRoot)
			if serr != nil {
				return serr
			}
			var rh rootHeader
			if err := json.Unmarshal(hdrBytes, &rh); err != nil {
				return err
			}
			for i, hx := range rh.PromptPrefix {
				if repl, ok := blobRemap[hx]; ok {
					rh.PromptPrefix[i] = hex.EncodeToString(repl)
				}
			}
			for i, hx := range rh.SummarySlot {
				if repl, ok := blobRemap[hx]; ok {
					rh.SummarySlot[i] = hex.EncodeToString(repl)
				}
			}
			if rh.LastTurn != "" {
				if repl, ok := blobRemap[rh.LastTurn]; ok {
					rh.LastTurn = hex.EncodeToString(repl)
				}
			}
			updatedHdr, err := json.Marshal(rh)
			if err != nil {
				return err
			}
			updatedRoot := joinRootBlob(updatedHdr, scalars)
			newRootHex = sha256Hex(updatedRoot)
			newKV[prefixBlob+newRootHex] = updatedRoot
		} else {
			newRootHex = sha256Hex(oldRoot)
			newKV[prefixBlob+newRootHex] = oldRoot
		}
	}
	cf.KV = newKV

	// Update manifest & listingProjection.
	man.SessionID = newID
	man.LatestRootBlobIDHex = newRootHex
	manBytes, err := json.Marshal(man)
	if err != nil {
		return err
	}
	cf.Items[keyManifest] = manBytes

	proj := cf.toSnapshot().projection()
	if p.Title != "" && cf.Header.Root == "" {
		proj.Title = p.Title
	} else if proj.Title != "" {
		proj.Title = rewriteStr(proj.Title)
	}
	projBytes, err := json.Marshal(proj)
	if err != nil {
		return err
	}
	cf.Items[keyListingProjection] = projBytes
	cf.Header.Meta.SessionID = newID
	cf.Header.Meta.LatestRootBlobIDHex = newRootHex
	cf.Header.Meta.Title = proj.Title
	cf.Header.Meta.UpdatedAtMs = proj.UpdatedAtMs
	cf.Header.Meta.IsArchived = proj.IsArchived
	return nil
}

func rewriteUserMessageBlob(b []byte, fn func(string) string, blobRemap map[string][]byte) ([]byte, bool, error) {
	return rewriteTextBlobFields(b, map[protowire.Number]bool{1: true, 2: true}, fn, blobRemap)
}

// AfterInstall creates session.sqlite and meta.json for the root session and any child
// subagents placed beside its anchor. It is idempotent for journal recovery.
func (m *Module) AfterInstall(ctx context.Context, h agent.Host, in agent.Install, key agent.SessionKey, _ agent.Placement) error {
	anchor := anchorOf(h, in, key.Session)
	rootCF, err := readConvFile(h, anchor)
	if err != nil {
		return err
	}
	// Install children first so references are present when root meta.json appears.
	childrenDir := strings.TrimSuffix(anchor, ".jsonl") + ".children"
	if entries, rerr := h.FS().ReadDir(childrenDir); rerr == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".jsonl") {
				continue
			}
			ccf, cerr := readConvFile(h, h.Path().Join(childrenDir, e.Name()))
			if cerr != nil {
				return cerr
			}
			if err := m.installOneSession(ctx, h, in, ccf); err != nil {
				return err
			}
		}
	}
	return m.installOneSession(ctx, h, in, rootCF)
}

func (m *Module) installOneSession(ctx context.Context, h agent.Host, in agent.Install, cf convFile) error {
	sid := cf.Header.ID
	if !validSessionID(sid) {
		return fmt.Errorf("invalid Grok Build session id %q", sid)
	}
	if err := ensureValidMeta(&cf, sid); err != nil {
		return err
	}
	sql, err := sqlOf(h)
	if err != nil {
		return err
	}
	mk, ok := sql.(agent.SQLMaker)
	if !ok {
		return fmt.Errorf("%w: hopsesh installs Grok Build sessions only on this machine", agent.ErrUnsupported)
	}
	live, err := m.Live(ctx, h, in, []agent.SessionID{agent.SessionID(sid)})
	if err == nil && live[agent.SessionID(sid)].State == agent.Live {
		return fmt.Errorf("%w: Grok Build session %s is currently open", agent.ErrDiverged, sid)
	}
	db := sessionDBPath(h, in, sid)
	if err := writeSnapshotDB(ctx, mk, db, cf.Items, cf.KV); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return writeMetaFile(h, in, sid, cf.Header.Meta)
}
