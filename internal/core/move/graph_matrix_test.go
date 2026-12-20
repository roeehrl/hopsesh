package move

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/agents/claude"
	"github.com/roeehrl/hopsesh/agents/codex"
	"github.com/roeehrl/hopsesh/agents/grok"
	"github.com/roeehrl/hopsesh/agents/opencode"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/testkit/fakegrok"
	"github.com/roeehrl/hopsesh/internal/testkit/fakeopencode"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func TestMain(m *testing.M) {
	os.Setenv("HOPSESH_APP_RUNTIMES", "off")
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "opencode" {
		wd, _ := os.Getwd()
		os.Exit(fakeopencode.Main(fakeopencode.Proc{
			Args:   os.Args[1:],
			Dir:    wd,
			Stdin:  os.Stdin,
			Stdout: os.Stdout,
			Stderr: os.Stderr,
		}))
	}
	os.Exit(m.Run())
}

type matrixSide struct {
	kind    string
	machine *host.Machine
	module  agent.Module
	install agent.Install
	repo    string
	home    string
}

func setupOpenCodeShim(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("opencode stand-in shim requires symlink support")
	}
	binDir := filepath.Join(t.TempDir(), "bin")
	if err := os.MkdirAll(binDir, 0o700); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ocPath := filepath.Join(binDir, "opencode")
	if err := os.Symlink(self, ocPath); err != nil {
		t.Fatal(err)
	}
	return binDir
}

func unsetRealAgentEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"CLAUDE_CONFIG_DIR", "CODEX_HOME", "HOPSESH_ANTIGRAVITY_GEMINI_DIR",
		"XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME",
		"OPENCODE_CONFIG_DIR", "OPENCODE_DB",
		"GROK_HOME", "HOPSESH_GROK_HOME", "HOPSESH_GROK_CONFIG_DIR",
	} {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
	t.Setenv("HOPSESH_APP_RUNTIMES", "off")
	t.Setenv("FAKE_OPENCODE_SERVICE", "stopped")
}

func realTempDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		return r
	}
	return dir
}

func newMatrixSide(t *testing.T, baseFacts host.Facts, kind, machineName, binDir string, seed bool) (matrixSide, agent.Summary) {
	t.Helper()
	ctx := context.Background()
	homeDir := realTempDir(t)
	repo := filepath.Join(homeDir, "git", "demo")
	for _, d := range []string{
		repo,
		filepath.Join(homeDir, ".claude", "projects"),
		filepath.Join(homeDir, ".codex", "sessions"),
		filepath.Join(homeDir, ".gemini", "antigravity-cli", "conversations"),
		filepath.Join(homeDir, ".local", "share", "opencode"),
		filepath.Join(homeDir, ".local", "state", "opencode"),
		filepath.Join(homeDir, ".config", "opencode"),
		filepath.Join(homeDir, ".grok", "agent-host-daemon", "sessions"),
		filepath.Join(homeDir, ".cursor"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cm, am, cx, oc, gk := claude.New(), antigravity.New(), codex.New(), opencode.New(), grok.New()
	facts := baseFacts
	facts.Home = homeDir
	facts.Endpoint = "ep-" + machineName
	facts.Env = map[string]string{
		"HOME":                           homeDir,
		"USERPROFILE":                    homeDir,
		"PATH":                           binDir + string(os.PathListSeparator) + "/usr/bin:/bin",
		"CLAUDE_CONFIG_DIR":              filepath.Join(homeDir, ".claude"),
		"CODEX_HOME":                     filepath.Join(homeDir, ".codex"),
		"HOPSESH_ANTIGRAVITY_GEMINI_DIR": filepath.Join(homeDir, ".gemini"),
		"XDG_DATA_HOME":                  filepath.Join(homeDir, ".local", "share"),
		"XDG_STATE_HOME":                 filepath.Join(homeDir, ".local", "state"),
		"XDG_CONFIG_HOME":                filepath.Join(homeDir, ".config"),
		"HOPSESH_GROK_HOME":              filepath.Join(homeDir, ".grok"),
		"HOPSESH_GROK_CONFIG_DIR":        filepath.Join(homeDir, ".cursor"),
		"HOPSESH_APP_RUNTIMES":           "off",
		"FAKE_OPENCODE_SERVICE":          "stopped",
	}
	facts.Binaries = map[string]agent.BinaryFact{
		"claude":     {Path: filepath.Join(binDir, "opencode"), Version: "2.1.284 (Claude Code)"},
		"codex":      {Path: filepath.Join(binDir, "opencode"), Version: "codex-cli 0.153.2"},
		"agy":        {Path: filepath.Join(binDir, "opencode"), Version: "1.5.31"},
		"opencode":   {Path: filepath.Join(binDir, "opencode"), Version: "opencode v2.3.0"},
		"grok-build": {Path: filepath.Join(binDir, "opencode"), Version: fakegrok.Version},
	}

	m := &host.Machine{Name: machineName, Local: true, Facts: facts}
	var mod agent.Module
	var in agent.Install
	switch kind {
	case "claude":
		mod = cm
		in = agent.Install{
			Agent: "claude", Present: true, Version: "2.1.284", Binary: facts.Binaries["claude"].Path, MainRoot: "home",
			Roots: map[string]string{"home": facts.Env["CLAUDE_CONFIG_DIR"]},
		}
	case "antigravity":
		mod = am
		in = agent.Install{
			Agent: "antigravity", Present: true, Version: "1.5.31", Binary: facts.Binaries["agy"].Path, MainRoot: "gemini",
			Roots: map[string]string{"gemini": facts.Env["HOPSESH_ANTIGRAVITY_GEMINI_DIR"]},
		}
	case "codex":
		mod = cx
		in = agent.Install{
			Agent: "codex", Present: true, Version: "0.153.2", Binary: facts.Binaries["codex"].Path, MainRoot: "home",
			Roots: map[string]string{"home": facts.Env["CODEX_HOME"]},
		}
	case "opencode":
		mod = oc
		in = agent.Install{
			Agent: "opencode", Present: true, Version: "2.3.0", Binary: facts.Binaries["opencode"].Path, MainRoot: "data",
			Roots: map[string]string{
				"data":   filepath.Join(facts.Env["XDG_DATA_HOME"], "opencode"),
				"state":  filepath.Join(facts.Env["XDG_STATE_HOME"], "opencode"),
				"config": filepath.Join(facts.Env["XDG_CONFIG_HOME"], "opencode"),
			},
		}
	case "grok":
		mod = gk
		in = agent.Install{
			Agent: "grok", Present: true, Version: fakegrok.Version, Binary: facts.Binaries["grok-build"].Path, MainRoot: "grok",
			Roots: map[string]string{
				"grok":   facts.Env["HOPSESH_GROK_HOME"],
				"cursor": facts.Env["HOPSESH_GROK_CONFIG_DIR"],
			},
		}
	default:
		t.Fatalf("unknown agent %q", kind)
	}

	side := matrixSide{kind: kind, machine: m, module: mod, install: in, repo: repo, home: homeDir}
	if !seed {
		return side, agent.Summary{}
	}

	sj, err := journal.New(t.TempDir(), "test", "seed")
	if err != nil {
		t.Fatal(err)
	}
	h, err := m.For(ctx, mod.Spec(), in, sj)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2026, 10, 2, 10, 0, 0, 0, time.UTC)

	rootID := "10000000-0000-4000-8000-000000000010"
	childID := "20000000-0000-4000-8000-000000000020"
	grandID := "30000000-0000-4000-8000-000000000030"
	if kind == "opencode" {
		rootID = string(oc.NewSessionID(in, ts))
		childID = string(oc.NewSessionID(in, ts.Add(time.Second)))
		grandID = string(oc.NewSessionID(in, ts.Add(2*time.Second)))
	}

	note := ir.SharedArtifact{RelPath: "notes/plan.md", Name: "plan.md", Content: []byte("MATRIX-NOTE-TOK\n")}

	if kind == "claude" {
		rootProj := filepath.Join(in.Root("home"), "projects", claude.Slug(repo))
		writeJSON := func(p string, v any) {
			b, _ := json.Marshal(v)
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		writeJSONL := func(p string, recs []map[string]any) {
			var b []byte
			for _, r := range recs {
				lb, _ := json.Marshal(r)
				b = append(b, lb...)
				b = append(b, '\n')
			}
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		writeJSONL(filepath.Join(rootProj, rootID+".jsonl"), []map[string]any{
			{"type": "user", "uuid": "ru1", "parentUuid": nil, "sessionId": rootID, "cwd": repo, "timestamp": "2026-10-02T10:00:00Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Coordinate matrix"}},
			{"type": "assistant", "uuid": "ra1", "parentUuid": "ru1", "sessionId": rootID, "cwd": repo, "timestamp": "2026-10-02T10:00:01Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "MATRIX-ROOT-TOK"}}}},
		})
		writeJSON(filepath.Join(rootProj, rootID, "subagents", "agent-child1.meta.json"), map[string]any{"agentType": "general", "description": "Matrix Child", "spawnDepth": 1})
		writeJSONL(filepath.Join(rootProj, rootID, "subagents", "agent-child1.jsonl"), []map[string]any{
			{"type": "user", "uuid": "cu1", "parentUuid": nil, "sessionId": rootID, "cwd": repo, "timestamp": "2026-10-02T10:00:02Z", "isSidechain": true, "agentId": "child1", "message": map[string]any{"role": "user", "content": "Child task"}},
			{"type": "assistant", "uuid": "ca1", "parentUuid": "cu1", "sessionId": rootID, "cwd": repo, "timestamp": "2026-10-02T10:00:03Z", "isSidechain": true, "agentId": "child1", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "MATRIX-CHILD-TOK"}}}},
		})
		writeJSON(filepath.Join(rootProj, rootID, "subagents", "agent-grand.meta.json"), map[string]any{"agentType": "Explore", "description": "Matrix Grand", "spawnDepth": 2})
		writeJSONL(filepath.Join(rootProj, rootID, "subagents", "agent-grand.jsonl"), []map[string]any{
			{"type": "user", "uuid": "gu1", "parentUuid": nil, "sessionId": rootID, "cwd": repo, "timestamp": "2026-10-02T10:00:04Z", "isSidechain": true, "agentId": "grand", "message": map[string]any{"role": "user", "content": "Grand task"}},
			{"type": "assistant", "uuid": "ga1", "parentUuid": "gu1", "sessionId": rootID, "cwd": repo, "timestamp": "2026-10-02T10:00:05Z", "isSidechain": true, "agentId": "grand", "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "MATRIX-GRAND-TOK"}}}},
		})
		notePath := filepath.Join(in.Root("home"), "hopsesh", "trees", rootID, "notes", "notes", "plan.md")
		_ = os.MkdirAll(filepath.Dir(notePath), 0o755)
		if err := os.WriteFile(notePath, note.Content, 0o600); err != nil {
			t.Fatal(err)
		}
	} else {
		writer := mod.(agent.Writer)
		gw := mod.(agent.GraphWriter)
		if _, err := writer.Write(ctx, h, in, ir.WriteRequest{
			OperationID: "mx-seed-root",
			Mode:        ir.WriteNew,
			SessionID:   rootID,
			Header:      ir.Header{CWD: repo, Title: "Matrix Root", Created: ts},
			Items: []ir.Item{
				{Node: "r1", Role: ir.RoleUser, Text: "Coordinate matrix", Time: ts},
				{Node: "r2", Role: ir.RoleAgent, Text: "MATRIX-ROOT-TOK", Time: ts.Add(time.Second)},
			},
		}); err != nil {
			t.Fatalf("seed root %s: %v", kind, err)
		}
		w1, err := gw.WriteChild(ctx, h, in, ir.WriteRequest{
			OperationID: "mx-seed-child",
			Mode:        ir.WriteNew,
			SessionID:   childID,
			ParentID:    rootID,
			RootID:      rootID,
			RootCWD:     repo,
			Depth:       1,
			Edge:        ir.EdgeSubagent,
			Name:        "worker",
			Role:        "worker",
			TypeName:    "general",
			Header:      ir.Header{CWD: repo, Title: "Matrix Child", Created: ts.Add(time.Second)},
			Items: []ir.Item{
				{Node: "c1", Role: ir.RoleUser, Text: "Child task", Time: ts.Add(time.Second)},
				{Node: "c2", Role: ir.RoleAgent, Text: "MATRIX-CHILD-TOK", Time: ts.Add(2 * time.Second)},
			},
		})
		if err != nil {
			t.Fatalf("seed child %s: %v", kind, err)
		}
		w2, err := gw.WriteChild(ctx, h, in, ir.WriteRequest{
			OperationID: "mx-seed-grand",
			Mode:        ir.WriteNew,
			SessionID:   grandID,
			ParentID:    childID,
			RootID:      rootID,
			RootCWD:     repo,
			Depth:       2,
			Edge:        ir.EdgeSubagent,
			Name:        "grand",
			Role:        "auditor",
			TypeName:    "research",
			Header:      ir.Header{CWD: repo, Title: "Matrix Grand", Created: ts.Add(2 * time.Second)},
			Items: []ir.Item{
				{Node: "g1", Role: ir.RoleUser, Text: "Grand task", Time: ts.Add(2 * time.Second)},
				{Node: "g2", Role: ir.RoleAgent, Text: "MATRIX-GRAND-TOK", Time: ts.Add(3 * time.Second)},
			},
		})
		if err != nil {
			t.Fatalf("seed grand %s: %v", kind, err)
		}
		children := []agent.WrittenChild{
			{SourceID: agent.SessionID(childID), TargetID: agent.SessionID(childID), ParentID: agent.SessionID(rootID), Edge: ir.EdgeSubagent, Name: "worker", Role: "worker", TypeName: "general", CWD: repo, Path: w1.Path, Result: w1},
			{SourceID: agent.SessionID(grandID), TargetID: agent.SessionID(grandID), ParentID: agent.SessionID(childID), Edge: ir.EdgeSubagent, Name: "grand", Role: "auditor", TypeName: "research", CWD: repo, Path: w2.Path, Result: w2},
		}
		if err := gw.FinalizeGraph(ctx, h, in, agent.SessionKey{Agent: mod.Spec().ID, Session: agent.SessionID(rootID)}, children, []ir.SharedArtifact{note}); err != nil {
			t.Fatalf("FinalizeGraph seed %s: %v", kind, err)
		}
	}

	l, err := mod.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range l.Sessions {
		if string(s.Key.Session) == rootID {
			return side, s
		}
	}
	t.Fatalf("seeded root %s missing from %s List (%d sessions)", rootID, kind, len(l.Sessions))
	return matrixSide{}, agent.Summary{}
}

func readMatrixTargetGraph(t *testing.T, tgt matrixSide) ir.SessionGraph {
	t.Helper()
	ctx := context.Background()
	th, err := tgt.machine.For(ctx, tgt.module.Spec(), tgt.install, nil)
	if err != nil {
		t.Fatal(err)
	}
	l, err := tgt.module.List(ctx, th, tgt.install)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Sessions) == 0 {
		t.Fatalf("no sessions on target %s after Apply", tgt.kind)
	}
	var rootSum agent.Summary
	for _, s := range l.Sessions {
		if s.Title == "Matrix Root" || len(l.Sessions) == 1 {
			rootSum = s
			break
		}
	}
	if rootSum.Key.Session == "" {
		rootSum = l.Sessions[0]
	}
	gr := tgt.module.(agent.GraphReader)
	g, err := gr.ReadGraph(ctx, th, tgt.install, rootSum, nil, agent.DefaultGraphOptions())
	if err != nil {
		t.Fatalf("ReadGraph on target %s: %v", tgt.kind, err)
	}
	if err := g.Validate(); err != nil {
		t.Fatalf("invalid graph on target %s: %v", tgt.kind, err)
	}
	return g
}

func TestGraphTransferMatrix5x5(t *testing.T) {
	unsetRealAgentEnv(t)
	binDir := setupOpenCodeShim(t)
	agents := []string{"claude", "antigravity", "codex", "opencode", "grok"}
	ctx := context.Background()
	baseFacts := host.ProbeLocalFast(ctx, []agent.Spec{claude.New().Spec(), antigravity.New().Spec(), codex.New().Spec(), opencode.New().Spec(), grok.New().Spec()})

	for _, srcKind := range agents {
		for _, tgtKind := range agents {
			t.Run(srcKind+"->"+tgtKind, func(t *testing.T) {
				src, srcRoot := newMatrixSide(t, baseFacts, srcKind, "box", binDir, true)
				tgt, _ := newMatrixSide(t, baseFacts, tgtKind, "here", binDir, false)
				stateDir := t.TempDir()

				in := Input{
					Source:  Side{Machine: src.machine, Module: src.module, Install: src.install},
					Session: srcRoot,
					Target:  Side{Machine: tgt.machine, Module: tgt.module, Install: tgt.install},
				}
				p, err := Build(ctx, in, Options{
					ReposDir:  filepath.Join(tgt.home, "git"),
					TargetDir: tgt.repo,
					Worktree:  WorktreeMain,
				})
				if err != nil || len(p.Blockers) > 0 {
					t.Fatalf("Build %s->%s: err=%v blockers=%v", srcKind, tgtKind, err, p.Blockers)
				}
				res, err := Apply(ctx, p, in, Env{StateDir: stateDir})
				if err != nil {
					t.Fatalf("Apply %s->%s: %v", srcKind, tgtKind, err)
				}

				g := readMatrixTargetGraph(t, tgt)
				if len(g.Nodes) != 3 {
					t.Fatalf("%s->%s expected 3 nodes on target, got %d: %+v", srcKind, tgtKind, len(g.Nodes), g.Nodes)
				}
				if srcKind != "claude" && tgtKind != "claude" {
					// Antigravity, Codex, and OpenCode retain depth 2 explicitly.
					if g.Nodes[2].Depth != 2 {
						t.Fatalf("%s->%s expected grandchild at depth 2, got depth %d", srcKind, tgtKind, g.Nodes[2].Depth)
					}
				}

				var allText strings.Builder
				for _, n := range g.Nodes {
					for _, it := range n.Segment.Nodes {
						allText.WriteString(it.Text)
						allText.WriteByte('\n')
					}
				}
				for _, tok := range []string{"MATRIX-ROOT-TOK", "MATRIX-CHILD-TOK", "MATRIX-GRAND-TOK"} {
					if !strings.Contains(allText.String(), tok) {
						t.Fatalf("%s->%s missing token %q on target", srcKind, tgtKind, tok)
					}
				}
				if len(g.Notes) != 1 || !strings.Contains(string(g.Notes[0].Content), "MATRIX-NOTE-TOK") {
					t.Fatalf("%s->%s missing shared note on target: %+v", srcKind, tgtKind, g.Notes)
				}

				// Verify clean Undo on a representative cross-agent transfer into each target (including OpenCode).
				if srcKind != tgtKind && (srcKind == "claude" || (srcKind == "codex" && tgtKind == "claude")) {
					j, err := journal.Load(stateDir, res.Journal)
					if err != nil {
						t.Fatalf("journal.Load: %v", err)
					}
					if err := j.Undo(ctx, reachOf(ctx, p, in), false); err != nil {
						t.Fatalf("Undo %s->%s: %v", srcKind, tgtKind, err)
					}
					th, _ := tgt.machine.For(ctx, tgt.module.Spec(), tgt.install, nil)
					after, err := tgt.module.List(ctx, th, tgt.install)
					if err != nil {
						t.Fatalf("List after Undo: %v", err)
					}
					if len(after.Sessions) != 0 {
						t.Fatalf("%s->%s expected 0 sessions after Undo, got %+v", srcKind, tgtKind, after.Sessions)
					}
				}
			})
		}
	}
}

func TestGraphRoundTripClaudeCodexAndOpenCode(t *testing.T) {
	unsetRealAgentEnv(t)
	binDir := setupOpenCodeShim(t)
	ctx := context.Background()
	baseFacts := host.ProbeLocalFast(ctx, []agent.Spec{claude.New().Spec(), antigravity.New().Spec(), codex.New().Spec(), opencode.New().Spec()})

	// Seed a Claude Desktop coordinator with 2 distinct worktree side-sessions and shared note.
	seedClaude := func(t *testing.T) (side matrixSide, rootSum agent.Summary, rootID, child1ID, child2ID, rootPath, child2Path, deskRootPath string) {
		t.Helper()
		homeDir := realTempDir(t)
		claudeDir := filepath.Join(homeDir, ".claude")
		deskDir := filepath.Join(homeDir, "Library", "Application Support", "Claude")
		acctDir := filepath.Join(deskDir, "claude-code-sessions", "acct-1", "org-1")
		repo := filepath.Join(homeDir, "git", "demo")
		wt1 := filepath.Join(homeDir, "git", "demo-wt1")
		wt2 := filepath.Join(homeDir, "git", "demo-wt2")
		for _, d := range []string{repo, wt1, wt2, filepath.Join(claudeDir, "projects")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		rootID = "7a6e8af1-0000-4000-8000-000000000101"
		child1ID = "7a6e8af1-0000-4000-8000-000000000102"
		child2ID = "7a6e8af1-0000-4000-8000-000000000103"
		rootDesk, child1Desk, child2Desk := "local_rt_root", "local_rt_c1", "local_rt_c2"
		deskRootPath = filepath.Join(acctDir, rootDesk+".json")

		writeJSON := func(p string, v any) {
			b, _ := json.Marshal(v)
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		writeJSONL := func(p string, recs []map[string]any) {
			var b []byte
			for _, r := range recs {
				lb, _ := json.Marshal(r)
				b = append(b, lb...)
				b = append(b, '\n')
			}
			_ = os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, b, 0o600); err != nil {
				t.Fatal(err)
			}
		}

		writeJSON(deskRootPath, map[string]any{"sessionId": rootDesk, "cliSessionId": rootID, "title": "RT Coordinator", "cwd": repo})
		writeJSON(filepath.Join(acctDir, child1Desk+".json"), map[string]any{"sessionId": child1Desk, "cliSessionId": child1ID, "title": "Editable Child", "cwd": wt1, "spawnedFrom": map[string]any{"sessionId": rootDesk, "sideSession": true, "name": "worker-1"}})
		writeJSON(filepath.Join(acctDir, child2Desk+".json"), map[string]any{"sessionId": child2Desk, "cliSessionId": child2ID, "title": "Untouched Child", "cwd": wt2, "spawnedFrom": map[string]any{"sessionId": rootDesk, "sideSession": true, "name": "worker-2"}})
		_ = os.MkdirAll(filepath.Join(deskDir, "side-session-notes", rootDesk), 0o755)
		_ = os.WriteFile(filepath.Join(deskDir, "side-session-notes", rootDesk, "spec.md"), []byte("RT-SPEC\n"), 0o600)

		rootPath = filepath.Join(claudeDir, "projects", claude.Slug(repo), rootID+".jsonl")
		child1Path := filepath.Join(claudeDir, "projects", claude.Slug(wt1), child1ID+".jsonl")
		child2Path = filepath.Join(claudeDir, "projects", claude.Slug(wt2), child2ID+".jsonl")
		writeJSONL(rootPath, []map[string]any{
			{"type": "user", "uuid": "ru1", "parentUuid": nil, "sessionId": rootID, "cwd": repo, "timestamp": "2026-10-02T10:00:00Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Start coordinator"}},
			{"type": "assistant", "uuid": "ra1", "parentUuid": "ru1", "sessionId": rootID, "cwd": repo, "timestamp": "2026-10-02T10:00:01Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Coordinating."}}}},
		})
		writeJSONL(child1Path, []map[string]any{
			{"type": "user", "uuid": "c1u1", "parentUuid": nil, "sessionId": child1ID, "cwd": wt1, "timestamp": "2026-10-02T10:00:02Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Child1 work"}},
			{"type": "assistant", "uuid": "c1a1", "parentUuid": "c1u1", "sessionId": child1ID, "cwd": wt1, "timestamp": "2026-10-02T10:00:03Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Child1 initial"}}}},
		})
		writeJSONL(child2Path, []map[string]any{
			{"type": "user", "uuid": "c2u1", "parentUuid": nil, "sessionId": child2ID, "cwd": wt2, "timestamp": "2026-10-02T10:00:04Z", "isSidechain": false, "message": map[string]any{"role": "user", "content": "Child2 work"}},
			{"type": "assistant", "uuid": "c2a1", "parentUuid": "c2u1", "sessionId": child2ID, "cwd": wt2, "timestamp": "2026-10-02T10:00:05Z", "isSidechain": false, "message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "Child2 untouched"}}}},
		})

		cm := claude.New()
		facts := baseFacts
		facts.Home = homeDir
		facts.Endpoint = "ep-mac"
		facts.Env = map[string]string{
			"HOME":                 homeDir,
			"CLAUDE_CONFIG_DIR":    claudeDir,
			"PATH":                 binDir + string(os.PathListSeparator) + "/usr/bin:/bin",
			"HOPSESH_APP_RUNTIMES": "off",
		}
		facts.Binaries = map[string]agent.BinaryFact{
			"claude": {Path: filepath.Join(binDir, "opencode"), Version: "2.1.284 (Claude Code)"},
		}
		m := &host.Machine{Name: "mac", Local: true, Facts: facts}
		in := agent.Install{Agent: "claude", Present: true, Version: "2.1.284", Binary: facts.Binaries["claude"].Path, MainRoot: "home", Roots: map[string]string{"home": claudeDir}}
		h, _ := m.For(ctx, cm.Spec(), in, nil)
		l, _ := cm.List(ctx, h, in)
		for _, s := range l.Sessions {
			if string(s.Key.Session) == rootID {
				rootSum = s
			}
		}
		side = matrixSide{kind: "claude", machine: m, module: cm, install: in, repo: repo, home: homeDir}
		return
	}

	t.Run("claude<->codex", func(t *testing.T) {
		clSide, clRoot, _, child1ID, child2ID, clRootPath, clChild2Path, deskPath := seedClaude(t)
		cxSide, _ := newMatrixSide(t, baseFacts, "codex", "mac", binDir, false)
		cxSide.machine = clSide.machine
		cxSide.repo = clSide.repo
		cxHome := filepath.Join(clSide.home, ".codex")
		cxSide.install = agent.Install{Agent: "codex", Present: true, Version: "0.153.2", Binary: filepath.Join(binDir, "opencode"), MainRoot: "home", Roots: map[string]string{"home": cxHome}}
		stateDir := t.TempDir()

		fwdIn := Input{Source: Side{Machine: clSide.machine, Module: clSide.module, Install: clSide.install}, Session: clRoot, Target: Side{Machine: cxSide.machine, Module: cxSide.module, Install: cxSide.install}}
		pFwd, err := Build(ctx, fwdIn, Options{TargetDir: clSide.repo, Worktree: WorktreeMain, Notify: true})
		if err != nil || len(pFwd.Blockers) > 0 {
			t.Fatalf("forward Build: err=%v blockers=%v", err, pFwd.Blockers)
		}
		resFwd, err := Apply(ctx, pFwd, fwdIn, Env{StateDir: stateDir})
		if err != nil {
			t.Fatalf("forward Apply: %v", err)
		}
		var cxRootID, cxChild1ID, cxChild1Path string
		cxRootID = string(pFwd.Placement.Key.Session)
		for _, nr := range resFwd.Graph.Nodes {
			if string(nr.SourceID) == child1ID {
				cxChild1ID, cxChild1Path = string(nr.TargetID), nr.Path
			}
		}

		// Edit child1 and spawn child3 in Codex; leave root and child2 untouched.
		wj, _ := journal.New(t.TempDir(), "test", "codex-work")
		ch, _ := cxSide.machine.For(ctx, cxSide.module.Spec(), cxSide.install, wj)
		cxMod := cxSide.module.(*codex.Module)
		c1Seg, err := cxMod.Read(ctx, ch, cxSide.install, agent.Summary{Key: agent.SessionKey{Agent: "codex", Session: agent.SessionID(cxChild1ID)}, Path: cxChild1Path}, ir.Cursor{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cxMod.WriteChild(ctx, ch, cxSide.install, ir.WriteRequest{
			Mode:       ir.WriteAppend,
			SessionID:  cxChild1ID,
			TargetPath: cxChild1Path,
			Expect:     c1Seg.Cursor,
			Header:     ir.Header{CWD: c1Seg.Header.CWD},
			Items:      []ir.Item{{Role: ir.RoleUser, Text: "More in codex"}, {Role: ir.RoleAgent, Text: "CODEX-CHILD1-EDIT"}},
		}); err != nil {
			t.Fatalf("edit child1 in Codex: %v", err)
		}
		cxChild3ID := "9a6e8af1-0000-4000-8000-000000000903"
		if _, err := cxMod.WriteChild(ctx, ch, cxSide.install, ir.WriteRequest{
			Mode:      ir.WriteNew,
			SessionID: cxChild3ID,
			ParentID:  cxRootID,
			Depth:     1,
			Edge:      ir.EdgeSubagent,
			Name:      "cx-new-sub",
			Role:      "verifier",
			Header:    ir.Header{CWD: clSide.repo, Title: "Codex New Child", Created: time.Now().UTC()},
			Items:     []ir.Item{{Role: ir.RoleUser, Text: "Verify"}, {Role: ir.RoleAgent, Text: "CODEX-NEW-CHILD3"}},
		}); err != nil {
			t.Fatalf("spawn child3 in Codex: %v", err)
		}

		deskBefore, _ := os.ReadFile(deskPath)
		c2Before, _ := os.ReadFile(clChild2Path)

		l, _ := cxMod.List(ctx, ch, cxSide.install)
		var cxRootSum agent.Summary
		for _, s := range l.Sessions {
			if string(s.Key.Session) == cxRootID {
				cxRootSum = s
			}
		}
		osfs := host.LocalFS()
		cxLin, _ := lineage.Read(osfs, cxRootSum.Path)
		clLin, _ := lineage.Read(osfs, clRootPath)
		retIn := Input{
			Source:  Side{Machine: cxSide.machine, Module: cxMod, Install: cxSide.install},
			Session: cxRootSum,
			Lineage: cxLin,
			Target:  Side{Machine: clSide.machine, Module: clSide.module, Install: clSide.install},
			Copies:  []Copy{{Summary: clRoot, Lineage: clLin}},
		}
		pRet, err := Build(ctx, retIn, Options{TargetDir: clSide.repo, Worktree: WorktreeMain, Notify: true})
		if err != nil || len(pRet.Blockers) > 0 {
			t.Fatalf("return Build: err=%v blockers=%v", err, pRet.Blockers)
		}
		actions := map[string]string{}
		for _, np := range pRet.Graph.Nodes {
			actions[string(np.SourceID)] = np.Action
		}
		if actions[cxRootID] != "same" || actions[cxChild1ID] != "append" || actions[cxChild3ID] != "new" {
			t.Fatalf("unexpected claude<-codex return actions: %+v", actions)
		}
		resRet, err := Apply(ctx, pRet, retIn, Env{StateDir: stateDir})
		if err != nil {
			t.Fatalf("return Apply: %v", err)
		}
		deskAfter, _ := os.ReadFile(deskPath)
		c2After, _ := os.ReadFile(clChild2Path)
		if string(deskBefore) != string(deskAfter) || string(c2Before) != string(c2After) {
			t.Fatal("Desktop file or untouched child2 changed during return")
		}
		var sub3Path string
		for _, nr := range resRet.Graph.Nodes {
			if string(nr.SourceID) == cxChild3ID {
				sub3Path = nr.Path
			}
		}
		if b, err := os.ReadFile(sub3Path); err != nil || !strings.Contains(string(b), "CODEX-NEW-CHILD3") {
			t.Fatalf("child3 missing in Claude (%v): %s", err, b)
		}
		c2Lin, _ := lineage.Read(osfs, clChild2Path)
		_, c2Rep, _ := c2Lin.Find(agent.SessionKey{Agent: "claude", Session: agent.SessionID(child2ID)}, clSide.machine.Name)
		if _, dep := c2Lin.Departed(c2Rep); dep {
			t.Fatal("expected untouched child2 departure cleared on return")
		}
	})

	t.Run("claude<->opencode", func(t *testing.T) {
		clSide, clRoot, _, child1ID, _, clRootPath, clChild2Path, _ := seedClaude(t)
		ocMod := opencode.New()
		ocIn := agent.Install{
			Agent: "opencode", Present: true, Version: "2.3.0", Binary: filepath.Join(binDir, "opencode"), MainRoot: "data",
			Roots: map[string]string{
				"data":   filepath.Join(clSide.home, ".local", "share", "opencode"),
				"state":  filepath.Join(clSide.home, ".local", "state", "opencode"),
				"config": filepath.Join(clSide.home, ".config", "opencode"),
			},
		}
		for _, d := range ocIn.Roots {
			_ = os.MkdirAll(d, 0o755)
		}
		clSide.machine.Facts.Env["XDG_DATA_HOME"] = filepath.Join(clSide.home, ".local", "share")
		clSide.machine.Facts.Env["XDG_STATE_HOME"] = filepath.Join(clSide.home, ".local", "state")
		clSide.machine.Facts.Env["XDG_CONFIG_HOME"] = filepath.Join(clSide.home, ".config")
		clSide.machine.Facts.Env["FAKE_OPENCODE_SERVICE"] = "stopped"
		clSide.machine.Facts.Binaries["opencode"] = agent.BinaryFact{Path: filepath.Join(binDir, "opencode"), Version: "opencode v2.3.0"}

		stateDir := t.TempDir()
		fwdIn := Input{Source: Side{Machine: clSide.machine, Module: clSide.module, Install: clSide.install}, Session: clRoot, Target: Side{Machine: clSide.machine, Module: ocMod, Install: ocIn}}
		pFwd, err := Build(ctx, fwdIn, Options{TargetDir: clSide.repo, Worktree: WorktreeMain, Notify: true})
		if err != nil || len(pFwd.Blockers) > 0 {
			t.Fatalf("forward Build claude->opencode: err=%v blockers=%v", err, pFwd.Blockers)
		}
		resFwd, err := Apply(ctx, pFwd, fwdIn, Env{StateDir: stateDir})
		if err != nil {
			t.Fatalf("forward Apply claude->opencode: %v", err)
		}
		ocRootID := string(pFwd.Placement.Key.Session)
		var ocChild1ID string
		for _, nr := range resFwd.Graph.Nodes {
			if string(nr.SourceID) == child1ID {
				ocChild1ID = string(nr.TargetID)
			}
		}

		// Append turn in OpenCode DB for ocChild1, and spawn ocChild3.
		db, err := fakeopencode.Open(filepath.Join(ocIn.Root("data"), "opencode.db"))
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UnixMilli()
		if _, err := db.Exec(`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data)
			VALUES (?, ?, 'user', (SELECT coalesce(max(seq),0)+1 FROM session_message WHERE session_id = ?), ?, ?, json_object('time', json_object('created', ?), 'text', 'Next step', 'files', json_array())),
			       (?, ?, 'assistant', (SELECT coalesce(max(seq),0)+2 FROM session_message WHERE session_id = ?), ?, ?, json_object('time', json_object('created', ?, 'completed', ?), 'agent', 'build', 'model', json_object('id', 'qwen', 'providerID', 'omlx'), 'content', json_array(json_object('type', 'text', 'text', 'OC-CHILD1-EDIT')), 'finish', 'stop'))`,
			fakeopencode.MessageID(time.Now()), ocChild1ID, ocChild1ID, now, now, now,
			fakeopencode.MessageID(time.Now().Add(time.Millisecond)), ocChild1ID, ocChild1ID, now+1, now+1, now+1, now+1,
		); err != nil {
			db.Close()
			t.Fatal(err)
		}
		_, _ = db.Exec(`UPDATE session_v2 SET time_updated = max(time_updated+1, ?) WHERE id = ?`, now+1, ocChild1ID)
		db.Close()

		wj, _ := journal.New(t.TempDir(), "test", "opencode-work")
		och, _ := clSide.machine.For(ctx, ocMod.Spec(), ocIn, wj)
		ocChild3ID := string(ocMod.NewSessionID(ocIn, time.Now().Add(5*time.Second)))
		if _, err := ocMod.WriteChild(ctx, och, ocIn, ir.WriteRequest{
			OperationID: "oc-spawn-c3",
			Mode:        ir.WriteNew,
			SessionID:   ocChild3ID,
			ParentID:    ocRootID,
			Edge:        ir.EdgeSubagent,
			Header:      ir.Header{CWD: clSide.repo, Title: "OC Child 3", Created: time.Now().UTC()},
			Items:       []ir.Item{{Role: ir.RoleUser, Text: "Sub"}, {Role: ir.RoleAgent, Text: "OC-NEW-CHILD3"}},
		}); err != nil {
			t.Fatalf("spawn child3 in OpenCode: %v", err)
		}

		c2Before, _ := os.ReadFile(clChild2Path)
		ol, _ := ocMod.List(ctx, och, ocIn)
		var ocRootSum agent.Summary
		for _, s := range ol.Sessions {
			if string(s.Key.Session) == ocRootID {
				ocRootSum = s
			}
		}
		osfs := host.LocalFS()
		ocLin, _ := lineage.Read(osfs, ocRootSum.Path)
		clLin, _ := lineage.Read(osfs, clRootPath)
		retIn := Input{
			Source:  Side{Machine: clSide.machine, Module: ocMod, Install: ocIn},
			Session: ocRootSum,
			Lineage: ocLin,
			Target:  Side{Machine: clSide.machine, Module: clSide.module, Install: clSide.install},
			Copies:  []Copy{{Summary: clRoot, Lineage: clLin}},
		}
		pRet, err := Build(ctx, retIn, Options{TargetDir: clSide.repo, Worktree: WorktreeMain, Notify: true})
		if err != nil || len(pRet.Blockers) > 0 {
			t.Fatalf("return Build opencode->claude: err=%v blockers=%v", err, pRet.Blockers)
		}
		actions := map[string]string{}
		for _, np := range pRet.Graph.Nodes {
			actions[string(np.SourceID)] = np.Action
		}
		if actions[ocRootID] != "same" || actions[ocChild1ID] != "append" || actions[ocChild3ID] != "new" {
			t.Fatalf("unexpected opencode->claude actions: %+v", actions)
		}
		resRet, err := Apply(ctx, pRet, retIn, Env{StateDir: stateDir})
		if err != nil {
			t.Fatalf("return Apply opencode->claude: %v", err)
		}
		c2After, _ := os.ReadFile(clChild2Path)
		if string(c2Before) != string(c2After) {
			t.Fatal("untouched child2 changed on opencode->claude return")
		}
		var sub1Path, sub3Path string
		for _, nr := range resRet.Graph.Nodes {
			switch string(nr.SourceID) {
			case ocChild1ID:
				sub1Path = nr.Path
			case ocChild3ID:
				sub3Path = nr.Path
			}
		}
		if b, err := os.ReadFile(sub1Path); err != nil || !strings.Contains(string(b), "OC-CHILD1-EDIT") {
			t.Fatalf("appended child1 edit missing in Claude (%v): %s", err, b)
		}
		if b, err := os.ReadFile(sub3Path); err != nil || !strings.Contains(string(b), "OC-NEW-CHILD3") {
			t.Fatalf("new child3 missing in Claude (%v): %s", err, b)
		}
	})

	t.Run("opencode<->codex-rollover", func(t *testing.T) {
		ocSide, ocRoot := newMatrixSide(t, baseFacts, "opencode", "studio", binDir, true)
		cxMod := codex.New()
		cxHome := filepath.Join(ocSide.home, ".codex")
		cxIn := agent.Install{Agent: "codex", Present: true, Version: "0.153.2", Binary: filepath.Join(binDir, "opencode"), MainRoot: "home", Roots: map[string]string{"home": cxHome}}
		stateDir := t.TempDir()

		fwdIn := Input{Source: Side{Machine: ocSide.machine, Module: ocSide.module, Install: ocSide.install}, Session: ocRoot, Target: Side{Machine: ocSide.machine, Module: cxMod, Install: cxIn}}
		pFwd, err := Build(ctx, fwdIn, Options{TargetDir: ocSide.repo, Worktree: WorktreeMain, Notify: true})
		if err != nil || len(pFwd.Blockers) > 0 {
			t.Fatalf("forward Build opencode->codex: err=%v blockers=%v", err, pFwd.Blockers)
		}
		resFwd, err := Apply(ctx, pFwd, fwdIn, Env{StateDir: stateDir})
		if err != nil {
			t.Fatalf("forward Apply opencode->codex: %v", err)
		}
		if len(resFwd.Graph.Nodes) != 3 {
			t.Fatalf("expected 3 nodes in Codex, got %d", len(resFwd.Graph.Nodes))
		}
		// Edit depth-2 grandchild in Codex; leave depth-1 child untouched.
		cxRootID := string(pFwd.Placement.Key.Session)
		var cxGrandID, cxGrandPath string
		for _, nr := range resFwd.Graph.Nodes {
			if nr.Title == "Matrix Grand" {
				cxGrandID, cxGrandPath = string(nr.TargetID), nr.Path
			}
		}
		wj, _ := journal.New(t.TempDir(), "test", "codex-edit")
		cxh, _ := ocSide.machine.For(ctx, cxMod.Spec(), cxIn, wj)
		gSeg, err := cxMod.Read(ctx, cxh, cxIn, agent.Summary{Key: agent.SessionKey{Agent: "codex", Session: agent.SessionID(cxGrandID)}, Path: cxGrandPath}, ir.Cursor{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := cxMod.WriteChild(ctx, cxh, cxIn, ir.WriteRequest{
			Mode:       ir.WriteAppend,
			SessionID:  cxGrandID,
			TargetPath: cxGrandPath,
			Expect:     gSeg.Cursor,
			Header:     ir.Header{CWD: ocSide.repo},
			Items:      []ir.Item{{Role: ir.RoleUser, Text: "More"}, {Role: ir.RoleAgent, Text: "OC-CX-ROLLOVER-TOK"}},
		}); err != nil {
			t.Fatalf("edit grand in Codex: %v", err)
		}

		cxl, _ := cxMod.List(ctx, cxh, cxIn)
		var cxRootSum agent.Summary
		for _, s := range cxl.Sessions {
			if string(s.Key.Session) == cxRootID {
				cxRootSum = s
			}
		}
		osfs := host.LocalFS()
		cxLin, _ := lineage.Read(osfs, cxRootSum.Path)
		ocLin, _ := lineage.Read(osfs, ocRoot.Path)
		retIn := Input{
			Source:  Side{Machine: ocSide.machine, Module: cxMod, Install: cxIn},
			Session: cxRootSum,
			Lineage: cxLin,
			Target:  Side{Machine: ocSide.machine, Module: ocSide.module, Install: ocSide.install},
			Copies:  []Copy{{Summary: ocRoot, Lineage: ocLin}},
		}
		pRet, err := Build(ctx, retIn, Options{TargetDir: ocSide.repo, Worktree: WorktreeMain, Notify: true})
		if err != nil || len(pRet.Blockers) > 0 {
			t.Fatalf("return Build codex->opencode: err=%v blockers=%v", err, pRet.Blockers)
		}
		var rolledAction string
		for _, np := range pRet.Graph.Nodes {
			if string(np.SourceID) == cxGrandID {
				rolledAction = np.Action
			}
		}
		if rolledAction != graphActionRollover {
			t.Fatalf("expected OpenCode grandchild action=%q, got %q", graphActionRollover, rolledAction)
		}
		if _, err := Apply(ctx, pRet, retIn, Env{StateDir: stateDir}); err != nil {
			t.Fatalf("return Apply codex->opencode: %v", err)
		}
		och, _ := ocSide.machine.For(ctx, ocSide.module.Spec(), ocSide.install, nil)
		gAfter, err := ocSide.module.(agent.GraphReader).ReadGraph(ctx, och, ocSide.install, ocRoot, nil, agent.DefaultGraphOptions())
		if err != nil {
			t.Fatalf("ReadGraph OpenCode after rollover: %v", err)
		}
		var foundRolloverTok bool
		for _, n := range gAfter.Nodes {
			for _, it := range n.Segment.Nodes {
				if strings.Contains(it.Text, "OC-CX-ROLLOVER-TOK") {
					foundRolloverTok = true
				}
			}
		}
		if !foundRolloverTok {
			t.Fatal("rollover token missing on OpenCode after return")
		}
	})
}
