package grok

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

const (
	listingSalt     = "grok-summary-1"
	defaultWindow   = 256_000
	defaultOrigin   = "host-native"
)

// List lists Grok Build conversations from agent-host-daemon/sessions/. Subagent child
// sessions are counted on their root/parent rather than listed as top-level rows.
func (m *Module) List(ctx context.Context, h agent.Host, in agent.Install) (agent.Listing, error) {
	if err := versionGate(in); err != nil {
		return agent.Listing{}, err
	}
	if _, err := sqlOf(h); err != nil {
		return agent.Listing{}, nil
	}
	ids, err := listSessionIDs(h, in)
	if err != nil {
		return agent.Listing{}, err
	}
	if len(ids) == 0 {
		return agent.Listing{}, nil
	}
	idx := readDaemonIndex(ctx, h, in)
	var l agent.Listing
	for _, sid := range ids {
		if ctx.Err() != nil {
			return l, ctx.Err()
		}
		if idx.deletePending[sid] {
			continue
		}
		if _, isSub := idx.subParent[sid]; isSub {
			continue
		}
		meta, metaFI, merr := readMeta(h, in, sid)
		if merr != nil {
			// Skip incomplete/non-session directories unless DB itself is present.
			if _, _, _, derr := readSessionMetaFromDB(ctx, h, in, sid); derr != nil {
				continue
			}
		}
		subCount := countDescendants(sid, idx.childByParent)
		forkParent := idx.forkParent[sid]
		wsFallback := idx.configs[sid].WorkspacePaths
		sig := fmt.Sprintf("%s|%s|%d|%s|%s", fileSig(metaFI), meta.LatestRootBlobIDHex, subCount, forkParent, in.ProfileID())
		sum, serr := agent.ListingSummaryKey(ctx, h, sessionDBPath(h, in, sid), sig, listingSalt, func() (*agent.Summary, error) {
			s, err := buildSummary(ctx, h, in, sid, meta, wsFallback, subCount, forkParent)
			if err != nil {
				return nil, err
			}
			return &s, nil
		})
		if serr != nil {
			if ctx.Err() != nil {
				return l, ctx.Err()
			}
			if errors.Is(serr, agent.ErrNotFound) {
				continue
			}
			l.Errors = append(l.Errors, agent.SessionError{Path: sessionDBPath(h, in, sid), Err: serr})
			continue
		}
		l.Sessions = append(l.Sessions, *sum)
	}
	sort.SliceStable(l.Sessions, func(i, j int) bool {
		return l.Sessions[i].LastActivity.After(l.Sessions[j].LastActivity)
	})
	return l, nil
}

func buildSummary(ctx context.Context, h agent.Host, in agent.Install, sid string, meta sessionMeta, wsFallback []string, subCount int, forkParent string) (agent.Summary, error) {
	man, proj, _, err := readSessionMetaFromDB(ctx, h, in, sid)
	if err != nil {
		return agent.Summary{}, err
	}
	title := strings.TrimSpace(proj.Title)
	titleSrc := "custom"
	if title == "" {
		title = strings.TrimSpace(meta.Title)
	}
	updatedMs := proj.UpdatedAtMs
	if updatedMs == 0 {
		updatedMs = meta.UpdatedAtMs
	}
	if updatedMs == 0 {
		updatedMs = man.CreatedAtMs
	}
	if updatedMs == 0 {
		updatedMs = meta.CreatedAtMs
	}
	cwd := ""
	if len(meta.WorkspacePaths) > 0 {
		cwd = meta.WorkspacePaths[0]
	} else if len(wsFallback) > 0 {
		cwd = wsFallback[0]
	}
	var msgCount int64
	if man.ListHeads != nil && man.ListHeads.Prompt > 0 {
		msgCount = int64(man.ListHeads.Prompt)
	} else if man.ListHeads != nil && man.ListHeads.Turns > 0 {
		msgCount = int64(man.ListHeads.Turns)
	}
	lastPrompt := ""
	if snap, serr := readSessionSnapshot(ctx, h, in, sid); serr == nil {
		if m, merr := snap.manifest(); merr == nil {
			if pIDs, _, perr := snap.promptBlobIDs(m); perr == nil {
				var count int64
				for _, pid := range pIDs {
					raw := snap.KV[prefixBlob+pid]
					var pm promptMsg
					if json.Unmarshal(raw, &pm) != nil {
						continue
					}
					if pm.Role == "user" || pm.Role == "assistant" {
						count++
					}
					if pm.Role == "user" {
						if t := promptText(pm); t != "" {
							lastPrompt = t
						}
					}
				}
				if count > 0 {
					msgCount = count
				}
			}
		}
	}
	if title == "" {
		if lastPrompt != "" {
			title = firstLineTitle(lastPrompt)
			titleSrc = "prompt"
		} else {
			title = "Grok Build session"
			titleSrc = "generated"
		}
	}
	var kinds []string
	if meta.IsArchived || proj.IsArchived {
		kinds = []string{kindArchived}
	}
	sum := agent.Summary{
		Key:          agent.SessionKey{Agent: id, Profile: in.ProfileID(), Session: agent.SessionID(sid)},
		Path:         anchorOf(h, in, agent.SessionID(sid)),
		Title:        title,
		TitleSource:  titleSrc,
		CWD:          cwd,
		LastPrompt:   agent.PreviewText(lastPrompt),
		LastActivity: time.UnixMilli(updatedMs).UTC(),
		Size:         msgCount,
		Subagents:    subCount,
		NativeParent: agent.SessionID(forkParent),
		AgentVersion: in.Version,
		Kinds:        kinds,
	}
	if acct, ok := readPickerAccount(h, in); ok {
		sum.Account = acct
		sum.Owners = []agent.OwnerRun{{Key: acct, Person: acct, Source: "agent"}}
	}
	return sum, nil
}

func firstLineTitle(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) > 80 {
		return strings.TrimSpace(string(r[:80])) + "…"
	}
	return s
}

// Preview returns the tail of the conversation for the GUI inspector.
func (m *Module) Preview(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary, n int) (agent.Preview, error) {
	seg, err := m.Read(ctx, h, in, s, ir.Cursor{})
	if err != nil {
		return agent.Preview{}, err
	}
	var items []agent.PreviewItem
	var first *agent.PreviewItem
	for _, node := range seg.Nodes {
		switch node.Kind {
		case ir.KindMessage:
			role := agent.PreviewAgent
			if node.Actor == ir.User {
				role = agent.PreviewUser
			}
			it := agent.PreviewItem{
				Role: role,
				Text: agent.PreviewText(node.Text),
				Time: node.Time,
			}
			if it.Text == "" {
				continue
			}
			if first == nil && role == agent.PreviewUser {
				cp := it
				first = &cp
			}
			items = append(items, it)
		case ir.KindToolCall:
			kind := ir.ToolOther
			if node.Tool != nil && node.Tool.Kind != "" {
				kind = node.Tool.Kind
			}
			items = append(items, agent.PreviewItem{
				Role:  agent.PreviewTools,
				Time:  node.Time,
				Tools: map[ir.ToolKind]int{kind: 1},
			})
		}
	}
	p := agent.BuildPreview(items, n, false)
	p.First = first
	return p, nil
}

// Rename updates a closed session's title in both meta.json and session.sqlite.
func (m *Module) Rename(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary, title string) error {
	clean, err := agent.CheckTitle(title)
	if err != nil {
		return err
	}
	sid := string(s.Key.Session)
	if !validSessionID(sid) {
		return agent.ErrNotFound
	}
	live, err := m.Live(ctx, h, in, []agent.SessionID{s.Key.Session})
	if err == nil && live[s.Key.Session].State == agent.Live {
		return errors.New("close this Grok Build conversation before renaming it")
	}
	sql, err := sqlOf(h)
	if err != nil {
		return err
	}
	mk, ok := sql.(agent.SQLMaker)
	if !ok {
		return fmt.Errorf("%w: hopsesh renames Grok Build conversations only on this machine", agent.ErrUnsupported)
	}
	snap, err := readSessionSnapshot(ctx, h, in, sid)
	if err != nil {
		return err
	}
	proj := snap.projection()
	proj.Title = clean
	if proj.UpdatedAtMs == 0 {
		proj.UpdatedAtMs = time.Now().UnixMilli()
	}
	pb, err := json.Marshal(proj)
	if err != nil {
		return err
	}
	snap.Items[keyListingProjection] = pb
	db := sessionDBPath(h, in, sid)
	if err := mk.RemoveDB(ctx, db); err != nil {
		return err
	}
	if err := writeSnapshotDB(ctx, mk, db, snap.Items, snap.KV); err != nil {
		return err
	}
	meta := snap.Meta
	if meta.SchemaVersion == 0 {
		meta.SchemaVersion = 1
		meta.SessionID = sid
		meta.Origin = defaultOrigin
		if man, merr := snap.manifest(); merr == nil {
			meta.CreatedAtMs = man.CreatedAtMs
			meta.LatestRootBlobIDHex = man.LatestRootBlobIDHex
		}
	}
	meta.Title = clean
	meta.UpdatedAtMs = proj.UpdatedAtMs
	return writeMetaFile(h, in, sid, meta)
}

// ContextCapacity returns the estimated context usage and window for a Grok Build session.
func (m *Module) ContextCapacity(ctx context.Context, h agent.Host, in agent.Install, s *agent.Summary) (ir.Capacity, error) {
	c := ir.Capacity{Window: defaultWindow, Source: "fallback"}
	if s == nil {
		return c, nil
	}
	snap, err := readSessionSnapshot(ctx, h, in, string(s.Key.Session))
	if err != nil {
		return c, nil
	}
	var bytes int64
	for k, v := range snap.KV {
		if strings.HasPrefix(k, prefixBlob) {
			bytes += int64(len(v))
		}
	}
	c.Existing = int(bytes / 4)
	c.Source = "blob-estimate"
	return c, nil
}
