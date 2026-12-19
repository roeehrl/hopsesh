// Package fakegrok is a stand-in for the Grok Build desktop app's bundled CLI and
// agent-host-daemon session store (3.35.11). Tests use Seed/Demo to create valid
// session.sqlite + meta.json (+ data.sqlite execConfig) trees, Hold to simulate an open
// daemon lock, and ValidateSession to verify every Grok Build SHA-256, manifest, root,
// and meta.json invariant.
package fakegrok

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	Version   = "3.35.11"
	DemoMain  = "11111111-2222-4333-8444-555555555501"
	DemoChild = "11111111-2222-4333-8444-555555555502"
	DemoFork  = "11111111-2222-4333-8444-555555555503"
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS ItemTable (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB);
CREATE TABLE IF NOT EXISTS cursorDiskKV (key TEXT UNIQUE ON CONFLICT REPLACE, value BLOB);
PRAGMA user_version = 1;
`

var hex64RE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Proc describes one invocation of the stand-in grok-build CLI.
type Proc struct {
	Args   []string
	Dir    string
	Stdout io.Writer
	Stderr io.Writer
}

// Main runs the stand-in grok-build binary.
func Main(p Proc) int {
	if p.Stdout == nil {
		p.Stdout = os.Stdout
	}
	if p.Stderr == nil {
		p.Stderr = os.Stderr
	}
	if len(p.Args) == 0 || p.Args[0] == "--help" || p.Args[0] == "-h" {
		fmt.Fprintln(p.Stdout, "Grok Build", Version)
		fmt.Fprintln(p.Stdout, "Usage: grok-build [--version] [--help]")
		return 0
	}
	if p.Args[0] == "--version" || p.Args[0] == "-v" {
		fmt.Fprintf(p.Stdout, "%s\n5f33098fd15d430a926ed47b4670d4ee2d1ee805\narm64\n", Version)
		return 0
	}
	fmt.Fprintf(p.Stderr, "fakegrok: unsupported args %v\n", p.Args)
	return 2
}

// Turn represents one user prompt / assistant reply pair to seed.
type Turn struct {
	User      string
	Assistant string
	Thinking  string
	ToolName  string
	ToolArgs  string
	ToolOut   string
	Time      time.Time
}

// SeedOptions customizes a seeded Grok Build session.
type SeedOptions struct {
	Title          string
	CWD            string
	Archived       bool
	ParentID       string // non-empty: child subagent in data.sqlite execConfig
	RootID         string
	ParentToolCall string
	ForkParentID   string // non-empty: sideChat fork in data.sqlite execConfig
	SeedTurnCount  int
	CreatedAt      time.Time
	UpdatedAt      time.Time
	Account        string
}

// Demo seeds a realistic Grok Build home under grokDir with one main session (with a
// subagent child) and one archived session in demoRepo.
func Demo(grokDir, demoRepo string) error {
	now := time.Date(2026, 8, 2, 12, 0, 0, 0, time.UTC)
	if err := Seed(grokDir, DemoMain, SeedOptions{
		Title:     "Refactor cache layer",
		CWD:       demoRepo,
		CreatedAt: now,
		UpdatedAt: now.Add(2 * time.Minute),
		Account:   "demo-user@example.com",
	}, Turn{
		User:      "Refactor the cache layer in " + demoRepo + " so keys expire cleanly.",
		Assistant: "I updated the cache layer in " + demoRepo + " to use per-entry TTLs and added unit tests.",
		Thinking:  "Checking TTL handling in the cache module.",
		Time:      now,
	}); err != nil {
		return err
	}
	if err := Seed(grokDir, DemoChild, SeedOptions{
		Title:          "Audit TTL edge cases",
		CWD:            demoRepo,
		ParentID:       DemoMain,
		RootID:         DemoMain,
		ParentToolCall: "call-sub-1",
		CreatedAt:      now.Add(30 * time.Second),
		UpdatedAt:      now.Add(90 * time.Second),
	}, Turn{
		User:      "Check zero and negative TTL values in " + demoRepo,
		Assistant: "Zero TTL entries are skipped and negative values expire immediately.",
		Time:      now.Add(30 * time.Second),
	}); err != nil {
		return err
	}
	return nil
}

// Seed creates a valid Grok Build session.sqlite + meta.json (+ optional data.sqlite
// lineage row and picker-cache.json account) under grokDir.
func Seed(grokDir, sid string, opts SeedOptions, turns ...Turn) error {
	if opts.CreatedAt.IsZero() {
		opts.CreatedAt = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	}
	if opts.UpdatedAt.IsZero() {
		opts.UpdatedAt = opts.CreatedAt.Add(time.Minute)
	}
	if opts.Title == "" {
		opts.Title = "Grok Build test session"
	}
	daemon := filepath.Join(grokDir, "agent-host-daemon")
	sdir := filepath.Join(daemon, "sessions", sid)
	if err := os.MkdirAll(sdir, 0o700); err != nil {
		return err
	}

	kv := map[string][]byte{}
	putBlob := func(b []byte) (string, []byte) {
		sum := sha256.Sum256(b)
		hx := hex.EncodeToString(sum[:])
		kv["agentKv:blob:"+hx] = b
		return hx, sum[:]
	}

	var promptIDs [][]byte
	var turnIDs [][]byte
	for i, t := range turns {
		ts := t.Time
		if ts.IsZero() {
			ts = opts.CreatedAt.Add(time.Duration(i) * time.Minute)
		}
		ms := uint64(ts.UnixMilli())

		uText := fmt.Sprintf("<timestamp>%s</timestamp>\n<message_address>t%du</message_address>\n<user_query>\n%s\n</user_query>", ts.Format(time.RFC3339), i, t.User)
		upm, _ := json.Marshal(map[string]any{
			"role":    "user",
			"content": []map[string]any{{"type": "text", "text": uText}},
		})
		_, uPromptRaw := putBlob(upm)
		promptIDs = append(promptIDs, uPromptRaw)

		var uMsg []byte
		uMsg = protowire.AppendTag(uMsg, 1, protowire.BytesType)
		uMsg = protowire.AppendString(uMsg, t.User)
		uMsg = protowire.AppendTag(uMsg, 2, protowire.BytesType)
		uMsg = protowire.AppendString(uMsg, fmt.Sprintf("msg-%s-%d", sid, i))
		uMsg = protowire.AppendTag(uMsg, 4, protowire.VarintType)
		uMsg = protowire.AppendVarint(uMsg, 1)
		uMsg = protowire.AppendTag(uMsg, 25, protowire.VarintType)
		uMsg = protowire.AppendVarint(uMsg, ms)
		uMsg = protowire.AppendTag(uMsg, 26, protowire.VarintType)
		uMsg = protowire.AppendVarint(uMsg, ms)
		_, uMsgRaw := putBlob(uMsg)

		var stepIDs [][]byte
		var aParts []map[string]any
		if t.Thinking != "" {
			aParts = append(aParts, map[string]any{"type": "reasoning", "text": "", "signature": "sig-demo"})
			var thInner []byte
			thInner = protowire.AppendTag(thInner, 1, protowire.BytesType)
			thInner = protowire.AppendString(thInner, t.Thinking)
			thInner = protowire.AppendTag(thInner, 2, protowire.VarintType)
			thInner = protowire.AppendVarint(thInner, 120)
			var thStep []byte
			thStep = protowire.AppendTag(thStep, 3, protowire.BytesType)
			thStep = protowire.AppendBytes(thStep, thInner)
			_, thRaw := putBlob(thStep)
			stepIDs = append(stepIDs, thRaw)
		}
		if t.Assistant != "" {
			aParts = append(aParts, map[string]any{"type": "text", "text": t.Assistant})
			var amInner []byte
			amInner = protowire.AppendTag(amInner, 1, protowire.BytesType)
			amInner = protowire.AppendString(amInner, t.Assistant)
			amInner = protowire.AppendTag(amInner, 2, protowire.VarintType)
			amInner = protowire.AppendVarint(amInner, ms)
			amInner = protowire.AppendTag(amInner, 3, protowire.VarintType)
			amInner = protowire.AppendVarint(amInner, ms+10)
			var amStep []byte
			amStep = protowire.AppendTag(amStep, 1, protowire.BytesType)
			amStep = protowire.AppendBytes(amStep, amInner)
			_, amRaw := putBlob(amStep)
			stepIDs = append(stepIDs, amRaw)
		}
		if t.ToolName != "" {
			args := json.RawMessage("{}")
			if t.ToolArgs != "" {
				args = json.RawMessage(t.ToolArgs)
			}
			callID := fmt.Sprintf("call-%s-%d", sid, i)
			aParts = append(aParts, map[string]any{"type": "tool-call", "toolCallId": callID, "toolName": t.ToolName, "args": args})
			apm, _ := json.Marshal(map[string]any{"role": "assistant", "content": aParts})
			_, aPromptRaw := putBlob(apm)
			promptIDs = append(promptIDs, aPromptRaw)

			tpm, _ := json.Marshal(map[string]any{
				"role":    "tool",
				"content": []map[string]any{{"type": "tool-result", "toolCallId": callID, "toolName": t.ToolName, "result": t.ToolOut}},
			})
			_, tPromptRaw := putBlob(tpm)
			promptIDs = append(promptIDs, tPromptRaw)
		} else if len(aParts) > 0 {
			apm, _ := json.Marshal(map[string]any{"role": "assistant", "content": aParts})
			_, aPromptRaw := putBlob(apm)
			promptIDs = append(promptIDs, aPromptRaw)
		}

		var atInner []byte
		atInner = protowire.AppendTag(atInner, 1, protowire.BytesType)
		atInner = protowire.AppendBytes(atInner, uMsgRaw)
		for _, sRaw := range stepIDs {
			atInner = protowire.AppendTag(atInner, 2, protowire.BytesType)
			atInner = protowire.AppendBytes(atInner, sRaw)
		}
		var turnBlob []byte
		turnBlob = protowire.AppendTag(turnBlob, 1, protowire.BytesType)
		turnBlob = protowire.AppendBytes(turnBlob, atInner)
		_, tRaw := putBlob(turnBlob)
		turnIDs = append(turnIDs, tRaw)
	}

	for i, raw := range promptIDs {
		kv[fmt.Sprintf("agentHost:prompt:%012d", i)] = raw
	}
	for i, raw := range turnIDs {
		kv[fmt.Sprintf("agentHost:turns:%012d", i)] = raw
	}
	rh := map[string]any{
		"version":      1,
		"promptPrefix": []string{},
		"summarySlot":  []string{},
		"body":         []int{0, len(promptIDs)},
		"turns":        []int{0, len(turnIDs)},
		"archives":     []int{0, 0},
	}
	if len(turnIDs) > 0 {
		rh["lastTurn"] = hex.EncodeToString(turnIDs[len(turnIDs)-1])
	}
	rhBytes, _ := json.Marshal(rh)
	rootBlob := make([]byte, 4+len(rhBytes))
	binary.LittleEndian.PutUint32(rootBlob[:4], uint32(len(rhBytes)))
	copy(rootBlob[4:], rhBytes)
	rootHex, _ := putBlob(rootBlob)

	createdMs := opts.CreatedAt.UnixMilli()
	updatedMs := opts.UpdatedAt.UnixMilli()
	manBytes, _ := json.Marshal(map[string]any{
		"manifestVersion":     2,
		"sessionId":           sid,
		"origin":              "host-native",
		"createdAtMs":         createdMs,
		"migratedBlobCount":   0,
		"latestRootBlobIdHex": rootHex,
		"listHeads": map[string]int{
			"turns":    len(turnIDs),
			"prompt":   len(promptIDs),
			"archives": 0,
		},
	})
	proj := map[string]any{
		"title":       opts.Title,
		"updatedAtMs": updatedMs,
	}
	if opts.Archived {
		proj["isArchived"] = true
		proj["archivedAtMs"] = updatedMs
	}
	projBytes, _ := json.Marshal(proj)

	dbPath := filepath.Join(sdir, "session.sqlite")
	_ = os.Remove(dbPath)
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(schemaSQL); err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO ItemTable (key, value) VALUES (?, ?)`, "agentHost:sessionManifest", manBytes); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`INSERT INTO ItemTable (key, value) VALUES (?, ?)`, "agentHost:listingProjection", projBytes); err != nil {
		_ = tx.Rollback()
		return err
	}
	for k, v := range kv {
		if _, err := tx.Exec(`INSERT INTO cursorDiskKV (key, value) VALUES (?, ?)`, k, v); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}

	meta := map[string]any{
		"schemaVersion":       1,
		"sessionId":           sid,
		"origin":              "host-native",
		"createdAtMs":         createdMs,
		"updatedAtMs":         updatedMs,
		"title":               opts.Title,
		"isArchived":          opts.Archived,
		"workspacePaths":      []string{opts.CWD},
		"latestRootBlobIdHex": rootHex,
	}
	if opts.Archived {
		meta["archivedAtMs"] = updatedMs
	}
	mb, _ := json.Marshal(meta)
	if err := os.WriteFile(filepath.Join(sdir, "meta.json"), mb, 0o600); err != nil {
		return err
	}

	// Write daemon data.sqlite execConfig for workspace/parent/sideChat discovery.
	if opts.CWD != "" || opts.ParentID != "" || opts.ForkParentID != "" {
		if err := upsertExecConfig(filepath.Join(daemon, "data.sqlite"), sid, opts); err != nil {
			return err
		}
	}
	if opts.Account != "" {
		bdir := filepath.Join(grokDir, "build-desktop")
		if err := os.MkdirAll(bdir, 0o700); err != nil {
			return err
		}
		pc, _ := json.Marshal(map[string]any{
			"version": 1,
			"accounts": map[string]any{
				opts.Account: map[string]any{"usedAtMs": updatedMs, "slots": map[string]any{}},
			},
		})
		if err := os.WriteFile(filepath.Join(bdir, "picker-cache.json"), pc, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func upsertExecConfig(dataDB, sid string, opts SeedOptions) error {
	if err := os.MkdirAll(filepath.Dir(dataDB), 0o700); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", dataDB)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(schemaSQL); err != nil {
		return err
	}
	ec := map[string]any{
		"workspacePaths": []string{opts.CWD},
		"projectDir":     filepath.Join(filepath.Dir(dataDB), "projects", "demo"),
	}
	if opts.ParentID != "" {
		rootID := opts.RootID
		if rootID == "" {
			rootID = opts.ParentID
		}
		tc := opts.ParentToolCall
		if tc == "" {
			tc = "call-subagent"
		}
		ec["parent"] = map[string]string{
			"parentSessionId":  opts.ParentID,
			"parentToolCallId": tc,
			"rootSessionId":    rootID,
		}
		cb, _ := json.Marshal(sid)
		if _, err := db.Exec(`INSERT INTO ItemTable (key, value) VALUES (?, ?)`, "agentHostDaemon:subagentChild:"+opts.ParentID+":"+tc, cb); err != nil {
			return err
		}
	}
	if opts.ForkParentID != "" {
		ec["sideChat"] = map[string]any{
			"parentSessionId": opts.ForkParentID,
			"seedTurnCount":   opts.SeedTurnCount,
		}
	}
	eb, _ := json.Marshal(ec)
	_, err = db.Exec(`INSERT INTO ItemTable (key, value) VALUES (?, ?)`, "agentHostDaemon:execConfig:"+sid, eb)
	return err
}

// Hold opens session.sqlite read-write to simulate a live daemon holding it open.
func Hold(dbPath string) (func(), error) {
	f, err := os.OpenFile(dbPath, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	return func() { _ = f.Close() }, nil
}

// ValidateSession verifies every Grok Build session.sqlite + meta.json invariant:
//   - every agentKv:blob:<hex> matches sha256(value)
//   - manifestVersion 2 listHeads match root header body/turns/archives ends
//   - latestStructureIdHex and conversionEpoch match root header
//   - meta.json matches manifest latestRootBlobIdHex and listingProjection title/updatedAtMs/isArchived
//   - every prompt/turns/archives pointer resolves to an existing blob
func ValidateSession(sessionDir string) error {
	metaBytes, err := os.ReadFile(filepath.Join(sessionDir, "meta.json"))
	if err != nil {
		return fmt.Errorf("read meta.json: %w", err)
	}
	var meta struct {
		SchemaVersion       int      `json:"schemaVersion"`
		SessionID           string   `json:"sessionId"`
		Origin              string   `json:"origin"`
		CreatedAtMs         int64    `json:"createdAtMs"`
		UpdatedAtMs         int64    `json:"updatedAtMs"`
		Title               string   `json:"title"`
		IsArchived          bool     `json:"isArchived"`
		WorkspacePaths      []string `json:"workspacePaths"`
		LatestRootBlobIDHex string   `json:"latestRootBlobIdHex"`
	}
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		return fmt.Errorf("parse meta.json: %w", err)
	}
	if meta.SchemaVersion != 1 || meta.SessionID == "" || !hex64RE.MatchString(meta.LatestRootBlobIDHex) {
		return fmt.Errorf("invalid meta.json header: %+v", meta)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(sessionDir, "session.sqlite"))+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()

	items := map[string][]byte{}
	rows, err := db.Query(`SELECT key, value FROM ItemTable`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var v []byte
		if err := rows.Scan(&k, &v); err != nil {
			return err
		}
		items[k] = v
	}

	var man struct {
		ManifestVersion      int    `json:"manifestVersion"`
		SessionID            string `json:"sessionId"`
		LatestRootBlobIDHex  string `json:"latestRootBlobIdHex"`
		LatestStructureIDHex string `json:"latestStructureIdHex"`
		ConversionEpoch      int    `json:"conversionEpoch"`
		ListHeads            struct {
			Turns    int `json:"turns"`
			Prompt   int `json:"prompt"`
			Archives int `json:"archives"`
		} `json:"listHeads"`
	}
	if err := json.Unmarshal(items["agentHost:sessionManifest"], &man); err != nil {
		return fmt.Errorf("parse sessionManifest: %w", err)
	}
	if man.LatestRootBlobIDHex != meta.LatestRootBlobIDHex {
		return fmt.Errorf("meta latestRootBlobIdHex %s != manifest %s", meta.LatestRootBlobIDHex, man.LatestRootBlobIDHex)
	}
	var proj struct {
		Title       string `json:"title"`
		UpdatedAtMs int64  `json:"updatedAtMs"`
		IsArchived  bool   `json:"isArchived"`
	}
	if raw, ok := items["agentHost:listingProjection"]; ok {
		if err := json.Unmarshal(raw, &proj); err != nil {
			return fmt.Errorf("parse listingProjection: %w", err)
		}
		if proj.Title != meta.Title || proj.IsArchived != meta.IsArchived {
			return fmt.Errorf("listingProjection %+v mismatches meta %q/%v", proj, meta.Title, meta.IsArchived)
		}
		if proj.UpdatedAtMs != 0 && meta.UpdatedAtMs != proj.UpdatedAtMs {
			return fmt.Errorf("listingProjection updatedAtMs %d != meta %d", proj.UpdatedAtMs, meta.UpdatedAtMs)
		}
	}

	kv := map[string][]byte{}
	krows, err := db.Query(`SELECT key, value FROM cursorDiskKV`)
	if err != nil {
		return err
	}
	defer krows.Close()
	for krows.Next() {
		var k string
		var v []byte
		if err := krows.Scan(&k, &v); err != nil {
			return err
		}
		if strings.HasPrefix(k, "agentKv:blob:") {
			want := strings.TrimPrefix(k, "agentKv:blob:")
			sum := sha256.Sum256(v)
			if got := hex.EncodeToString(sum[:]); got != want {
				return fmt.Errorf("blob %s sha256 mismatch: got %s", want, got)
			}
		}
		kv[k] = v
	}

	rootBytes, ok := kv["agentKv:blob:"+man.LatestRootBlobIDHex]
	if !ok {
		return fmt.Errorf("missing root blob %s", man.LatestRootBlobIDHex)
	}
	if man.ManifestVersion == 2 {
		if len(rootBytes) < 4 {
			return errors.New("root blob too short")
		}
		hlen := int(binary.LittleEndian.Uint32(rootBytes[:4]))
		if 4+hlen > len(rootBytes) {
			return errors.New("root header length overrun")
		}
		var rh struct {
			Version      int      `json:"version"`
			PromptPrefix []string `json:"promptPrefix"`
			Body         [2]int   `json:"body"`
			Turns        [2]int   `json:"turns"`
			Archives     [2]int   `json:"archives"`
			LastTurn     string   `json:"lastTurn"`
			StructureID  string   `json:"structureId"`
			Epoch        int      `json:"epoch"`
		}
		if err := json.Unmarshal(rootBytes[4:4+hlen], &rh); err != nil {
			return fmt.Errorf("parse root header: %w", err)
		}
		if rh.Version != 1 {
			return fmt.Errorf("root version %d != 1", rh.Version)
		}
		if rh.Body[1] != man.ListHeads.Prompt || rh.Turns[1] != man.ListHeads.Turns || rh.Archives[1] != man.ListHeads.Archives {
			return fmt.Errorf("root ranges (%v/%v/%v) != manifest listHeads (%+v)", rh.Body, rh.Turns, rh.Archives, man.ListHeads)
		}
		if rh.StructureID != man.LatestStructureIDHex || rh.Epoch != man.ConversionEpoch {
			return fmt.Errorf("root structureId/epoch mismatch manifest")
		}
		for i := rh.Body[0]; i < rh.Body[1]; i++ {
			idb := kv[fmt.Sprintf("agentHost:prompt:%012d", i)]
			if len(idb) != 32 {
				return fmt.Errorf("missing/bad prompt pointer %d", i)
			}
			if _, ok := kv["agentKv:blob:"+hex.EncodeToString(idb)]; !ok {
				return fmt.Errorf("dangling prompt blob %d", i)
			}
		}
		for i := rh.Turns[0]; i < rh.Turns[1]; i++ {
			idb := kv[fmt.Sprintf("agentHost:turns:%012d", i)]
			if len(idb) != 32 {
				return fmt.Errorf("missing/bad turn pointer %d", i)
			}
			if _, ok := kv["agentKv:blob:"+hex.EncodeToString(idb)]; !ok {
				return fmt.Errorf("dangling turn blob %d", i)
			}
		}
		if rh.LastTurn != "" {
			if _, ok := kv["agentKv:blob:"+rh.LastTurn]; !ok {
				return fmt.Errorf("dangling lastTurn blob %s", rh.LastTurn)
			}
		}
	}
	return nil
}

// WriteMockBundle creates a minimal valid macOS Grok Build.app bundle under appPath.
func WriteMockBundle(appPath, version string) error {
	if version == "" {
		version = Version
	}
	contents := filepath.Join(appPath, "Contents")
	resApp := filepath.Join(contents, "Resources", "app")
	if err := os.MkdirAll(resApp, 0o700); err != nil {
		return err
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
  <key>CFBundleIdentifier</key><string>com.todesktop.230313mzl4w4u92</string>
  <key>CFBundleShortVersionString</key><string>%s</string>
</dict></plist>`, version)
	if err := os.WriteFile(filepath.Join(contents, "Info.plist"), []byte(plist), 0o600); err != nil {
		return err
	}
	prod := `{"nameDisplay":"Grok Build","cliCommandName":"grok-build","displayBrand":"grok-build"}`
	return os.WriteFile(filepath.Join(resApp, "product.json"), []byte(prod), 0o600)
}
