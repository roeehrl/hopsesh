package grok

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// convFile is hopsesh's portable JSONL container for a Grok Build session
// (session.sqlite + meta.json + graph lineage header). It mirrors the
// antigravity convfile pattern so moves, backups, and staged copies are pure files.
const convFormat = "hopsesh.grok.conversation/1"

type convHeader struct {
	Format           string      `json:"format"`
	ID               string      `json:"id"`
	Root             string      `json:"root,omitempty"`
	Parent           string      `json:"parent,omitempty"`
	ParentToolCallID string      `json:"parentToolCallId,omitempty"`
	ForkParent       string      `json:"forkParent,omitempty"`
	SeedTurnCount    int         `json:"seedTurnCount,omitempty"`
	Children         []string    `json:"children,omitempty"`
	WorkspacePaths   []string    `json:"workspacePaths,omitempty"`
	Meta             sessionMeta `json:"meta"`
}

type convRow struct {
	Table string `json:"table"` // "ItemTable" or "cursorDiskKV"
	Key   string `json:"key"`
	Val   string `json:"val"` // base64 raw bytes
}

type convFile struct {
	Header convHeader
	Items  map[string][]byte
	KV     map[string][]byte
}

func (c convFile) toSnapshot() sessionSnapshot {
	return sessionSnapshot{
		Items: c.Items,
		KV:    c.KV,
		Meta:  c.Header.Meta,
	}
}

func (c convFile) MessageCount() int {
	man, err := c.toSnapshot().manifest()
	if err != nil {
		return 0
	}
	if man.ListHeads != nil && man.ListHeads.Prompt > 0 {
		return man.ListHeads.Prompt
	}
	pIDs, _, err := c.toSnapshot().promptBlobIDs(man)
	if err != nil {
		return 0
	}
	return len(pIDs)
}

func (c convFile) encode() ([]byte, error) {
	c.Header.Format = convFormat
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(c.Header); err != nil {
		return nil, err
	}
	itemKeys := make([]string, 0, len(c.Items))
	for k := range c.Items {
		itemKeys = append(itemKeys, k)
	}
	sort.Strings(itemKeys)
	for _, k := range itemKeys {
		if err := enc.Encode(convRow{
			Table: "ItemTable",
			Key:   k,
			Val:   base64.StdEncoding.EncodeToString(c.Items[k]),
		}); err != nil {
			return nil, err
		}
	}
	kvKeys := make([]string, 0, len(c.KV))
	for k := range c.KV {
		kvKeys = append(kvKeys, k)
	}
	sort.Strings(kvKeys)
	for _, k := range kvKeys {
		if err := enc.Encode(convRow{
			Table: "cursorDiskKV",
			Key:   k,
			Val:   base64.StdEncoding.EncodeToString(c.KV[k]),
		}); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

func parseConvFile(name string, data []byte) (convFile, error) {
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 64<<10), 64<<20)
	if !sc.Scan() {
		return convFile{}, fmt.Errorf("%s: empty Grok Build conversation file", name)
	}
	var hdr convHeader
	if err := json.Unmarshal(sc.Bytes(), &hdr); err != nil {
		return convFile{}, fmt.Errorf("%s: bad header: %w", name, err)
	}
	if hdr.Format != convFormat {
		return convFile{}, fmt.Errorf("%s: unexpected format %q", name, hdr.Format)
	}
	cf := convFile{
		Header: hdr,
		Items:  map[string][]byte{},
		KV:     map[string][]byte{},
	}
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var row convRow
		if err := json.Unmarshal(line, &row); err != nil {
			return convFile{}, fmt.Errorf("%s: bad row: %w", name, err)
		}
		raw, err := base64.StdEncoding.DecodeString(row.Val)
		if err != nil {
			return convFile{}, fmt.Errorf("%s: bad base64 value for %s: %w", name, row.Key, err)
		}
		switch row.Table {
		case "ItemTable":
			cf.Items[row.Key] = raw
		case "cursorDiskKV":
			cf.KV[row.Key] = raw
		default:
			return convFile{}, fmt.Errorf("%s: unknown table %q", name, row.Table)
		}
	}
	if err := sc.Err(); err != nil {
		return convFile{}, fmt.Errorf("%s: %w", name, err)
	}
	return cf, nil
}

func readConvFile(h agent.Host, p string) (convFile, error) {
	fi, err := h.FS().Stat(p)
	if err != nil {
		return convFile{}, err
	}
	b, err := h.FS().ReadFile(p, fi.Size()+1)
	if err != nil {
		return convFile{}, err
	}
	return parseConvFile(p, b)
}

func readConvHeader(h agent.Host, p string) (convHeader, bool) {
	f, err := h.FS().Open(p)
	if err != nil {
		return convHeader{}, false
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4096), 4<<20)
	if !sc.Scan() {
		return convHeader{}, false
	}
	var hdr convHeader
	if json.Unmarshal(sc.Bytes(), &hdr) != nil || hdr.Format != convFormat {
		return convHeader{}, false
	}
	return hdr, true
}

func convHeaderBytes(cf convFile) ([]byte, error) {
	return cf.encode()
}

func ensureValidMeta(cf *convFile, sid string) error {
	man, err := cf.toSnapshot().manifest()
	if err != nil {
		return err
	}
	proj := cf.toSnapshot().projection()
	m := cf.Header.Meta
	if m.SchemaVersion == 0 {
		m.SchemaVersion = 1
	}
	m.SessionID = sid
	if m.Origin == "" {
		m.Origin = defaultOrigin
	}
	if m.CreatedAtMs == 0 {
		m.CreatedAtMs = man.CreatedAtMs
	}
	if proj.UpdatedAtMs != 0 {
		m.UpdatedAtMs = proj.UpdatedAtMs
	}
	if proj.Title != "" {
		m.Title = proj.Title
	}
	m.IsArchived = proj.IsArchived
	m.LatestRootBlobIDHex = man.LatestRootBlobIDHex
	if len(m.WorkspacePaths) == 0 && len(cf.Header.WorkspacePaths) > 0 {
		m.WorkspacePaths = append([]string(nil), cf.Header.WorkspacePaths...)
	}
	if !hex64RE.MatchString(m.LatestRootBlobIDHex) {
		return errors.New("Grok Build session manifest has invalid latestRootBlobIdHex")
	}
	cf.Header.Meta = m
	return nil
}

func projectTranscriptsRel(cwd, sid string) string {
	return strings.Join([]string{"agent-host-daemon", "projects", projectDirSlug(cwd), "agent-transcripts", sid}, "/")
}
