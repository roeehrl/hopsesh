package claude

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
)

type desktopHost struct {
	agent.Host
	facts agent.Facts
}

func (h desktopHost) Facts() agent.Facts { return h.facts }

func TestDesktopGatesAndExactSession(t *testing.T) {
	for _, tc := range []struct{ name, os, arch, version, root, why string }{
		{"mac", "darwin", "arm64", "2.1.289", "", ""},
		{"windows", "windows", "amd64", "2.1.285", "", ""},
		{"linux", "linux", "amd64", "2.1.289", "", "macOS or Windows"},
		{"windows-arm", "windows", "arm64", "2.1.289", "", "macOS or Windows"},
		{"old", "darwin", "arm64", "2.1.284", "", "2.1.285"},
		{"unknown", "darwin", "arm64", "", "", "2.1.285"},
		{"alternate-root", "darwin", "arm64", "2.1.289", "/home/alice/second", "account root"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := agenttest.NewFakeHost("/home/alice")
			f := base.Facts()
			f.OS, f.Arch = tc.os, tc.arch
			f.Binaries = map[string]agent.BinaryFact{"claude": {Path: "/test/claude", Version: tc.version}}
			f.Env = map[string]string{"CLAUDE_CONFIG_DIR": tc.root}
			m := New()
			in, err := m.Detect(context.Background(), desktopHost{base, f})
			if err != nil {
				t.Fatal(err)
			}
			key := agent.SessionKey{Agent: id, Session: s1}
			o := agent.ResumeOptions{App: true}
			err = m.CheckApp(in, key, o)
			if tc.why != "" {
				if err == nil || !strings.Contains(err.Error(), tc.why) {
					t.Fatalf("gate: %v", err)
				}
				if c := m.Resume(in, key, agent.Placement{}, o); len(c.Argv) > 0 {
					t.Fatal("unsupported desktop fell back to a launch", c)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			c := m.Resume(in, key, agent.Placement{CWD: "/project"}, o)
			if !reflect.DeepEqual(c.Argv, []string{"/test/claude", "--desktop", "--resume", s1}) || !c.Wait || !c.TTY || c.Dir != "/project" {
				t.Fatalf("launch: %+v", c)
			}
			for _, bad := range []agent.ResumeOptions{{App: true, Fork: true}, {App: true, Prompt: "continue"}, {App: true, RemoteControl: true}} {
				if m.CheckApp(in, key, bad) == nil {
					t.Fatal("ignored conflicting options")
				}
			}
			for _, sid := range []agent.SessionID{"", "title", "../../x", "x?prompt=send"} {
				key.Session = sid
				if m.CheckApp(in, key, o) == nil {
					t.Fatal("accepted non-UUID", sid)
				}
			}
			key.Session = s1
			in.Profile = &agent.RuntimeProfile{ID: "other", Default: false}
			if m.CheckApp(in, key, o) == nil {
				t.Fatal("accepted nondefault account")
			}
		})
	}
}

func TestDesktopFocusRequiresCurrentAppOwnershipAndVerifiedBundle(t *testing.T) {
	base := agenttest.NewFakeHost("/home/alice")
	f := base.Facts()
	f.OS, f.Arch = "darwin", "arm64"
	f.Binaries = map[string]agent.BinaryFact{"claude": {Path: "/test/claude", Version: "2.1.289"}}
	h := desktopHost{base, f}
	key := agent.SessionKey{Agent: id, Session: s1}
	o := agent.ResumeOptions{App: true, AppRunning: true}
	m := New()
	for _, tc := range []struct {
		bundle, version string
		ok              bool
	}{
		{"com.example.other", "2.19675.1", false},
		{"com.anthropic.claudefordesktop", "2.110.0", false},
		{"com.anthropic.claudefordesktop", "", false},
		{"com.anthropic.claudefordesktop", "2.19675.1", true},
	} {
		if err := base.FS().WriteFile("/Applications/Claude.app/Contents/Info.plist", []byte(`<plist><dict><key>CFBundleIdentifier</key><string>`+tc.bundle+`</string><key>CFBundleShortVersionString</key><string>`+tc.version+`</string></dict></plist>`), 0600); err != nil {
			t.Fatal(err)
		}
		in, err := m.Detect(context.Background(), h)
		if err != nil {
			t.Fatal(err)
		}
		if err = m.CheckApp(in, key, o); (err == nil) != tc.ok {
			t.Fatalf("bundle %s version %s: %v", tc.bundle, tc.version, err)
		}
		if !tc.ok {
			continue
		}
		c := m.Resume(in, key, agent.Placement{}, o)
		want := []string{"/usr/bin/open", "-a", "/Applications/Claude.app", "claude://resume?session=" + s1}
		if !reflect.DeepEqual(c.Argv, want) || !c.Wait || c.TTY {
			t.Fatalf("focus: %+v", c)
		}
		// A saved/ended session must still use the supported CLI with ownership checks.
		o.AppRunning = false
		c = m.Resume(in, key, agent.Placement{}, o)
		o.AppRunning = true
		if !c.TTY || len(c.Argv) != 4 || c.Argv[1] != "--desktop" {
			t.Fatalf("bypassed CLI checks: %+v", c)
		}
	}
}

// Claude desktop's own sign-in is read from its last known account id and its session
// index's organization folder; its token caches are never part of the answer.
func TestDesktopAccountIsItsOwnSignIn(t *testing.T) {
	base := agenttest.NewFakeHost("/Users/alice")
	f := base.Facts()
	f.OS, f.Arch = "darwin", "arm64"
	f.Binaries = map[string]agent.BinaryFact{"claude": {Path: "/test/claude", Version: "2.1.299"}}
	f.Env = map[string]string{"CLAUDE_CONFIG_DIR": ""}
	now := time.Now()
	base.Put("/Applications/Claude.app/Contents/Info.plist", []byte(`<key>CFBundleIdentifier</key><string>com.anthropic.claudefordesktop</string><key>CFBundleShortVersionString</key><string>2.31226.1</string>`), now)
	const acct, oldOrg, org = "eb49ab91-6e1e-4066-8188-55844f05f186", "11111111-1111-4111-8111-111111111111", "ccd0bf80-f6e6-4528-a58b-efc868608732"
	dir := "/Users/alice/Library/Application Support/Claude"
	base.Put(dir+"/config.json", []byte(`{"lastKnownAccountUuid":"`+acct+`","oauth:tokenCacheV2":"secret"}`), now)
	base.Put(dir+"/claude-code-sessions/"+acct+"/"+oldOrg+"/local_a.json", []byte(`{}`), now.Add(-time.Hour))
	base.Put(dir+"/claude-code-sessions/"+acct+"/"+org+"/local_b.json", []byte(`{}`), now)
	in, err := New().Detect(context.Background(), desktopHost{base, f})
	if err != nil {
		t.Fatal(err)
	}
	got := in.DesktopAccount
	if got == nil || got.Person != personKey(acct) || got.Source != "claude-desktop" {
		t.Fatalf("desktop account: %+v", got)
	}
	if got.Key != accountKey(org) && got.Key != accountKey(oldOrg) {
		t.Fatalf("organization not taken from the session index: %+v", got)
	}
	if b, _ := json.Marshal(in); strings.Contains(string(b), "secret") {
		t.Fatal("a token cache leaked into the install")
	}
}

func TestListLinksDesktopSideSessions(t *testing.T) {
	base := agenttest.NewFakeHost("/Users/alice")
	f := base.Facts()
	f.OS, f.Arch = "darwin", "arm64"
	f.Binaries = map[string]agent.BinaryFact{"claude": {Path: "/test/claude", Version: "2.1.299"}}
	f.Env = map[string]string{"CLAUDE_CONFIG_DIR": ""}
	now := time.Now()
	const (
		coordID    = "11111111-1111-4111-8111-111111111111"
		side1ID    = "22222222-2222-4222-8222-222222222222"
		side2ID    = "33333333-3333-4333-8333-333333333333"
		userForkID = "44444444-4444-4444-8444-444444444444"
	)
	for _, tc := range []struct {
		sid, cwd, prompt string
	}{
		{coordID, "/work/course-dash", "Coordinator task"},
		{side1ID, "/work/inaction", "Side session one"},
		{side2ID, "/work/inaction", "Side session two"},
		{userForkID, "/work/course-dash", "Manual fork"},
	} {
		proj := "/Users/alice/.claude/projects/" + strings.ReplaceAll(tc.cwd, "/", "-") + "/" + tc.sid + ".jsonl"
		body := `{"type":"user","uuid":"u1","timestamp":"2026-10-01T10:00:00Z","cwd":"` + tc.cwd + `","sessionId":"` + tc.sid + `","message":{"role":"user","content":"` + tc.prompt + `"}}` + "\n" +
			`{"type":"assistant","uuid":"a1","parentUuid":"u1","timestamp":"2026-10-01T10:00:01Z","cwd":"` + tc.cwd + `","sessionId":"` + tc.sid + `","message":{"role":"assistant","content":[{"type":"text","text":"Working."}]}}` + "\n"
		base.Put(proj, []byte(body), now)
	}
	sessDir := "/Users/alice/Library/Application Support/Claude/claude-code-sessions/acct/org"
	base.Put(sessDir+"/local_coord.json", []byte(`{"sessionId":"local_coord","cliSessionId":"`+coordID+`","title":"InAction","postTurnSummary":{"status_category":"blocked","status_detail":"waiting","needs_action":"choose a branch"}}`), now)
	base.Put(sessDir+"/local_s1.json", []byte(`{"sessionId":"local_s1","cliSessionId":"`+side1ID+`","title":"Side 1","spawnedFrom":{"sessionId":"local_coord","sideSession":true,"userFork":false},"postTurnSummary":{"status_category":"blocked","status_detail":"waiting","needs_action":"choose a branch"}}`), now)
	base.Put(sessDir+"/local_s2.json", []byte(`{"sessionId":"local_s2","cliSessionId":"`+side2ID+`","title":"Side 2","spawnedFrom":{"sessionId":"local_coord","sideSession":true,"userFork":false},"postTurnSummary":{"status_category":"blocked","status_detail":"waiting","needs_action":"choose a branch"}}`), now)
	base.Put(sessDir+"/local_f1.json", []byte(`{"sessionId":"local_f1","cliSessionId":"`+userForkID+`","title":"Fork 1","spawnedFrom":{"sessionId":"local_coord","sideSession":false,"userFork":true}}`), now)

	m := New()
	hHost := desktopHost{base, f}
	in, err := m.Detect(context.Background(), hHost)
	if err != nil {
		t.Fatal(err)
	}
	h := agent.Confine(hHost, m.Spec(), in)
	ls, err := m.List(context.Background(), h, in)
	if err != nil {
		t.Fatal(err)
	}
	by := map[agent.SessionID]agent.Summary{}
	for _, s := range ls.Sessions {
		by[s.Key.Session] = s
	}
	if by[coordID].Subagents != 2 {
		t.Fatalf("coord Subagents = %d, want 2 (side1+side2 only)", by[coordID].Subagents)
	}
	for _, cid := range []agent.SessionID{side1ID, side2ID} {
		if by[cid].ParentSession != coordID {
			t.Fatalf("%s ParentSession = %q, want %q", cid, by[cid].ParentSession, coordID)
		}
		if by[cid].NativeParent != "" {
			t.Fatalf("%s unexpectedly set NativeParent = %q", cid, by[cid].NativeParent)
		}
		if _, err := m.VerifyNativeFork(context.Background(), h, in, by[coordID], by[cid]); !errors.Is(err, agent.ErrDiverged) {
			t.Fatalf("%s VerifyNativeFork = %v, want ErrDiverged", cid, err)
		}
	}
}
