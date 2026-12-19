package grok

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// Profile describes Grok Build's writer capabilities: new sessions only (existing
// daemon sessions are never mutated), tool history rendered as text inside replies.
func (*Module) Profile(agent.Install) ir.Profile {
	return ir.Profile{
		Window:         defaultWindow,
		NativeReplay:   false,
		PortableAppend: false,
	}
}

// NewSessionID returns a lowercase UUID v4 for a new Grok Build session.
func (*Module) NewSessionID(_ agent.Install, _ time.Time) agent.SessionID {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return agent.SessionID(fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]))
}

func writtenID(req ir.WriteRequest) agent.SessionID {
	if req.SessionID != "" && validSessionID(req.SessionID) {
		return agent.SessionID(req.SessionID)
	}
	if req.OperationID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("hopsesh:grok:" + req.OperationID))
	sum[6] = (sum[6] & 0x0f) | 0x40
	sum[8] = (sum[8] & 0x3f) | 0x80
	return agent.SessionID(fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", sum[0:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16]))
}

// Write materializes req into a brand-new Grok Build session.sqlite + meta.json
// (with a hopsesh convfile anchor).
func (m *Module) Write(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	if req.Mode != ir.WriteNew {
		return ir.WriteResult{}, fmt.Errorf("%w: hopsesh does not append to an existing Grok Build session; continue in a new one", agent.ErrUnsupported)
	}
	if strings.TrimSpace(req.Header.CWD) == "" {
		return ir.WriteResult{}, errors.New("a Grok Build session needs a workspace folder")
	}
	cap, err := m.ContextCapacity(ctx, h, in, nil)
	if err != nil {
		return ir.WriteResult{}, err
	}
	if err := cap.Check(req.Items); err != nil {
		return ir.WriteResult{}, err
	}
	sid := writtenID(req)
	if sid == "" {
		sid = m.NewSessionID(in, time.Now())
	}
	cf, err := renderConvFile(req, sid, "", "", "", "", 0, time.Now())
	if err != nil {
		return ir.WriteResult{}, err
	}
	return m.placeAndInstallConvFile(ctx, h, in, cf)
}

// RecoverWrite completes or verifies an interrupted Write without duplicating turns.
func (m *Module) RecoverWrite(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	if req.Mode != ir.WriteNew {
		return ir.WriteResult{}, fmt.Errorf("%w: hopsesh does not append to an existing Grok Build session", agent.ErrUnsupported)
	}
	sid := writtenID(req)
	if sid == "" {
		return ir.WriteResult{}, fmt.Errorf("%w: interrupted write named no session or operation", agent.ErrNotFound)
	}
	anchor := anchorOf(h, in, sid)
	placed, err := readConvFile(h, anchor)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		cf, rerr := renderConvFile(req, sid, "", "", "", "", 0, time.Now())
		if rerr != nil {
			return ir.WriteResult{}, rerr
		}
		return m.placeAndInstallConvFile(ctx, h, in, cf)
	case err != nil:
		return ir.WriteResult{}, err
	}
	base := time.Now()
	if placed.Header.Meta.CreatedAtMs > 0 {
		base = time.UnixMilli(placed.Header.Meta.CreatedAtMs).UTC()
	}
	want, err := renderConvFile(req, sid, placed.Header.Root, placed.Header.Parent, placed.Header.ParentToolCallID, placed.Header.ForkParent, placed.Header.SeedTurnCount, base)
	if err != nil {
		return ir.WriteResult{}, err
	}
	gotBytes, _ := agent.ReadNative(ctx, h.FS(), anchor)
	wantBytes, err := want.encode()
	if err != nil {
		return ir.WriteResult{}, err
	}
	if !bytes.Equal(gotBytes, wantBytes) {
		return ir.WriteResult{}, fmt.Errorf("%w: %s differs from the interrupted write", agent.ErrDiverged, anchor)
	}
	return m.installConvFileAndResult(ctx, h, in, placed)
}

func (m *Module) placeAndInstallConvFile(ctx context.Context, h agent.Host, in agent.Install, cf convFile) (ir.WriteResult, error) {
	data, err := cf.encode()
	if err != nil {
		return ir.WriteResult{}, err
	}
	anchor := anchorOf(h, in, agent.SessionID(cf.Header.ID))
	if cf.Header.Root != "" && cf.Header.Root != cf.Header.ID {
		anchor = childAnchorOf(h, in, cf.Header.Root, cf.Header.ID)
	}
	if err := h.FS().WriteFile(anchor, data, 0o600); err != nil {
		return ir.WriteResult{}, err
	}
	return m.installConvFileAndResult(ctx, h, in, cf)
}

func (m *Module) installConvFileAndResult(ctx context.Context, h agent.Host, in agent.Install, cf convFile) (ir.WriteResult, error) {
	sid := agent.SessionID(cf.Header.ID)
	if err := m.installOneSession(ctx, h, in, cf); err != nil {
		return ir.WriteResult{}, err
	}
	anchor := anchorOf(h, in, sid)
	if cf.Header.Root != "" && cf.Header.Root != cf.Header.ID {
		anchor = childAnchorOf(h, in, cf.Header.Root, cf.Header.ID)
	}
	res := ir.WriteResult{
		SessionID: string(sid),
		Path:      anchor,
		Cursor: ir.Cursor{
			Offset: int64(cf.MessageCount()),
		},
	}
	if st, serr := m.SessionStamp(ctx, h, in, sid); serr == nil {
		res.Stamp = string(st)
	}
	return res, nil
}

func renderConvFile(req ir.WriteRequest, sid agent.SessionID, rootID, parentID, parentToolCallID, forkParent string, seedTurns int, base time.Time) (convFile, error) {
	items := map[string][]byte{}
	kv := map[string][]byte{}
	putBlob := func(b []byte) (string, []byte) {
		raw := sha256Raw(b)
		hx := hex.EncodeToString(raw)
		kv[prefixBlob+hx] = b
		return hx, raw
	}

	createdMs := base.UTC().UnixMilli()
	updatedMs := createdMs
	var promptHexes [][]byte
	var turnHexes [][]byte
	var curUserID []byte
	var curStepIDs [][]byte
	flushTurn := func() {
		if len(curUserID) == 0 && len(curStepIDs) == 0 {
			return
		}
		tb := encodeAgentTurn(curUserID, curStepIDs)
		_, raw := putBlob(tb)
		turnHexes = append(turnHexes, raw)
		curUserID = nil
		curStepIDs = nil
	}

	for i, it := range req.Items {
		text := strings.TrimSpace(it.Text)
		if text == "" {
			continue
		}
		ts := createdMs + int64(i)
		if !it.Time.IsZero() {
			ts = it.Time.UTC().UnixMilli()
		}
		if ts > updatedMs {
			updatedMs = ts
		}
		if it.Role == ir.RoleUser {
			flushTurn()
			pm, _ := json.Marshal(map[string]any{
				"role":    "user",
				"content": []map[string]any{{"type": "text", "text": text}},
			})
			_, raw := putBlob(pm)
			promptHexes = append(promptHexes, raw)
			msgID := fmt.Sprintf("hopsesh-%s-%d", sid, i)
			um := encodeUserMessage(protoUserMessage{
				Text:        text,
				MessageID:   msgID,
				Mode:        1,
				CreatedAtMs: uint64(ts),
				StartedAtMs: uint64(ts),
			})
			_, uRaw := putBlob(um)
			curUserID = uRaw
		} else {
			pm, _ := json.Marshal(map[string]any{
				"role":    "assistant",
				"content": []map[string]any{{"type": "text", "text": text}},
			})
			_, raw := putBlob(pm)
			promptHexes = append(promptHexes, raw)
			step := encodeAssistantStep(protoAssistantMsg{
				Text:        text,
				StartedAtMs: uint64(ts),
				EndedAtMs:   uint64(ts),
			})
			_, sRaw := putBlob(step)
			curStepIDs = append(curStepIDs, sRaw)
		}
	}
	flushTurn()

	for i, raw := range promptHexes {
		kv[fmt.Sprintf(listIndexFmt, prefixPrompt, i)] = raw
	}
	for i, raw := range turnHexes {
		kv[fmt.Sprintf(listIndexFmt, prefixTurns, i)] = raw
	}
	rh := rootHeader{
		Version:      1,
		PromptPrefix: []string{},
		SummarySlot:  []string{},
		Body:         [2]int{0, len(promptHexes)},
		Turns:        [2]int{0, len(turnHexes)},
		Archives:     [2]int{0, 0},
	}
	if len(turnHexes) > 0 {
		rh.LastTurn = hex.EncodeToString(turnHexes[len(turnHexes)-1])
	}
	rhBytes, err := json.Marshal(rh)
	if err != nil {
		return convFile{}, err
	}
	rootBlob := joinRootBlob(rhBytes, nil)
	rootHex, _ := putBlob(rootBlob)

	title := strings.TrimSpace(req.Header.Title)
	if title == "" {
		title = "Continued conversation"
	}
	man := sessionManifest{
		ManifestVersion:     2,
		SessionID:           string(sid),
		Origin:              defaultOrigin,
		CreatedAtMs:         createdMs,
		MigratedBlobCount:   0,
		LatestRootBlobIDHex: rootHex,
		ListHeads: &listHeads{
			Turns:    len(turnHexes),
			Prompt:   len(promptHexes),
			Archives: 0,
		},
	}
	manBytes, _ := json.Marshal(man)
	items[keyManifest] = manBytes
	proj := listingProjection{
		Title:       title,
		UpdatedAtMs: updatedMs,
	}
	projBytes, _ := json.Marshal(proj)
	items[keyListingProjection] = projBytes
	ws := []string{req.Header.CWD}
	meta := sessionMeta{
		SchemaVersion:       1,
		SessionID:           string(sid),
		Origin:              defaultOrigin,
		CreatedAtMs:         createdMs,
		UpdatedAtMs:         updatedMs,
		Title:               title,
		IsArchived:          false,
		WorkspacePaths:      ws,
		LatestRootBlobIDHex: rootHex,
	}
	return convFile{
		Header: convHeader{
			ID:               string(sid),
			Root:             rootID,
			Parent:           parentID,
			ParentToolCallID: parentToolCallID,
			ForkParent:       forkParent,
			SeedTurnCount:    seedTurns,
			WorkspacePaths:   ws,
			Meta:             meta,
		},
		Items: items,
		KV:    kv,
	}, nil
}

func writeSnapshotDB(ctx context.Context, mk agent.SQLMaker, db string, items, kv map[string][]byte) error {
	itemKeys := sortedKeys(items)
	itemRows := make([][]any, 0, len(itemKeys))
	for _, k := range itemKeys {
		itemRows = append(itemRows, []any{k, items[k]})
	}
	kvKeys := sortedKeys(kv)
	kvRows := make([][]any, 0, len(kvKeys))
	for _, k := range kvKeys {
		kvRows = append(kvRows, []any{k, kv[k]})
	}
	tables := []agent.SQLTable{
		{Name: "ItemTable", Columns: []string{"key", "value"}, Rows: itemRows},
		{Name: "cursorDiskKV", Columns: []string{"key", "value"}, Rows: kvRows},
	}
	return mk.MakeDB(ctx, db, sessionSchema, tables, 0o600)
}

func writeMetaFile(h agent.Host, in agent.Install, sid string, meta sessionMeta) error {
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return h.FS().WriteFile(sessionMetaPath(h, in, sid), b, 0o600)
}

func sortedKeys(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}
