package grok

import (
	"context"
	"encoding/json"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/internal/testkit/fakegrok"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func TestHooksMergeRemoveAndProtocol(t *testing.T) {
	home := t.TempDir()
	h := testHost(t, home)
	mod := New()
	in := agent.Install{
		Agent: id, Version: fakegrok.Version, Present: true, MainRoot: rootGrok,
		Roots: map[string]string{rootGrok: filepath.Join(home, ".grok"), rootCursor: filepath.Join(home, ".cursor")},
	}
	hi := mod.MovementHooks(h, in, "/usr/local/bin/hopsesh")
	if hi.File == nil || (runtime.GOOS != "windows" && hi.Reason != "") || (runtime.GOOS == "windows" && hi.Reason == "") {
		t.Fatalf("unexpected HookIntegration on %s: %+v", runtime.GOOS, hi)
	}
	if !hi.File.In(in, h.Path()) {
		t.Fatalf("hook file %q not inside root %q", hi.File.Path, in.Root(rootCursor))
	}

	existing := []byte(`{"version":1,"hooks":{"stop":[{"command":"./notify.sh"}]}}`)
	merged, err := hi.File.Merge(existing)
	if err != nil {
		t.Fatal(err)
	}
	if !hi.File.Has(merged) {
		t.Fatalf("merged hooks.json missing hopsesh entries:\n%s", merged)
	}
	if !strings.Contains(string(merged), "./notify.sh") {
		t.Fatalf("merged hooks.json dropped unrelated hook:\n%s", merged)
	}
	if prog, ok := hi.File.Runs(merged); !ok || prog != "/usr/local/bin/hopsesh" {
		t.Fatalf("Runs = %q, %v", prog, ok)
	}

	if err := h.FS().WriteFile(hi.File.Path, merged, 0o600); err != nil {
		t.Fatal(err)
	}
	if tr := mod.HookTrust(context.Background(), h, in, nil); tr.State != agent.HookTrusted {
		t.Fatalf("expected HookTrusted, got %+v", tr)
	}

	removed, err := hi.File.Remove(merged)
	if err != nil {
		t.Fatal(err)
	}
	if hi.File.Has(removed) || !strings.Contains(string(removed), "./notify.sh") {
		t.Fatalf("unexpected removed hooks.json:\n%s", removed)
	}

	// Protocol decode/encode.
	call, ok := mod.DecodeNoticeHook([]byte(`{"conversation_id":"s1","prompt":"hello"}`))
	if !ok || call.Event != "UserPromptSubmit" || call.Session != "s1" {
		t.Fatalf("bad prompt decode: %+v %v", call, ok)
	}
	out := mod.EncodeNoticeHook(call, agent.NoticeHookAnswer{Block: true, Text: "Blocked by hopsesh"})
	var po struct {
		Continue    bool   `json:"continue"`
		UserMessage string `json:"user_message"`
	}
	if json.Unmarshal(out, &po) != nil || po.Continue || po.UserMessage != "Blocked by hopsesh" {
		t.Fatalf("bad prompt encode: %s", out)
	}

	tcall, ok := mod.DecodeNoticeHook([]byte(`{"conversation_id":"s1","tool_name":"Shell","tool_input":{"command":"hopsesh ls"}}`))
	if !ok || tcall.Event != "PreToolUse" || tcall.Command != "hopsesh ls" {
		t.Fatalf("bad tool decode: %+v %v", tcall, ok)
	}
	tout := mod.EncodeNoticeHook(tcall, agent.NoticeHookAnswer{Decision: agent.RuleAllow})
	if !strings.Contains(string(tout), `"permission":"allow"`) {
		t.Fatalf("bad allow encode: %s", tout)
	}
	toutAsk := mod.EncodeNoticeHook(tcall, agent.NoticeHookAnswer{Decision: agent.RuleAsk})
	if !strings.Contains(string(toutAsk), `"permission":"ask"`) {
		t.Fatalf("bad ask encode: %s", toutAsk)
	}

	// Integration places skill in ~/.agents/skills and rules under {grok}/hopsesh/grok/rules.json.
	ig := mod.Integration(h, in)
	if !strings.HasSuffix(filepath.ToSlash(ig.SkillDir), "/.agents/skills") {
		t.Fatalf("unexpected SkillDir: %q", ig.SkillDir)
	}
	if ig.Rules == nil || !strings.HasSuffix(filepath.ToSlash(ig.Rules.Path), "/.grok/hopsesh/grok/rules.json") {
		t.Fatalf("unexpected Rules: %+v", ig.Rules)
	}
}
