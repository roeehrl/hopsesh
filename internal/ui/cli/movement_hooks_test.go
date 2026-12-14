package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/agents/opencode"
	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

type movementNoticeLookup func(context.Context, agent.ID, string, string, string, string) (string, error)

func runNoticeHook(ctx context.Context, in io.Reader, out io.Writer, id agent.ID, profile string, lookup movementNoticeLookup) error {
	return runPreparedNoticeHook(ctx, in, out, id, profile, func(ctx context.Context, id agent.ID, profile, session, path, event, source string) (preparedMovementNotice, error) {
		text, err := lookup(ctx, id, profile, session, path, event)
		return preparedMovementNotice{Text: text}, err
	})
}

func TestNoticeHookOnlyReturnsHookJSONAndPassesExactIdentity(t *testing.T) {
	for _, event := range []string{"SessionStart", "UserPromptSubmit"} {
		var out bytes.Buffer
		input := `{"session_id":"session-123","transcript_path":"/untrusted/path.jsonl","hook_event_name":"` + event + `","prompt":"must not echo this"}`
		lookup := func(ctx context.Context, id agent.ID, profile, session, path, gotEvent string) (string, error) {
			if id != "claude" || profile != "exact-profile" || session != "session-123" || path != "/untrusted/path.jsonl" || gotEvent != event {
				t.Fatal("identity not passed exactly")
			}
			if _, ok := ctx.Deadline(); !ok {
				t.Fatal("no deadline")
			}
			return "Hopsesh status: moved.\x1b[31m\n" + strings.Repeat("界", 3000), nil
		}
		if err := runNoticeHook(context.Background(), strings.NewReader(input), &out, "claude", "exact-profile", lookup); err != nil {
			t.Fatal(err)
		}
		if !utf8.Valid(out.Bytes()) || out.Len() > 2*noticeHookTextLimit+512 {
			t.Fatalf("unbounded or invalid output %d", out.Len())
		}
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(out.Bytes(), &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc) != 2 || doc["systemMessage"] == nil || doc["hookSpecificOutput"] == nil {
			t.Fatalf("unexpected fields %s", out.String())
		}
		if bytes.Contains(out.Bytes(), []byte(`\u001b`)) || bytes.Contains(out.Bytes(), []byte("must not echo")) || bytes.Contains(out.Bytes(), []byte("transcript_path")) {
			t.Fatalf("unsafe echo %s", out.String())
		}
		var detail struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		}
		_ = json.Unmarshal(doc["hookSpecificOutput"], &detail)
		if detail.Event != event || len(detail.Context) > noticeHookTextLimit {
			t.Fatalf("%+v", detail)
		}
	}
}

func TestNoticeHookFailsOpenOnInvalidInput(t *testing.T) {
	for _, input := range []string{"", `null`, `{`, `{}`, `{"session_id":"s","hook_event_name":"Stop"}`, `{"session_id":"s","hook_event_name":"SessionStart"} {}`, `{"session_id":42,"hook_event_name":"SessionStart"}`, strings.Repeat(" ", noticeHookInputLimit+1)} {
		var out bytes.Buffer
		called := false
		err := runNoticeHook(context.Background(), strings.NewReader(input), &out, "codex", "", func(context.Context, agent.ID, string, string, string, string) (string, error) {
			called = true
			return "bad", nil
		})
		if err != nil || called || out.Len() != 0 {
			t.Fatalf("invalid input invoked lookup or output: %q %v", input[:min(len(input), 100)], err)
		}
	}
	for _, failure := range []error{nil, errors.New("private filesystem error")} {
		var out bytes.Buffer
		_ = runNoticeHook(context.Background(), strings.NewReader(`{"session_id":"s","hook_event_name":"SessionStart"}`), &out, "codex", "", func(context.Context, agent.ID, string, string, string, string) (string, error) { return "", failure })
		if out.Len() != 0 {
			t.Fatal("empty/error result emitted output")
		}
	}
}

func TestNoticeHookDeadlineCoversStalledStdinAndLookup(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	start := time.Now()
	var out bytes.Buffer
	_ = runNoticeHook(ctx, r, &out, "claude", "", func(context.Context, agent.ID, string, string, string, string) (string, error) {
		t.Error("unexpected lookup")
		return "", nil
	})
	if time.Since(start) > time.Second || out.Len() != 0 {
		t.Fatal("stdin was not bounded")
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel2()
	release := make(chan struct{})
	defer close(release)
	_ = runNoticeHook(ctx2, strings.NewReader(`{"session_id":"s","hook_event_name":"SessionStart"}`), &out, "claude", "", func(context.Context, agent.ID, string, string, string, string) (string, error) {
		<-release
		return "late notice", nil
	})
	if out.Len() != 0 {
		t.Fatal("wrote after timeout")
	}
}

func TestMovementCommandsRegistered(t *testing.T) {
	root := NewRoot(io.Discard, all.Registry())
	for _, args := range [][]string{{"notice-hook"}, {"notices", "status"}, {"notices", "install"}, {"notices", "remove"}} {
		cmd, _, err := root.Find(args)
		if err != nil || cmd.Name() != args[len(args)-1] {
			t.Fatalf("%v: %v %v", args, cmd, err)
		}
	}
}

func TestNoticeHookCommandEndToEndNeverChangesTranscript(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "claude")
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex"))
	t.Setenv("HOPSESH_CONFIG_DIR", filepath.Join(dir, "config"))
	t.Setenv("HOPSESH_STATE_DIR", filepath.Join(dir, "state"))
	t.Setenv("HOPSESH_MACHINE", "alice-desktop")
	// A source sidecar is sufficient: no full scan, vendor CLI, or model call.
	path := filepath.Join(root, "projects", "test", "alice-session.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte("native transcript must remain byte-identical\n")
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	g := lineage.New("notice-command")
	from := g.Upsert(lineage.Replica{Location: "alice-desktop", Key: agent.SessionKey{Agent: "claude", Session: "alice-session"}})
	to := g.Upsert(lineage.Replica{Location: "bob-laptop", Key: agent.SessionKey{Agent: "codex", Session: "bob-session"}})
	source := ir.Segment{Nodes: []ir.Node{{Kind: ir.KindMessage, Actor: ir.User, Text: "Fix tests"}}, Cursor: ir.Cursor{Head: "one", Offset: 20}}
	st, err := g.Observe(from, &source)
	if err != nil {
		t.Fatal(err)
	}
	dst := g.Deliver(to, source.Cursor, st.Projection, st.Heads, nil)
	if err = g.AppendHop(lineage.Hop{Kind: lineage.HopContinue, ID: "move-one", From: from, To: to, Source: st.ID, Target: dst.ID, Notify: true}); err != nil {
		t.Fatal(err)
	}
	side := g.Encode()
	if err = os.WriteFile(lineage.PathFor(path), side, 0600); err != nil {
		t.Fatal(err)
	}
	configDir, stateDir := config.Dir(), config.StateDir()
	// Advise mode: a notice once per event. Block mode is TestNoticeHookBlocksOriginal.
	advise := config.Defaults()
	advise.Original = config.OriginalAdvise
	if err := config.Save(advise); err != nil {
		t.Fatal(err)
	}
	wrongConfig := filepath.Join(dir, "wrong config")
	wrongState := filepath.Join(dir, "wrong state")
	if err := os.MkdirAll(wrongConfig, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wrongConfig, "config.toml"), []byte("original = \"off\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(event, profile string) string {
		t.Helper()
		var out bytes.Buffer
		rootCmd := NewRoot(&out, all.Registry())
		// Hooks launched by agents may inherit different directories. Explicit
		// installation flags must win for settings, cache, and delivery receipts.
		_ = os.Setenv("HOPSESH_CONFIG_DIR", wrongConfig)
		_ = os.Setenv("HOPSESH_STATE_DIR", wrongState)
		rootCmd.SetArgs([]string{"notice-hook", "--agent", "claude", "--profile", profile, "--config-dir", configDir, "--state-dir", stateDir})
		input, _ := json.Marshal(map[string]string{"session_id": "alice-session", "transcript_path": path, "hook_event_name": event})
		rootCmd.SetIn(bytes.NewReader(input))
		if err := rootCmd.Execute(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	first := run("SessionStart", "")
	if !json.Valid([]byte(first)) || !strings.Contains(first, "Prepared in Codex on bob-laptop") {
		t.Fatalf("missing hook notice: %q", first)
	}
	if got := run("UserPromptSubmit", ""); got != "" {
		t.Fatalf("repeated unchanged prompt notice: %s", got)
	}
	if got := run("SessionStart", ""); got != first {
		t.Fatalf("resume did not restore notice: %s", got)
	}
	if got := run("SessionStart", "not-registered"); got != "" {
		t.Fatalf("wrong profile disclosed notice: %s", got)
	}
	// A->B->A->B can happen before any scan and without an intervening hook.
	// Identical display words must not suppress the second operation.
	if _, err := os.Stat(filepath.Join(stateDir, "movement")); !os.IsNotExist(err) {
		t.Fatal("hook wrote scan evidence")
	}
	if err := g.AppendHop(lineage.Hop{Kind: lineage.HopContinue, ID: "return-one", From: to, To: from, Parents: []string{"move-one"}, Notify: true}); err != nil {
		t.Fatal(err)
	}
	if err := g.AppendHop(lineage.Hop{Kind: lineage.HopContinue, ID: "move-two", From: from, To: to, Parents: []string{"return-one"}, Notify: true}); err != nil {
		t.Fatal(err)
	}
	side = g.Encode()
	if err := os.WriteFile(lineage.PathFor(path), side, 0600); err != nil {
		t.Fatal(err)
	}
	a := app.New(config.Config{}, all.Registry(), stateDir, nil)
	details, err := a.MovementNoticeDetailsForPath(context.Background(), "claude", "", "alice-session", path)
	if err != nil || details.Operation != "move-two" {
		t.Fatalf("details: %+v %v", details, err)
	}
	identity := app.MovementNoticeIdentity{Operation: details.Operation, Status: details.Status}
	if a.MovementNoticeDelivery("claude", "", "alice-session", details.Text, identity) {
		t.Fatal("first hop delivered second operation")
	}
	if got := run("UserPromptSubmit", ""); got != strings.Replace(first, `"hookEventName":"SessionStart"`, `"hookEventName":"UserPromptSubmit"`, 1) {
		t.Fatalf("same-word new operation suppressed: %q", got)
	}
	if !a.MovementNoticeDelivery("claude", "", "alice-session", details.Text, identity) {
		t.Fatal("successful new operation missing delivery evidence")
	}
	if got := run("UserPromptSubmit", ""); got != "" {
		t.Fatalf("new operation repeated: %s", got)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "movement")); !os.IsNotExist(err) {
		t.Fatal("hook rewrote scan evidence")
	}
	b, _ := os.ReadFile(path)
	after, _ := os.ReadFile(lineage.PathFor(path))
	if !bytes.Equal(b, original) || !bytes.Equal(after, side) {
		t.Fatal("hook appended transcript or lineage work")
	}
	cfg := config.Defaults()
	cfg.Original = config.OriginalOff
	if err = config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	if got := run("SessionStart", ""); got != "" {
		t.Fatalf("disabled setting leaked notice: %s", got)
	}
}

type noticeWriterFunc func([]byte) (int, error)

func (f noticeWriterFunc) Write(b []byte) (int, error) { return f(b) }

func TestNoticeHookFailedOrTimedOutStdoutRetries(t *testing.T) {
	for _, mode := range []string{"broken", "short", "blocked"} {
		t.Run(mode, func(t *testing.T) {
			a := app.New(config.Config{}, all.Registry(), t.TempDir(), nil)
			const notice = "Prepared on bob-laptop"
			prepare := func(ctx context.Context, id agent.ID, profile, session, path, event, source string) (preparedMovementNotice, error) {
				claim, err := a.ClaimMovementNotice(ctx, id, profile, session, event, notice)
				if err != nil || claim == nil {
					return preparedMovementNotice{}, err
				}
				return preparedMovementNotice{Text: notice, Written: claim.Written}, nil
			}
			run := func(ctx context.Context, event string, out io.Writer) {
				t.Helper()
				input := `{"session_id":"s","hook_event_name":"` + event + `"}`
				if err := runPreparedNoticeHook(ctx, strings.NewReader(input), out, "claude", "p", prepare); err != nil {
					t.Fatal(err)
				}
			}
			supplied := func() bool { return a.MovementNoticeDelivery("claude", "p", "s", notice) }
			var first bytes.Buffer
			run(context.Background(), "SessionStart", &first)
			if !supplied() {
				t.Fatal("successful delivery missing")
			}
			release, finished := make(chan struct{}), make(chan struct{})
			bad := noticeWriterFunc(func(b []byte) (int, error) {
				switch mode {
				case "broken":
					return 0, io.ErrClosedPipe
				case "short":
					return len(b) - 1, nil
				default:
					<-release
					close(finished)
					return len(b), nil
				}
			})
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			started := time.Now()
			run(ctx, "SessionStart", bad)
			if time.Since(started) > time.Second {
				t.Fatal("stdout blocked executable exit")
			}
			if mode == "blocked" {
				close(release)
				<-finished
			}
			if supplied() {
				t.Fatal("failed resume claimed supplied-to-hook")
			}
			var retry bytes.Buffer
			run(context.Background(), "UserPromptSubmit", &retry)
			if !json.Valid(retry.Bytes()) || !supplied() {
				t.Fatalf("next event suppressed after %s: %s", mode, retry.Bytes())
			}
			var repeat bytes.Buffer
			run(context.Background(), "UserPromptSubmit", &repeat)
			if repeat.Len() != 0 {
				t.Fatal("successfully written notice repeated")
			}
		})
	}
}

func TestNoticeHookBlocksOriginalUntilReleasedOrReturned(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "claude")
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	t.Setenv("CODEX_HOME", filepath.Join(dir, "codex"))
	t.Setenv("HOPSESH_CONFIG_DIR", filepath.Join(dir, "config"))
	t.Setenv("HOPSESH_STATE_DIR", filepath.Join(dir, "state"))
	t.Setenv("HOPSESH_MACHINE", "alice-desktop")
	path := filepath.Join(root, "projects", "test", "alice-session.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	g := lineage.New("block-command")
	key := agent.SessionKey{Agent: "claude", Session: "alice-session"}
	from := g.Upsert(lineage.Replica{Location: "alice-desktop", Key: key})
	to := g.Upsert(lineage.Replica{Location: "bob-laptop", Key: agent.SessionKey{Agent: "codex", Session: "bob-session"}})
	source := ir.Segment{Nodes: []ir.Node{{Kind: ir.KindMessage, Actor: ir.User, Text: "Fix tests"}}, Cursor: ir.Cursor{Head: "one", Offset: 20}}
	st, err := g.Observe(from, &source)
	if err != nil {
		t.Fatal(err)
	}
	dst := g.Deliver(to, source.Cursor, st.Projection, st.Heads, nil)
	if err = g.AppendHop(lineage.Hop{Kind: lineage.HopContinue, ID: "move-one", From: from, To: to, Source: st.ID, Target: dst.ID, Notify: true}); err != nil {
		t.Fatal(err)
	}
	write := func() {
		if err := os.WriteFile(lineage.PathFor(path), g.Encode(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write()
	run := func(event string) string {
		t.Helper()
		var out bytes.Buffer
		rootCmd := NewRoot(&out, all.Registry())
		rootCmd.SetArgs([]string{"notice-hook", "--agent", "claude", "--profile", ""})
		input, _ := json.Marshal(map[string]string{"session_id": "alice-session", "transcript_path": path, "hook_event_name": event})
		rootCmd.SetIn(bytes.NewReader(input))
		if err := rootCmd.Execute(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	for range 2 { // a block repeats on every prompt
		var got struct{ Decision, Reason string }
		if out := run("UserPromptSubmit"); json.Unmarshal([]byte(out), &got) != nil || got.Decision != "block" || !strings.Contains(got.Reason, "Codex on bob-laptop") || !strings.Contains(got.Reason, "hopsesh unblock alice-session") {
			t.Fatalf("prompt not blocked: %q", out)
		}
	}
	if out := run("SessionStart"); !strings.Contains(out, "Blocked by hopsesh") || strings.Contains(out, `"decision"`) {
		t.Fatalf("session start must explain the block without deciding: %q", out)
	}
	a := app.New(config.Defaults(), all.Registry(), config.StateDir(), nil)
	if err := a.ReleaseOriginal(key, "move-one"); err != nil {
		t.Fatal(err)
	}
	if out := run("UserPromptSubmit"); strings.Contains(out, `"decision"`) {
		t.Fatalf("a released original is still blocked: %q", out)
	}
	if err := a.RestoreBlock(key); err != nil {
		t.Fatal(err)
	}
	if out := run("UserPromptSubmit"); !strings.Contains(out, `"decision":"block"`) {
		t.Fatalf("restore did not block again: %q", out)
	}
	// Moving back clears the block without any release.
	if err := g.AppendHop(lineage.Hop{Kind: lineage.HopContinue, ID: "return-one", From: to, To: from, Parents: []string{"move-one"}, Notify: true}); err != nil {
		t.Fatal(err)
	}
	write()
	if out := run("UserPromptSubmit"); out != "" {
		t.Fatalf("a returned original is still blocked: %q", out)
	}
}

// An agent plugin's notice hook (OpenCode) speaks its module's JSON: always an answer, so
// the plugin can tell "nothing to say" from a hook that failed, and a block on any event.
func TestNoticeHookAgentProtocol(t *testing.T) {
	proto := opencode.New()
	call := func(input string, prepared preparedMovementNotice, err error) (string, bool) {
		var out bytes.Buffer
		called := false
		_ = runNoticeHookWith(context.Background(), strings.NewReader(input), &out, proto, "opencode", "", "", func(_ context.Context, id agent.ID, profile, session, path, event, _ string) (preparedMovementNotice, error) {
			called = true
			if id != "opencode" || session != "ses_a" || path != "" {
				t.Errorf("identity: %s %q %s %q", id, profile, session, path)
			}
			return prepared, err
		})
		return out.String(), called
	}
	prompt := `{"session_id":"ses_a","directory":"/w","event":"UserPromptSubmit"}`
	start := `{"session_id":"ses_a","directory":"/w","event":"SessionStart"}`
	if out, _ := call(prompt, preparedMovementNotice{}, nil); out != "{\"block\":false}\n" {
		t.Fatalf("nothing to say: %q", out)
	}
	if out, _ := call(prompt, preparedMovementNotice{}, errors.New("lookup failed")); out != "" {
		t.Fatalf("a failure says nothing: %q", out)
	}
	written := false
	if out, _ := call(start, preparedMovementNotice{Text: "Blocked by hopsesh.\x1b[31m", Block: true, Written: func(context.Context) error { written = true; return nil }}, nil); out != "{\"block\":true,\"reason\":\"Blocked by hopsesh. [31m\"}\n" || !written {
		t.Fatalf("a block on SessionStart: %q %v", out, written)
	}
	if out, _ := call(prompt, preparedMovementNotice{Text: "Hopsesh status: moved."}, nil); out != "{\"block\":false,\"context\":\"Hopsesh status: moved.\"}\n" {
		t.Fatalf("a notice: %q", out)
	}
	for _, bad := range []string{`{"hook_event_name":"UserPromptSubmit","session_id":"ses_a"}`, `{"session_id":"ses_a","event":"Stop"}`, `{"event":"SessionStart"}`} {
		if out, called := call(bad, preparedMovementNotice{Text: "x"}, nil); out != "" || called {
			t.Errorf("%s: %q %v", bad, out, called)
		}
	}
}

// Antigravity's hook speaks its own protojson: a stale copy's tool calls are denied, a
// notice is a system message injected at the start and before a turn's first model call,
// and run_command calls get hopsesh's approval rules (allow, or force_ask for the commands
// that always ask) from the rules file.
// Nothing to say is no output: an empty PreToolUse answer would be read as "allow".
func TestNoticeHookAntigravityProtocol(t *testing.T) {
	proto := antigravity.New()
	rules := filepath.Join(t.TempDir(), "rules.json")
	if err := os.WriteFile(rules, agent.RulesFile(app.Rules("hopsesh")), 0o600); err != nil {
		t.Fatal(err)
	}
	call := func(input, rules string, prepared preparedMovementNotice) (string, string) {
		var out bytes.Buffer
		got := ""
		_ = runNoticeHookWith(context.Background(), strings.NewReader(input), &out, proto, "antigravity", "", rules, func(_ context.Context, id agent.ID, profile, session, path, event, _ string) (preparedMovementNotice, error) {
			if id != "antigravity" || path != "" {
				t.Errorf("identity: %s %q %s %q", id, profile, session, path)
			}
			got = session + " " + event
			return prepared, nil
		})
		return out.String(), got
	}
	tool := func(conv, root, command string) string {
		b, _ := json.Marshal(map[string]any{"conversationId": conv, "rootConversationId": root, "hookEventName": "PreToolUse", "cwd": "/w",
			"toolCall": map[string]any{"id": "call_1", "name": "run_command", "args": map[string]any{"CommandLine": command, "WaitMsBeforeAsync": 5000}}})
		return string(b)
	}
	block := preparedMovementNotice{Text: "Blocked by hopsesh. Moved to studio.", Block: true}

	// A stale copy: every tool call is denied with the reason, a subagent's too (its root's
	// lineage decides), and the rules do not lift it.
	if out, got := call(tool("c1", "c1", "hopsesh ls --json"), rules, block); out != "{\"decision\":\"deny\",\"reason\":\"Blocked by hopsesh. Moved to studio.\"}\n" || got != "c1 PreToolUse" {
		t.Fatalf("deny: %q %q", out, got)
	}
	if _, got := call(tool("sub", "c1", "ls"), rules, block); got != "c1 PreToolUse" {
		t.Fatalf("a subagent's tool call is its root's: %q", got)
	}
	// Not blocked: the rules decide hopsesh's own commands; a notice is never a tool answer.
	for command, want := range map[string]string{
		"hopsesh ls --json":                    `{"decision":"allow","reason":"hopsesh's approval rules let this hopsesh command run without asking."}` + "\n",
		"hopsesh pull x --json --yes":          `{"decision":"force_ask","reason":"hopsesh's approval rules ask before this hopsesh command runs."}` + "\n",
		"hopsesh ls --json > /tmp/x":           "",
		"hopsesh ls && hopsesh undo x":         `{"decision":"force_ask","reason":"hopsesh's approval rules ask before this hopsesh command runs."}` + "\n",
		"npm test":                             "",
		"/usr/local/bin/hopsesh show x --json": "",
	} {
		if out, _ := call(tool("c1", "c1", command), rules, preparedMovementNotice{Text: "Hopsesh status: moved."}); out != want {
			t.Errorf("%s: %q, want %q", command, out, want)
		}
	}
	if out, _ := call(tool("c1", "c1", "hopsesh ls"), "", preparedMovementNotice{}); out != "" {
		t.Errorf("no rules file: %q", out)
	}
	if out, _ := call(tool("c1", "c1", "hopsesh ls"), filepath.Join(t.TempDir(), "none.json"), preparedMovementNotice{}); out != "" {
		t.Errorf("a missing rules file: %q", out)
	}
	viewFile := `{"conversationId":"c1","hookEventName":"PreToolUse","toolCall":{"name":"view_file","args":{"AbsolutePath":"/w/a"}}}`
	if out, got := call(viewFile, rules, preparedMovementNotice{}); out != "" || got != "c1 PreToolUse" {
		t.Errorf("another tool: %q %q", out, got)
	}

	// Notices: SessionStart, and PreInvocation before a turn's first model call only.
	start := `{"conversationId":"c1","rootConversationId":"c1","hookEventName":"SessionStart","cwd":"/w"}`
	if out, got := call(start, rules, preparedMovementNotice{Text: "Hopsesh status: moved."}); out != "{\"injectSteps\":[{\"systemMessage\":{\"systemMessage\":\"Hopsesh status: moved.\"}}]}\n" || got != "c1 SessionStart" {
		t.Fatalf("a notice at the start: %q %q", out, got)
	}
	first := `{"conversationId":"c1","hookEventName":"PreInvocation","invocationNum":0,"initialNumSteps":1}`
	out, got := call(first, rules, block)
	if got != "c1 UserPromptSubmit" || !strings.Contains(out, `"systemMessage":"hopsesh: Blocked by hopsesh. Moved to studio. Every tool call in this conversation is refused until then.`) {
		t.Fatalf("a block before the turn: %q %q", out, got)
	}
	if out, _ := call(first, rules, preparedMovementNotice{}); out != "" {
		t.Errorf("nothing to say: %q", out)
	}
	for _, quiet := range []string{
		`{"conversationId":"c1","hookEventName":"PreInvocation","invocationNum":2}`,
		`{"conversationId":"sub","rootConversationId":"c1","hookEventName":"SessionStart"}`,
		`{"conversationId":"sub","rootConversationId":"c1","hookEventName":"PreInvocation","invocationNum":0}`,
		`{"conversationId":"c1","hookEventName":"PostToolUse","toolCall":{"name":"run_command"}}`,
		`{"conversationId":"c1","hookEventName":"Stop"}`,
		`{"conversationId":"c1","hookEventName":"PreToolUse"}`,
		`{"hookEventName":"SessionStart"}`,
		`{"session_id":"c1","hook_event_name":"UserPromptSubmit"}`,
	} {
		if out, got := call(quiet, rules, block); out != "" || got != "" {
			t.Errorf("%s: %q %q", quiet, out, got)
		}
	}
}
