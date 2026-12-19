package grok

import (
	"context"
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

type promptMsg struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type promptPart struct {
	Type       string          `json:"type"`
	Text       string          `json:"text,omitempty"`
	Signature  string          `json:"signature,omitempty"`
	ToolCallID string          `json:"toolCallId,omitempty"`
	ToolName   string          `json:"toolName,omitempty"`
	Args       json.RawMessage `json:"args,omitempty"`
	Result     json.RawMessage `json:"result,omitempty"`
	IsError    bool            `json:"isError,omitempty"`
}

func promptParts(m promptMsg) []promptPart {
	if len(m.Content) == 0 {
		return nil
	}
	var s string
	if json.Unmarshal(m.Content, &s) == nil {
		return []promptPart{{Type: "text", Text: s}}
	}
	var parts []promptPart
	if json.Unmarshal(m.Content, &parts) == nil {
		return parts
	}
	return nil
}

func promptText(m promptMsg) string {
	var out []string
	for _, p := range promptParts(m) {
		if p.Type == "text" && p.Text != "" {
			t := p.Text
			if m.Role == "user" {
				t = stripUserQuery(t)
			}
			if t = strings.TrimSpace(t); t != "" {
				out = append(out, t)
			}
		}
	}
	return strings.Join(out, "\n\n")
}

// Read lifts a Grok Build session into the conversation IR. It reads from session.sqlite,
// or from the staged convfile when s.Path points elsewhere (or when SQL is unavailable).
func (m *Module) Read(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary, from ir.Cursor) (ir.Segment, error) {
	snap, err := m.loadSnapshotForRead(ctx, h, in, s)
	if err != nil {
		return ir.Segment{}, err
	}
	man, err := snap.manifest()
	if err != nil {
		return ir.Segment{}, &agent.FormatError{Path: sessionDBPath(h, in, string(s.Key.Session)), Err: err}
	}
	promptIDs, turnIDs, err := snap.promptBlobIDs(man)
	if err != nil {
		return ir.Segment{}, &agent.FormatError{Path: sessionDBPath(h, in, string(s.Key.Session)), Err: err}
	}

	// Collect timestamps and plaintext reasoning steps from turn protobuf blobs.
	var turnTimes []time.Time
	var turnThinking [][]string
	for _, tid := range turnIDs {
		raw, ok := snap.KV[prefixBlob+tid]
		if !ok {
			continue
		}
		pt, err := decodeTurn(raw)
		if err != nil || pt.Agent == nil {
			continue
		}
		var ts time.Time
		if len(pt.Agent.UserMessage) == 32 {
			if ub, ok := snap.KV[prefixBlob+hex.EncodeToString(pt.Agent.UserMessage)]; ok {
				if um, err := decodeUserMessage(ub); err == nil {
					ms := um.CreatedAtMs
					if ms == 0 {
						ms = um.StartedAtMs
					}
					if ms > 0 {
						ts = time.UnixMilli(int64(ms)).UTC()
					}
				}
			}
		}
		var thoughts []string
		for _, sidb := range pt.Agent.Steps {
			if len(sidb) != 32 {
				continue
			}
			sb, ok := snap.KV[prefixBlob+hex.EncodeToString(sidb)]
			if !ok {
				continue
			}
			st, err := decodeStep(sb)
			if err != nil {
				continue
			}
			if st.Thinking != nil && strings.TrimSpace(st.Thinking.Text) != "" {
				thoughts = append(thoughts, strings.TrimSpace(st.Thinking.Text))
			}
		}
		turnTimes = append(turnTimes, ts)
		turnThinking = append(turnThinking, thoughts)
	}

	defaultTime := s.LastActivity
	if defaultTime.IsZero() && man.CreatedAtMs > 0 {
		defaultTime = time.UnixMilli(man.CreatedAtMs).UTC()
	}

	var all []ir.Node
	var parent ir.NodeID
	turnIdx := -1
	push := func(n ir.Node, anchor string) {
		n.Parent = parent
		n.Native = &ir.Native{Format: "grok.prompt", Anchor: anchor}
		n.ID = ir.ComputeID(n, parent)
		parent = n.ID
		all = append(all, n)
	}
	for i, pid := range promptIDs {
		raw, ok := snap.KV[prefixBlob+pid]
		if !ok {
			continue
		}
		var pm promptMsg
		if json.Unmarshal(raw, &pm) != nil {
			continue
		}
		ts := defaultTime
		if pm.Role == "user" {
			turnIdx++
		}
		if turnIdx >= 0 && turnIdx < len(turnTimes) && !turnTimes[turnIdx].IsZero() {
			ts = turnTimes[turnIdx]
		}
		parts := promptParts(pm)
		switch pm.Role {
		case "user":
			text := promptText(pm)
			if text == "" {
				continue
			}
			push(ir.Node{Kind: ir.KindMessage, Actor: ir.User, Time: ts, Text: text}, fmt.Sprintf("prompt:%d:text", i))
		case "assistant":
			thinkAdded := false
			for j, p := range parts {
				switch p.Type {
				case "reasoning":
					txt := strings.TrimSpace(p.Text)
					if txt == "" && !thinkAdded && turnIdx >= 0 && turnIdx < len(turnThinking) && len(turnThinking[turnIdx]) > 0 {
						txt = strings.Join(turnThinking[turnIdx], "\n\n")
						thinkAdded = true
					}
					if txt != "" {
						push(ir.Node{
							Kind:      ir.KindReasoning,
							Actor:     ir.Agent,
							Time:      ts,
							Text:      txt,
							Reasoning: &ir.Reasoning{Opaque: p.Signature != ""},
						}, fmt.Sprintf("prompt:%d:part:%d", i, j))
					}
				case "text":
					if txt := strings.TrimSpace(p.Text); txt != "" {
						push(ir.Node{Kind: ir.KindMessage, Actor: ir.Agent, Time: ts, Text: txt}, fmt.Sprintf("prompt:%d:part:%d", i, j))
					}
				case "tool-call":
					args := string(p.Args)
					if args == "" {
						args = "{}"
					}
					push(ir.Node{
						Kind:  ir.KindToolCall,
						Actor: ir.Agent,
						Time:  ts,
						Tool: &ir.ToolCall{
							CallID: p.ToolCallID,
							Name:   p.ToolName,
							Kind:   classifyTool(p.ToolName),
							Input:  json.RawMessage(args),
						},
					}, fmt.Sprintf("prompt:%d:part:%d", i, j))
				}
			}
		case "tool":
			for j, p := range parts {
				if p.Type != "tool-result" {
					continue
				}
				resText := rawJSONString(p.Result)
				status := ir.StatusCompleted
				if p.IsError {
					status = ir.StatusFailed
				}
				push(ir.Node{
					Kind:  ir.KindToolResult,
					Actor: ir.Agent,
					Time:  ts,
					Result: &ir.ToolResult{
						CallID: p.ToolCallID,
						Status: status,
						Output: resText,
					},
				}, fmt.Sprintf("prompt:%d:part:%d", i, j))
			}
		}
	}

	// Incremental slicing by cursor offset.
	start := int(from.Offset)
	if start < 0 {
		start = 0
	}
	if start > len(all) {
		start = len(all)
	}
	nodes := all[start:]
	var head ir.NodeID
	if len(all) > 0 {
		head = all[len(all)-1].ID
	}
	return ir.Segment{
		Header: ir.Header{
			Agent:     string(id),
			Version:   in.Version,
			SessionID: string(s.Key.Session),
			Title:     s.Title,
			CWD:       s.CWD,
			Created:   s.LastActivity,
		},
		Nodes: nodes,
		Cursor: ir.Cursor{
			Offset: int64(len(all)),
			Head:   head,
		},
	}, nil
}

func (m *Module) loadSnapshotForRead(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary) (sessionSnapshot, error) {
	anchor := anchorOf(h, in, s.Key.Session)
	if s.Path != "" && h.Path().Clean(s.Path) != h.Path().Clean(anchor) {
		cf, err := readConvFile(h, s.Path)
		if err != nil {
			return sessionSnapshot{}, err
		}
		return cf.toSnapshot(), nil
	}
	if _, err := sqlOf(h); err != nil {
		cf, ferr := readConvFile(h, anchor)
		if errors.Is(ferr, fs.ErrNotExist) {
			return sessionSnapshot{}, err
		}
		if ferr != nil {
			return sessionSnapshot{}, ferr
		}
		return cf.toSnapshot(), nil
	}
	return readSessionSnapshot(ctx, h, in, string(s.Key.Session))
}

func rawJSONString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return string(raw)
}

func classifyTool(name string) ir.ToolKind {
	switch strings.ToLower(name) {
	case "read", "read_file":
		return ir.ToolRead
	case "write", "edit", "write_file", "edit_file":
		return ir.ToolEdit
	case "delete", "rm":
		return ir.ToolDelete
	case "grep", "glob", "list", "search":
		return ir.ToolSearch
	case "shell", "bash", "run_command":
		return ir.ToolExecute
	case "fetch", "web_search", "search_web":
		return ir.ToolFetch
	case "task", "subagent":
		return ir.ToolSubagent
	default:
		return ir.ToolOther
	}
}
