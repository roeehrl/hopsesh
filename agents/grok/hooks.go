package grok

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"reflect"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Grok Build reads user-level hooks from {cursor}/hooks.json (~/.cursor/hooks.json):
//
//	{"version": 1, "hooks": {"beforeSubmitPrompt": [...], "preToolUse": [...]}}
//
// hopsesh manages only its own notice-hook command entries, leaving every other hook
// untouched.

const (
	hookFloor    = "3.35.0"
	hookTimeout  = 5
	hookEvidence = "Grok Build 3.35.11 agent-host-daemon hooks validator (hooksConfig.js)"
)

func hooksFile(h agent.Host, in agent.Install) string {
	root := in.Root(rootCursor)
	if root == "" {
		return ""
	}
	return h.Path().Join(root, "hooks.json")
}

func rulesFile(h agent.Host, in agent.Install) string {
	root := in.Root(rootGrok)
	if root == "" {
		return ""
	}
	return h.Path().Join(root, "hopsesh", string(id), "rules.json")
}

type hookEntry struct {
	Command string `json:"command"`
	Matcher string `json:"matcher,omitempty"`
	Timeout int    `json:"timeout,omitempty"`
}

func desiredHooks(cmd string) map[string]hookEntry {
	return map[string]hookEntry{
		"beforeSubmitPrompt": {Command: cmd, Timeout: hookTimeout},
		"preToolUse":         {Command: cmd, Matcher: "*", Timeout: hookTimeout},
	}
}

func isOwnHookCommand(cmd string) bool {
	return strings.Contains(cmd, "notice-hook --agent 'grok'") || strings.Contains(cmd, `notice-hook --agent "grok"`)
}

// MovementHooks configures hopsesh's movement protection hooks in {cursor}/hooks.json.
func (m *Module) MovementHooks(h agent.Host, in agent.Install, bin string, args ...string) agent.HookIntegration {
	out := agent.HookIntegration{Evidence: hookEvidence}
	path := hooksFile(h, in)
	if path == "" {
		out.Reason = "Grok Build's hooks folder is not known"
		return out
	}
	if rf := rulesFile(h, in); rf != "" {
		args = append(append([]string(nil), args...), "--rules", rf)
	}
	cmd, err := agent.NoticeHookCommand(bin, id, in.ProfileID(), args...)
	if err != nil {
		out.Reason = err.Error()
		return out
	}
	want := desiredHooks(cmd)
	out.File = &agent.HookFile{
		Root:   rootCursor,
		Path:   path,
		Merge:  func(b []byte) ([]byte, error) { return editHooks(b, want, true) },
		Remove: func(b []byte) ([]byte, error) { return editHooks(b, want, false) },
		Has:    func(b []byte) bool { return hasHooks(b, want) },
		Runs:   func(b []byte) (string, bool) { return agent.NoticeHookProgram(b, id) },
	}
	if h.Facts().OS == "windows" {
		out.Reason = "hopsesh's Grok Build hooks are not built for Windows yet"
	} else if !agent.HookVersionAtLeast(in.Version, hookFloor) {
		out.Reason = agent.NeedsVersion("Grok Build", in.Version, hookFloor)
	}
	return out
}

func parseHooksDoc(b []byte) (map[string]any, map[string][]json.RawMessage, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return map[string]any{"version": 1}, map[string][]json.RawMessage{}, nil
	}
	var root map[string]any
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, nil, errors.New("hooks.json is not valid JSON")
	}
	if root == nil {
		return nil, nil, errors.New("hooks.json must be a JSON object")
	}
	if _, ok := root["version"]; !ok {
		root["version"] = 1
	}
	hooks := map[string][]json.RawMessage{}
	if rawHooks, ok := root["hooks"]; ok && rawHooks != nil {
		hb, err := json.Marshal(rawHooks)
		if err != nil {
			return nil, nil, err
		}
		if err := json.Unmarshal(hb, &hooks); err != nil {
			return nil, nil, errors.New("hooks.json \"hooks\" must be an object of arrays")
		}
	}
	return root, hooks, nil
}

func editHooks(b []byte, want map[string]hookEntry, install bool) ([]byte, error) {
	root, hooks, err := parseHooksDoc(b)
	if err != nil {
		return nil, err
	}
	changed := false
	for event, list := range hooks {
		var kept []json.RawMessage
		target, hasTarget := want[event]
		for _, raw := range list {
			var e hookEntry
			if json.Unmarshal(raw, &e) == nil {
				if install && isOwnHookCommand(e.Command) {
					changed = true
					continue
				}
				if !install && hasTarget && reflect.DeepEqual(e, target) {
					changed = true
					continue
				}
			}
			kept = append(kept, raw)
		}
		if len(kept) == 0 {
			delete(hooks, event)
		} else {
			hooks[event] = kept
		}
	}
	if !install && !changed {
		return b, nil
	}
	if install {
		for event, entry := range want {
			eb, err := json.Marshal(entry)
			if err != nil {
				return nil, err
			}
			hooks[event] = append(hooks[event], eb)
		}
	}
	root["hooks"] = hooks
	out, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

func hasHooks(b []byte, want map[string]hookEntry) bool {
	_, hooks, err := parseHooksDoc(b)
	if err != nil {
		return false
	}
	for event, target := range want {
		found := false
		for _, raw := range hooks[event] {
			var e hookEntry
			if json.Unmarshal(raw, &e) == nil && reflect.DeepEqual(e, target) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// HookTrust reports whether Grok Build runs hopsesh's hooks without prompting.
func (*Module) HookTrust(_ context.Context, h agent.Host, in agent.Install, _ []string) agent.HookTrust {
	path := hooksFile(h, in)
	if path == "" {
		return agent.HookTrust{State: agent.HookUnknown, Detail: "Grok Build's hooks folder is not known."}
	}
	b, err := h.FS().ReadFile(path, 1<<20)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return agent.HookTrust{State: agent.HookMissing, Detail: "Grok Build hooks.json does not exist yet.", Fix: "Install hopsesh's hooks."}
		}
		return agent.HookTrust{State: agent.HookUnknown, Detail: "cannot read Grok Build hooks.json: " + err.Error()}
	}
	if _, ok := agent.NoticeHookProgram(b, id); !ok {
		return agent.HookTrust{State: agent.HookMissing, Detail: "Grok Build hooks.json has no hopsesh notice hook.", Fix: "Install hopsesh's hooks again."}
	}
	return agent.HookTrust{State: agent.HookTrusted, Detail: "Grok Build runs the hooks in ~/.cursor/hooks.json without asking first."}
}

type hookCall struct {
	ConversationID string          `json:"conversation_id"`
	Prompt         *string         `json:"prompt"`
	ToolName       string          `json:"tool_name"`
	ToolInput      json.RawMessage `json:"tool_input"`
	CWD            string          `json:"cwd"`
}

// DecodeNoticeHook translates Grok Build's beforeSubmitPrompt / preToolUse payloads.
func (*Module) DecodeNoticeHook(raw []byte) (agent.NoticeHookCall, bool) {
	var c hookCall
	if json.Unmarshal(raw, &c) != nil || c.ConversationID == "" {
		return agent.NoticeHookCall{}, false
	}
	if c.ToolName != "" {
		call := agent.NoticeHookCall{
			Session: c.ConversationID,
			Event:   "PreToolUse",
			Tool:    c.ToolName,
		}
		if strings.EqualFold(c.ToolName, "Shell") || strings.EqualFold(c.ToolName, "Bash") {
			var args struct {
				Command string `json:"command"`
			}
			if json.Unmarshal(c.ToolInput, &args) == nil {
				call.Command = args.Command
			}
		}
		return call, true
	}
	if c.Prompt != nil {
		return agent.NoticeHookCall{
			Session: c.ConversationID,
			Event:   "UserPromptSubmit",
		}, true
	}
	return agent.NoticeHookCall{}, false
}

// EncodeNoticeHook formats hopsesh's response in Grok Build's hook JSON protocol.
func (*Module) EncodeNoticeHook(call agent.NoticeHookCall, a agent.NoticeHookAnswer) []byte {
	if call.Event == "PreToolUse" {
		type preOut struct {
			Permission        string `json:"permission"`
			UserMessage       string `json:"user_message,omitempty"`
			AdditionalContext string `json:"additional_context,omitempty"`
		}
		var out preOut
		switch {
		case a.Block && a.Text != "":
			out = preOut{Permission: "deny", UserMessage: a.Text, AdditionalContext: a.Text}
		case a.Decision == agent.RuleAllow:
			out = preOut{Permission: "allow"}
		case a.Decision == agent.RuleAsk:
			out = preOut{Permission: "ask", UserMessage: "hopsesh's approval rules ask before this command runs."}
		default:
			return nil
		}
		b, _ := json.Marshal(out)
		return b
	}
	if a.Text == "" {
		return nil
	}
	type promptOut struct {
		Continue          bool   `json:"continue"`
		UserMessage       string `json:"user_message,omitempty"`
		AdditionalContext string `json:"additional_context,omitempty"`
	}
	out := promptOut{Continue: !a.Block, AdditionalContext: a.Text}
	if a.Block {
		out.UserMessage = a.Text
	}
	b, _ := json.Marshal(out)
	return b
}
