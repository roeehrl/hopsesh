package antigravity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"reflect"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Antigravity reads command hooks from {gemini}/config/hooks.json, shared by agy and the
// desktop app: a JSON object of named hook sets, each with "enabled" and its events (agy
// 1.5.30's built-in docs, agy-customizations/docs/hooks.md; decision D7). hopsesh owns one
// set, "hopsesh", and leaves every other key as it is. Its command is hopsesh's notice
// hook, which speaks Antigravity's JSON (NoticeHookProtocol):
//   - SessionStart (a new conversation; agy -r runs none) and PreInvocation before a turn's
//     first model call add hopsesh's notice for the model (a copy moved elsewhere, or
//     blocked), as a system message that stays in the conversation;
//   - PreToolUse refuses every tool call of a conversation whose copy moved elsewhere
//     ({"decision":"deny"}: user hooks fail open, so a refusal is an answer, never an exit
//     status), and otherwise applies hopsesh's approval rules to run_command calls
//     ("allow", or "force_ask" for the commands that always ask).

var (
	_ agent.MovementHookIntegrator = (*Module)(nil)
	_ agent.NoticeHookProtocol     = (*Module)(nil)
	_ agent.HookTrustReporter      = (*Module)(nil)
)

// hookSet is hopsesh's key in hooks.json.
const hookSet = "hopsesh"

// hookDir is the folder of the gemini root hooks.json is in.
const hookDir = "config"

// hookFloor is the oldest agy whose hooks hopsesh relies on: from 1.5.25 a user
// PreToolUse hook that fails (a timeout, no answer) lets the call go on instead of
// refusing every tool call, and from 1.5.27 a deny is honoured on every tool (before, it
// was silently allowed on tools without static permission resources). Checked on 1.5.30.
const hookFloor = "1.5.27"

// hookTimeout bounds one hook call (seconds), as Claude Code's and Codex's hooks are.
const hookTimeout = 5

// hookEvidence is where the contract comes from.
const hookEvidence = "agy 1.5.30's built-in docs (agy-customizations/docs/hooks.md)"

// hooksFile is {gemini}/config/hooks.json.
func hooksFile(h agent.Host, in agent.Install) string {
	root := in.Root(rootGemini)
	if root == "" {
		return ""
	}
	return h.Path().Join(root, hookDir, "hooks.json")
}

// rulesFile holds hopsesh's approval rules, which its hook applies to run_command calls:
// in hopsesh's own folder of the gemini root (beside its conversation files), not in
// config/, which Antigravity reads.
func rulesFile(h agent.Host, in agent.Install) string {
	root := in.Root(rootGemini)
	if root == "" {
		return ""
	}
	return h.Path().Join(root, "hopsesh", string(id), "rules.json")
}

// MovementHooks is hopsesh's set in hooks.json: one command for SessionStart, PreInvocation
// and every tool's PreToolUse (matcher "*").
func (m *Module) MovementHooks(h agent.Host, in agent.Install, bin string, args ...string) agent.HookIntegration {
	out := agent.HookIntegration{Evidence: hookEvidence}
	path := hooksFile(h, in)
	if path == "" {
		out.Reason = "Antigravity's folder is not known"
		return out
	}
	if rules := rulesFile(h, in); rules != "" {
		args = append(append([]string(nil), args...), "--rules", rules)
	}
	command, err := agent.NoticeHookCommand(bin, id, in.ProfileID(), args...)
	if err != nil {
		out.Reason = err.Error()
		return out
	}
	set := hookEntry(command)
	out.File = &agent.HookFile{Root: rootGemini, Dir: hookDir, Path: path,
		Merge:  func(b []byte) ([]byte, error) { return editHooks(b, set, true) },
		Remove: func(b []byte) ([]byte, error) { return editHooks(b, set, false) },
		Has: func(b []byte) bool {
			have, ok, err := ownSet(b)
			return err == nil && ok && sameHookSet(have, set)
		},
		Runs: func(b []byte) (string, bool) {
			have, ok, err := ownSet(b)
			if err != nil || !ok {
				return "", false
			}
			return agent.NoticeHookProgram(have, id)
		},
	}
	switch b, err := h.FS().ReadFile(path, 1<<20); {
	case err == nil:
		if have, ok, err := ownSet(b); err != nil {
			out.DisabledReason = "cannot read Antigravity's hooks.json: " + err.Error()
		} else if ok && setDisabled(have) {
			out.DisabledReason = `Antigravity's hooks.json turns the hopsesh hooks off ("enabled": false in its "hopsesh" set); set it to true to deliver notices`
		}
	case !errors.Is(err, fs.ErrNotExist):
		out.DisabledReason = "cannot read Antigravity's hooks.json"
	}
	switch {
	case h.Facts().OS == "windows":
		// agy runs a hook with cmd /c there; hopsesh's quoted command is for sh.
		out.Reason = "hopsesh's Antigravity hooks are not built for Windows yet"
	case !agent.HookVersionAtLeast(in.Version, hookFloor):
		out.Reason = agent.NeedsVersion("agy", in.Version, hookFloor)
	}
	return out
}

// hookHandler is one command handler.
type hookHandler struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

// hookGroup is a tool event's handlers for the tools its matcher (a regular expression,
// or "*" for every tool) names.
type hookGroup struct {
	Matcher string        `json:"matcher"`
	Hooks   []hookHandler `json:"hooks"`
}

// hookEntry is hopsesh's set: SessionStart and PreInvocation take their handlers as a
// flat list, PreToolUse in a matcher group.
func hookEntry(command string) []byte {
	handler := hookHandler{Type: "command", Command: command, Timeout: hookTimeout}
	b, _ := marshalJSON(struct {
		Enabled       bool          `json:"enabled"`
		SessionStart  []hookHandler `json:"SessionStart"`
		PreInvocation []hookHandler `json:"PreInvocation"`
		PreToolUse    []hookGroup   `json:"PreToolUse"`
	}{true, []hookHandler{handler}, []hookHandler{handler}, []hookGroup{{Matcher: "*", Hooks: []hookHandler{handler}}}})
	return b
}

// parseHooks reads hooks.json: a JSON object (empty when there is no file).
func parseHooks(b []byte) (map[string]json.RawMessage, error) {
	doc := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(b)) == 0 {
		return doc, nil
	}
	if err := json.Unmarshal(b, &doc); err != nil || doc == nil {
		return nil, errors.New("hooks.json must be a JSON object of hook sets; not changing it")
	}
	return doc, nil
}

// ownSet is hopsesh's set in hooks.json, if there is one.
func ownSet(b []byte) (json.RawMessage, bool, error) {
	doc, err := parseHooks(b)
	if err != nil {
		return nil, false, err
	}
	set, ok := doc[hookSet]
	return set, ok, nil
}

// setDisabled reports whether a set says "enabled": false.
func setDisabled(set json.RawMessage) bool {
	var s struct {
		Enabled *bool `json:"enabled"`
	}
	return json.Unmarshal(set, &s) == nil && s.Enabled != nil && !*s.Enabled
}

// sameHookSet reports whether have is want, but for its "enabled" switch, which is the
// person's: hopsesh keeps it.
func sameHookSet(have, want json.RawMessage) bool {
	a, b := decodeJSON(have), decodeJSON(want)
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if !aok || !bok {
		return false
	}
	delete(am, "enabled")
	delete(bm, "enabled")
	return reflect.DeepEqual(am, bm)
}

func decodeJSON(raw []byte) any {
	var v any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return nil
	}
	return v
}

// editHooks puts hopsesh's set in hooks.json (install) or takes it out (remove), and
// leaves every other key. An install replaces whatever the "hopsesh" key held (hopsesh
// owns it) but keeps a set that is turned off off. A removal takes out only the set this
// hopsesh writes, as Claude Code's and Codex's hook edits take out only their own
// handlers: another's (an older command, or one edited) stays, and an install replaces it.
// Unchanged, the file's bytes come back as they are.
func editHooks(b []byte, set json.RawMessage, install bool) ([]byte, error) {
	doc, err := parseHooks(b)
	if err != nil {
		return nil, err
	}
	have, ok := doc[hookSet]
	switch {
	case install && ok && sameHookSet(have, set):
		return b, nil
	case install:
		if ok && setDisabled(have) {
			var m map[string]json.RawMessage
			if err := json.Unmarshal(set, &m); err != nil {
				return nil, err
			}
			m["enabled"] = json.RawMessage("false")
			if set, err = marshalJSON(m); err != nil {
				return nil, err
			}
		}
		doc[hookSet] = set
	case ok && sameHookSet(have, set):
		delete(doc, hookSet)
	default:
		return b, nil
	}
	out, err := marshalJSON(doc)
	if err != nil {
		return nil, err
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, out, "", "  "); err != nil {
		return nil, err
	}
	return append(indented.Bytes(), '\n'), nil
}

// marshalJSON is json.Marshal without HTML escaping (a command may hold & or <).
func marshalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// HookTrust says whether agy runs hopsesh's set. Antigravity asks no one before it runs a
// hook from the global hooks.json (a workspace's hooks need a trusted folder, but hopsesh
// writes none), so an installed set that is turned on runs; one turned off is the
// person's choice, reported as disabled.
func (m *Module) HookTrust(_ context.Context, h agent.Host, in agent.Install, _ []string) agent.HookTrust {
	b, err := h.FS().ReadFile(hooksFile(h, in), 1<<20)
	if err != nil {
		return agent.HookTrust{State: agent.HookUnknown, Detail: "cannot read Antigravity's hooks.json: " + err.Error()}
	}
	set, ok, err := ownSet(b)
	switch {
	case err != nil:
		return agent.HookTrust{State: agent.HookUnknown, Detail: err.Error()}
	case !ok:
		return agent.HookTrust{State: agent.HookMissing, Detail: `Antigravity's hooks.json has no "hopsesh" set.`, Fix: "Install hopsesh's hooks again."}
	case setDisabled(set):
		return agent.HookTrust{State: agent.HookDisabled, Events: []string{"SessionStart", "PreInvocation", "PreToolUse"},
			Detail: `The "hopsesh" set in Antigravity's hooks.json is turned off.`, Fix: `Set "enabled" to true in the "hopsesh" set of ~/.gemini/config/hooks.json.`}
	}
	return agent.HookTrust{State: agent.HookTrusted, Detail: "Antigravity runs the hooks in its hooks.json without asking first."}
}

// hookCall is the JSON Antigravity sends a command hook (camelCase, protojson); only the
// fields hopsesh reads.
type hookCall struct {
	ConversationID     string `json:"conversationId"`
	RootConversationID string `json:"rootConversationId"`
	Event              string `json:"hookEventName"`
	InvocationNum      *int64 `json:"invocationNum"`
	ToolCall           *struct {
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"toolCall"`
}

// toolRunCommand is agy's shell tool; its CommandLine argument is the command it runs.
const toolRunCommand = "run_command"

// DecodeNoticeHook reads a call. A tool call belongs to the conversation the person
// started (a subagent's tool calls are its root's: hopsesh keeps lineage there); a
// subagent's own start and turns get no notice. PreInvocation is read only before a
// turn's first model call (it runs before every one): the notice is the turn's. Every
// other event or call is not answered.
func (*Module) DecodeNoticeHook(raw []byte) (agent.NoticeHookCall, bool) {
	var c hookCall
	if json.Unmarshal(raw, &c) != nil || c.ConversationID == "" {
		return agent.NoticeHookCall{}, false
	}
	subagent := c.RootConversationID != "" && c.RootConversationID != c.ConversationID
	switch c.Event {
	case "SessionStart":
		if subagent {
			return agent.NoticeHookCall{}, false
		}
		return agent.NoticeHookCall{Session: c.ConversationID, Event: "SessionStart"}, true
	case "PreInvocation":
		if subagent || c.InvocationNum != nil && *c.InvocationNum != 0 {
			return agent.NoticeHookCall{}, false
		}
		return agent.NoticeHookCall{Session: c.ConversationID, Event: "UserPromptSubmit"}, true
	case "PreToolUse":
		if c.ToolCall == nil || c.ToolCall.Name == "" {
			return agent.NoticeHookCall{}, false
		}
		call := agent.NoticeHookCall{Session: c.ConversationID, Event: "PreToolUse", Tool: c.ToolCall.Name}
		if c.RootConversationID != "" {
			call.Session = c.RootConversationID
		}
		if c.ToolCall.Name == toolRunCommand {
			var args struct {
				CommandLine string `json:"CommandLine"`
			}
			if json.Unmarshal(c.ToolCall.Args, &args) == nil {
				call.Command = args.CommandLine
			}
		}
		return call, true
	}
	return agent.NoticeHookCall{}, false
}

// EncodeNoticeHook writes the answer in Antigravity's protojson, which it parses strictly
// (an unknown key makes the whole answer invalid). Nothing to say is no output: agy then
// goes on as without the hook (an empty PreToolUse answer would be read as "allow").
func (*Module) EncodeNoticeHook(call agent.NoticeHookCall, a agent.NoticeHookAnswer) []byte {
	type decision struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason,omitempty"`
	}
	if call.Event == "PreToolUse" {
		var d decision
		switch {
		case a.Block && a.Text != "":
			d = decision{"deny", a.Text}
		case a.Decision == agent.RuleAllow:
			d = decision{"allow", "hopsesh's approval rules let this hopsesh command run without asking."}
		case a.Decision == agent.RuleAsk:
			// force_ask, not ask: agy's "ask" defers to its own review, which in its default
			// Auto mode runs the command without asking (V6); force_ask always asks, once,
			// and a run that cannot ask (agy -p) refuses the command.
			d = decision{"force_ask", "hopsesh's approval rules ask before this hopsesh command runs."}
		default:
			return nil
		}
		b, _ := marshalJSON(d)
		return b
	}
	if a.Text == "" {
		return nil
	}
	text := a.Text
	if a.Block {
		text = fmt.Sprintf("hopsesh: %s Every tool call in this conversation is refused until then. Do not try to work around it: tell the user.", a.Text)
	}
	type systemMessage struct {
		SystemMessage string `json:"systemMessage"`
	}
	type step struct {
		SystemMessage systemMessage `json:"systemMessage"`
	}
	b, _ := marshalJSON(struct {
		InjectSteps []step `json:"injectSteps"`
	}{[]step{{systemMessage{text}}}})
	return b
}
