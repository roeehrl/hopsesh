package antigravity

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
)

// windowsHost is a fake machine that says it runs Windows.
type windowsHost struct{ *agenttest.FakeHost }

func (w windowsHost) Facts() agent.Facts {
	f := w.FakeHost.Facts()
	f.OS = "windows"
	return f
}

func hookInstall(version string) (*agenttest.FakeHost, agent.Install) {
	fh := agenttest.NewFakeHost(home)
	return fh, agent.Install{Version: version, Roots: map[string]string{rootGemini: gemini}, MainRoot: rootGemini}
}

const hooksPath = gemini + "/config/hooks.json"

// hopsesh's set in {gemini}/config/hooks.json: its one command (with the rules file) for
// SessionStart, PreInvocation and every tool's PreToolUse; the other sets and keys stay as
// they are; an install is idempotent and a removal takes out only this hopsesh's set.
func TestHooksFile(t *testing.T) {
	fh, in := hookInstall("1.5.30")
	m := New()
	bin := "/opt/hop sesh/hopsesh"
	hi := m.MovementHooks(fh, in, bin, "--config-dir", "/c", "--state-dir", "/s")
	f := hi.File
	if hi.Reason != "" || hi.DisabledReason != "" || f == nil || hi.Dir != nil {
		t.Fatalf("the hook: %+v", hi)
	}
	if f.Path != hooksPath || f.Root != rootGemini || f.Dir != "config" || !f.In(in, fh.Path()) {
		t.Fatalf("the file: %+v", f)
	}
	b, err := f.Merge(nil)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]struct {
		Enabled       bool `json:"enabled"`
		SessionStart  []hookHandler
		PreInvocation []hookHandler
		PreToolUse    []hookGroup
	}
	if err := json.Unmarshal(b, &doc); err != nil || len(doc) != 1 {
		t.Fatalf("%s: %v", b, err)
	}
	set := doc[hookSet]
	want := `'/opt/hop sesh/hopsesh' notice-hook --agent 'antigravity' --profile '' '--config-dir' '/c' '--state-dir' '/s' '--rules' '` + gemini + `/hopsesh/antigravity/rules.json'`
	if !set.Enabled || len(set.SessionStart) != 1 || len(set.PreInvocation) != 1 || len(set.PreToolUse) != 1 ||
		set.SessionStart[0] != (hookHandler{"command", want, 5}) || set.PreInvocation[0] != set.SessionStart[0] ||
		set.PreToolUse[0].Matcher != "*" || len(set.PreToolUse[0].Hooks) != 1 || set.PreToolUse[0].Hooks[0] != set.SessionStart[0] {
		t.Fatalf("the set: %s", b)
	}
	if !f.Has(b) {
		t.Fatal("the installed set is not recognised")
	}
	if prog, ok := f.Runs(b); !ok || prog != bin {
		t.Fatalf("runs: %q %v", prog, ok)
	}
	if again, err := f.Merge(b); err != nil || string(again) != string(b) {
		t.Fatalf("a second install changed the file: %s %v", again, err)
	}

	// Other sets and keys are kept, in place of their own; hopsesh's goes beside them.
	theirs := []byte(`{"lint":{"PostToolUse":[{"matcher":"run_command","hooks":[{"command":"./lint.sh","timeout":10}]}]},"big":{"n":12345678901234567890}}`)
	merged, err := f.Merge(theirs)
	if err != nil || !f.Has(merged) || !strings.Contains(string(merged), `"command": "./lint.sh"`) || !strings.Contains(string(merged), "12345678901234567890") {
		t.Fatalf("merged: %s %v", merged, err)
	}
	removed, err := f.Remove(merged)
	if err != nil || f.Has(removed) || strings.Contains(string(removed), hookSet) {
		t.Fatalf("removed: %s %v", removed, err)
	}
	var keep map[string]json.RawMessage
	if json.Unmarshal(removed, &keep) != nil || len(keep) != 2 {
		t.Fatalf("other sets lost: %s", removed)
	}
	if same, err := f.Remove(theirs); err != nil || string(same) != string(theirs) {
		t.Fatalf("a removal without hopsesh's set changed the file: %s %v", same, err)
	}
	if empty, err := f.Remove(b); err != nil || strings.TrimSpace(string(empty)) != "{}" {
		t.Fatalf("removing the only set: %q %v", empty, err)
	}

	// Another hopsesh's set (another program, or edited) is not this one: an install
	// replaces it, a removal leaves it.
	other := m.MovementHooks(fh, in, "/usr/bin/hopsesh").File
	ob, _ := other.Merge(theirs)
	if f.Has(ob) {
		t.Fatal("another hopsesh's set reads as this one's")
	}
	if prog, ok := f.Runs(ob); !ok || prog != "/usr/bin/hopsesh" {
		t.Fatalf("another's program: %q %v", prog, ok)
	}
	if left, _ := f.Remove(ob); string(left) != string(ob) {
		t.Fatalf("another hopsesh's set was removed: %s", left)
	}
	if replaced, err := f.Merge(ob); err != nil || !f.Has(replaced) || other.Has(replaced) {
		t.Fatalf("replaced: %s %v", replaced, err)
	}

	for _, bad := range []string{"[]", "nope", `"x"`} {
		if _, err := f.Merge([]byte(bad)); err == nil {
			t.Errorf("%s merged", bad)
		}
		if f.Has([]byte(bad)) {
			t.Errorf("%s has the hook", bad)
		}
	}
}

// A set the person turned off stays off: an install keeps "enabled": false, the hook
// reports why nothing is delivered, and HookTrust says it is disabled.
func TestHooksTurnedOff(t *testing.T) {
	fh, in := hookInstall("1.5.30")
	m := New()
	f := m.MovementHooks(fh, in, "/bin/hopsesh").File
	b, _ := f.Merge(nil)
	off := strings.Replace(string(b), `"enabled": true`, `"enabled": false`, 1)
	if off == string(b) {
		t.Fatalf("no enabled switch: %s", b)
	}
	if !f.Has([]byte(off)) {
		t.Fatal("a set turned off is not installed")
	}
	if again, _ := f.Merge([]byte(off)); string(again) != off {
		t.Fatalf("an install turned it on: %s", again)
	}
	if rm, _ := f.Remove([]byte(off)); strings.Contains(string(rm), hookSet) {
		t.Fatalf("a set turned off was not removed: %s", rm)
	}
	// An older hopsesh's set that was turned off is replaced, and stays off.
	older, _ := m.MovementHooks(fh, in, "/old/hopsesh").File.Merge(nil)
	olderOff := strings.Replace(string(older), `"enabled": true`, `"enabled": false`, 1)
	if next, _ := f.Merge([]byte(olderOff)); !f.Has(next) || !strings.Contains(string(next), `"enabled": false`) {
		t.Fatalf("replacing a set turned off: %s", next)
	}

	fh.Put(hooksPath, []byte(off), time.Now())
	if hi := m.MovementHooks(fh, in, "/bin/hopsesh"); !strings.Contains(hi.DisabledReason, `"enabled": false`) || hi.Reason != "" {
		t.Fatalf("disabled: %+v", hi)
	}
	if tr := m.HookTrust(context.Background(), fh, in, nil); tr.State != agent.HookDisabled || tr.Fix == "" {
		t.Fatalf("trust: %+v", tr)
	}
	fh.Put(hooksPath, b, time.Now())
	if hi := m.MovementHooks(fh, in, "/bin/hopsesh"); hi.DisabledReason != "" {
		t.Fatalf("enabled: %+v", hi)
	}
	if tr := m.HookTrust(context.Background(), fh, in, nil); tr.State != agent.HookTrusted {
		t.Fatalf("trust: %+v", tr)
	}
	fh.Put(hooksPath, []byte(`{"lint":{}}`), time.Now())
	if tr := m.HookTrust(context.Background(), fh, in, nil); tr.State != agent.HookMissing {
		t.Fatalf("trust without the set: %+v", tr)
	}
	fh.Put(hooksPath, []byte(`[`), time.Now())
	if hi := m.MovementHooks(fh, in, "/bin/hopsesh"); hi.DisabledReason == "" {
		t.Fatalf("an unreadable file: %+v", hi)
	}
}

// The hook needs agy 1.5.27 (user PreToolUse hooks fail open, and a deny holds on every
// tool), and is not built for Windows; the file contract stays for a removal.
func TestHooksSupported(t *testing.T) {
	m := New()
	for version, ok := range map[string]bool{"1.5.30": true, "1.5.27": true, "1.5.26": false, "1.4.11": false, "": false, "2.0.0": false} {
		fh, in := hookInstall(version)
		hi := m.MovementHooks(fh, in, "/bin/hopsesh")
		if (hi.Reason == "") != ok || hi.File == nil {
			t.Errorf("%q: %+v", version, hi)
		}
	}
	fh, in := hookInstall("1.5.30")
	if hi := m.MovementHooks(windowsHost{fh}, in, "/bin/hopsesh"); !strings.Contains(hi.Reason, "Windows") || hi.File == nil {
		t.Errorf("windows: %+v", hi)
	}
	if hi := m.MovementHooks(fh, agent.Install{Version: "1.5.30"}, "/bin/hopsesh"); hi.Reason == "" || hi.File != nil {
		t.Errorf("no folder: %+v", hi)
	}
	if hi := m.MovementHooks(fh, in, ""); hi.Reason == "" || hi.File != nil {
		t.Errorf("no program: %+v", hi)
	}
}

// The skill goes in ~/.agents/skills, and the approval rules in a file hopsesh owns,
// which the hook reads.
func TestIntegration(t *testing.T) {
	fh, in := hookInstall("1.5.30")
	ig := New().Integration(fh, in)
	if ig.SkillDir != home+"/.agents/skills" || ig.Rules == nil || ig.Rules.Path != gemini+"/hopsesh/antigravity/rules.json" || !ig.Rules.Owned {
		t.Fatalf("integration: %+v", ig)
	}
	r := agent.Rules{Bin: "hopsesh", Allow: [][]string{{"ls"}}, Ask: [][]string{{"pull"}}}
	back, err := agent.ParseRulesFile(ig.Rules.Render(r))
	if err != nil || back.Decide("hopsesh ls") != agent.RuleAllow || back.Decide("hopsesh pull x") != agent.RuleAsk {
		t.Fatalf("rules: %+v %v", back, err)
	}
}

// Antigravity's hook JSON, as agy 1.5.30 sends it (the shape seen in the sandbox, V6).
func TestNoticeHookJSON(t *testing.T) {
	m := New()
	for raw, want := range map[string]agent.NoticeHookCall{
		`{"conversationId":"c1","rootConversationId":"c1","hookEventName":"SessionStart","cwd":"/w","workspacePaths":["/w"],"transcriptPath":"/g/brain/c1/.system_generated/logs/transcript_full.jsonl"}`: {Session: "c1", Event: "SessionStart"},
		`{"conversationId":"c1","hookEventName":"SessionStart"}`:                                                                                                  {Session: "c1", Event: "SessionStart"},
		`{"conversationId":"c1","rootConversationId":"c1","hookEventName":"PreInvocation","invocationNum":0}`:                                                     {Session: "c1", Event: "UserPromptSubmit"},
		`{"conversationId":"c1","hookEventName":"PreInvocation"}`:                                                                                                 {Session: "c1", Event: "UserPromptSubmit"},
		`{"conversationId":"c1","hookEventName":"PreToolUse","toolCall":{"id":"t","name":"run_command","args":{"CommandLine":"ls -l","WaitMsBeforeAsync":5000}}}`: {Session: "c1", Event: "PreToolUse", Tool: "run_command", Command: "ls -l"},
		`{"conversationId":"s","rootConversationId":"c1","hookEventName":"PreToolUse","toolCall":{"name":"view_file","args":{"AbsolutePath":"/w/a"}}}`:            {Session: "c1", Event: "PreToolUse", Tool: "view_file"},
		`{"conversationId":"c1","hookEventName":"PreToolUse","toolCall":{"name":"run_command","args":{"CommandLine":7}}}`:                                         {Session: "c1", Event: "PreToolUse", Tool: "run_command"},
	} {
		got, ok := m.DecodeNoticeHook([]byte(raw))
		if !ok || got != want {
			t.Errorf("%s: %+v %v", raw, got, ok)
		}
	}
	for _, raw := range []string{
		`{"conversationId":"c1","hookEventName":"PreInvocation","invocationNum":1}`,
		`{"conversationId":"s","rootConversationId":"c1","hookEventName":"SessionStart"}`,
		`{"conversationId":"c1","hookEventName":"PostToolUse","toolCall":{"name":"run_command"}}`,
		`{"conversationId":"c1","hookEventName":"PostInvocation","invocationNum":0}`,
		`{"conversationId":"c1","hookEventName":"Stop"}`,
		`{"conversationId":"c1","hookEventName":"PreToolUse"}`,
		`{"conversationId":"c1","hookEventName":"PreToolUse","toolCall":{"name":""}}`,
		`{"hookEventName":"SessionStart"}`,
		`{"session_id":"c1","hook_event_name":"SessionStart"}`,
		`[`,
	} {
		if got, ok := m.DecodeNoticeHook([]byte(raw)); ok {
			t.Errorf("%s answered: %+v", raw, got)
		}
	}

	tool := agent.NoticeHookCall{Session: "c1", Event: "PreToolUse", Tool: "run_command", Command: "hopsesh ls"}
	for a, want := range map[agent.NoticeHookAnswer]string{
		{Text: "Blocked by hopsesh.", Block: true}:                            `{"decision":"deny","reason":"Blocked by hopsesh."}`,
		{Text: "Blocked by hopsesh.", Block: true, Decision: agent.RuleAllow}: `{"decision":"deny","reason":"Blocked by hopsesh."}`,
		{Decision: agent.RuleAllow}:                                           `{"decision":"allow","reason":"hopsesh's approval rules let this hopsesh command run without asking."}`,
		{Decision: agent.RuleAsk}:                                             `{"decision":"force_ask","reason":"hopsesh's approval rules ask before this hopsesh command runs."}`,
		{}:                                                                    "",
		{Text: "Hopsesh status: moved."}:                                      "",
	} {
		if got := string(m.EncodeNoticeHook(tool, a)); got != want {
			t.Errorf("%+v: %s, want %s", a, got, want)
		}
	}
	start := agent.NoticeHookCall{Session: "c1", Event: "SessionStart"}
	if got := string(m.EncodeNoticeHook(start, agent.NoticeHookAnswer{Text: `Moved to "studio" <here> & there.`})); got != `{"injectSteps":[{"systemMessage":{"systemMessage":"Moved to \"studio\" <here> & there."}}]}` {
		t.Errorf("a notice: %s", got)
	}
	if got := string(m.EncodeNoticeHook(start, agent.NoticeHookAnswer{})); got != "" {
		t.Errorf("nothing: %s", got)
	}
	turn := agent.NoticeHookCall{Session: "c1", Event: "UserPromptSubmit"}
	got := string(m.EncodeNoticeHook(turn, agent.NoticeHookAnswer{Text: "Blocked by hopsesh. Moved.", Block: true}))
	var out struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal([]byte(got), &out); err != nil || len(out.InjectSteps) != 1 ||
		out.InjectSteps[0].SystemMessage.SystemMessage != "hopsesh: Blocked by hopsesh. Moved. Every tool call in this conversation is refused until then. Do not try to work around it: tell the user." {
		t.Errorf("a block before a turn: %s %v", got, err)
	}
}
