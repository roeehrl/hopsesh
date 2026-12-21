package move

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// failingChildRT is the round-trip mock whose failAt-th child write fails, after the
// writes before it went through; onFail runs just before it fails.
type failingChildRT struct {
	*rtMockModule
	failAt, n int
	onFail    func()
}

var errInjectedWrite = errors.New("injected write failure")

func (m *failingChildRT) WriteChild(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	m.n++
	if m.n == m.failAt {
		if m.onFail != nil {
			m.onFail()
		}
		return ir.WriteResult{}, errInjectedWrite
	}
	return m.rtMockModule.WriteChild(ctx, h, in, req)
}

// treeSnapshot is every file (with its bytes) and folder under dir, but hopsesh's own
// bookkeeping (~/.hopsesh: the endpoint id, transfer locks).
func treeSnapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == ".hopsesh" {
			return filepath.SkipDir
		}
		if d.IsDir() {
			out[rel+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[rel] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func diffSnapshots(before, after map[string]string) []string {
	var d []string
	for k, v := range before {
		if a, ok := after[k]; !ok {
			d = append(d, "missing now: "+k)
		} else if a != v {
			d = append(d, "changed: "+k)
		}
	}
	for k := range after {
		if _, ok := before[k]; !ok {
			d = append(d, "left behind: "+k)
		}
	}
	return d
}

type graphFailureFixture struct {
	home, betaDir, stateDir string
	beta                    *failingChildRT
	in                      Input
	opts                    Options
}

// newGraphFailureFixture seeds an Alpha session tree (a root and four subagents) to
// continue in Beta, whose third child write fails; Beta already holds a session and a
// file of its own, which a rollback must leave as they are.
func newGraphFailureFixture(t *testing.T) *graphFailureFixture {
	t.Helper()
	ctx := context.Background()
	home := realTempDir(t)
	alphaDir := filepath.Join(home, ".alpha")
	betaDir := filepath.Join(home, ".beta")
	repoDir := filepath.Join(home, "git", "demo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2026, 12, 20, 17, 0, 0, 0, time.UTC)
	rootID := "c0000000-0000-4000-8000-000000000001"
	seedRTSession(t, alphaDir, repoDir, rtHeader{ID: rootID, Title: "Family", Created: t0}, []rtRecord{
		{Anchor: "r1", Role: ir.RoleUser, Text: "Root prompt"},
		{Anchor: "r2", Role: ir.RoleAgent, Text: "Root answer"},
	})
	for i := 2; i <= 5; i++ {
		id := fmt.Sprintf("c0000000-0000-4000-8000-00000000000%d", i)
		seedRTSession(t, alphaDir, repoDir, rtHeader{ID: id, ParentID: rootID, RootID: rootID, Edge: ir.EdgeSubagent, Title: fmt.Sprintf("Child %d", i), Role: "worker", TypeName: "research", Created: t0}, []rtRecord{
			{Anchor: fmt.Sprintf("c%d-1", i), Role: ir.RoleUser, Text: "task"},
			{Anchor: fmt.Sprintf("c%d-2", i), Role: ir.RoleAgent, Text: "done"},
		})
	}
	// What Beta held before: none of it is the transfer's.
	seedRTSession(t, betaDir, repoDir, rtHeader{ID: "b0000000-0000-4000-8000-000000000042", Title: "Beta's own", Created: t0}, []rtRecord{
		{Anchor: "own-1", Role: ir.RoleUser, Text: "mine"},
	})
	if err := os.WriteFile(filepath.Join(betaDir, "settings.json"), []byte(`{"keep":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	alpha := &rtMockModule{agentID: "alpha", name: "Alpha", perChildAppend: true, portableAppend: true}
	beta := &failingChildRT{rtMockModule: &rtMockModule{agentID: "beta", name: "Beta", perChildAppend: true, portableAppend: true}, failAt: 3}
	m := &host.Machine{Name: "mac", Local: true, Facts: host.Facts{Home: home, OS: "darwin", Endpoint: "ep-mac"}}
	alphaIn := agent.Install{Agent: "alpha", Present: true, Roots: map[string]string{"home": alphaDir}}
	betaIn := agent.Install{Agent: "beta", Present: true, Roots: map[string]string{"home": betaDir}}
	ah, err := m.For(ctx, alpha.Spec(), alphaIn, nil)
	if err != nil {
		t.Fatal(err)
	}
	list, _ := alpha.List(ctx, ah, alphaIn)
	var root agent.Summary
	for _, s := range list.Sessions {
		if string(s.Key.Session) == rootID {
			root = s
		}
	}
	return &graphFailureFixture{
		home: home, betaDir: betaDir, stateDir: filepath.Join(realTempDir(t), "state"), beta: beta,
		in: Input{
			Source:  Side{Machine: m, Module: alpha, Install: alphaIn},
			Session: root,
			Target:  Side{Machine: m, Module: beta, Install: betaIn},
		},
		opts: Options{TargetDir: repoDir, Worktree: WorktreeMain, OperationID: "rollback-graph-test"},
	}
}

func (f *graphFailureFixture) apply(t *testing.T) (*Result, error) {
	t.Helper()
	ctx := context.Background()
	p, err := Build(ctx, f.in, f.opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if len(p.Blockers) > 0 {
		t.Fatalf("blockers: %v", p.Blockers)
	}
	if p.Graph == nil || len(p.Graph.Nodes) != 5 {
		t.Fatalf("want a graph continuation of 5 sessions, got %+v", p.Graph)
	}
	return Apply(ctx, p, f.in, Env{StateDir: f.stateDir})
}

// A tree transfer whose third session write fails undoes everything it wrote before
// (archives, the sessions written, receipts, folders), keeps what was there, and marks
// its journal rolled back.
func TestGraphContinueWriteFailureRollsBackEverything(t *testing.T) {
	f := newGraphFailureFixture(t)
	before := treeSnapshot(t, f.home)

	res, err := f.apply(t)
	if !errors.Is(err, errInjectedWrite) {
		t.Fatalf("Apply error = %v, want the injected write failure", err)
	}
	var rb *RollbackError
	if !errors.As(err, &rb) || rb.Incomplete() {
		t.Fatalf("want a complete rollback, got %T: %v", err, err)
	}
	if !strings.Contains(err.Error(), "rolled back everything") {
		t.Fatalf("error does not say it rolled back: %v", err)
	}
	if res == nil || res.Journal == "" {
		t.Fatalf("result names no journal: %+v", res)
	}
	if d := diffSnapshots(before, treeSnapshot(t, f.home)); len(d) > 0 {
		t.Fatalf("the failed transfer left the disk changed:\n  %s", strings.Join(d, "\n  "))
	}
	j, err := journal.Load(f.stateDir, res.Journal)
	if err != nil {
		t.Fatal(err)
	}
	if !j.Undone || !j.RolledBack || !strings.Contains(j.Failure, errInjectedWrite.Error()) {
		t.Fatalf("journal not marked rolled back: undone=%v rolledBack=%v failure=%q", j.Undone, j.RolledBack, j.Failure)
	}
	sessions := 0
	for _, e := range j.Entries {
		if e.Op != journal.OpMkdir && !e.Reverted {
			t.Fatalf("entry not reverted: %+v", e)
		}
		// The fixture machine is POSIX, so its paths use forward slashes on every OS.
		if p := filepath.ToSlash(e.Path); e.Op == journal.OpCreate && strings.HasPrefix(p, filepath.ToSlash(filepath.Join(f.betaDir, "sessions"))+"/") && strings.HasSuffix(p, ".jsonl") {
			sessions++
		}
	}
	if sessions < 2 {
		t.Fatalf("expected the two child sessions written before the failure in the journal, found %d", sessions)
	}
	if _, err := os.Stat(operationPath(Env{StateDir: f.stateDir}, f.opts.OperationID)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("operation record kept after a full rollback: %v", err)
	}
	if us, err := FindUnfinished(f.stateDir); err != nil || len(us) != 0 {
		t.Fatalf("a rolled back transfer is reported unfinished: %+v, %v", us, err)
	}
}

// A rollback that cannot remove everything says so, names the exact undo command, leaves
// the journal open (and reported unfinished), and that undo then finishes the job.
func TestGraphContinueRollbackFailureNamesUndoCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows ignores a folder's permission bits")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	f := newGraphFailureFixture(t)
	before := treeSnapshot(t, f.home)
	sessionsDir := filepath.Join(f.betaDir, "sessions")
	// Removing the sessions written already fails: the rollback cannot finish.
	f.beta.onFail = func() {
		if err := os.Chmod(sessionsDir, 0o500); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { _ = os.Chmod(sessionsDir, 0o755) })

	res, err := f.apply(t)
	if !errors.Is(err, errInjectedWrite) {
		t.Fatalf("Apply error = %v, want the injected write failure", err)
	}
	var rb *RollbackError
	if !errors.As(err, &rb) || !rb.Incomplete() {
		t.Fatalf("want an incomplete rollback, got %T: %v", err, err)
	}
	want := "hopsesh undo " + res.Journal
	if rb.UndoCommand() != want || !strings.Contains(err.Error(), "run: "+want) {
		t.Fatalf("error does not name %q:\n%v", want, err)
	}
	if !strings.Contains(err.Error(), "rollback did not finish") || !strings.Contains(err.Error(), sessionsDir) {
		t.Fatalf("error does not say what was left:\n%v", err)
	}
	j, err := journal.Load(f.stateDir, res.Journal)
	if err != nil {
		t.Fatal(err)
	}
	if j.Undone || j.RolledBack || j.Failure == "" {
		t.Fatalf("journal of a partial rollback: undone=%v rolledBack=%v failure=%q", j.Undone, j.RolledBack, j.Failure)
	}
	us, err := FindUnfinished(f.stateDir)
	if err != nil || len(us) != 1 || us[0].Journal != res.Journal || us[0].UndoCommand() != want {
		t.Fatalf("unfinished = %+v, %v; want the journal %s", us, err, res.Journal)
	}

	// The command it names finishes the job (an unforced undo, as the user runs it).
	if err := os.Chmod(sessionsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := j.Undo(context.Background(), journal.Files(func(string) (host.FS, error) { return host.LocalFS(), nil }), false); err != nil {
		t.Fatalf("undo after the partial rollback: %v", err)
	}
	if d := diffSnapshots(before, treeSnapshot(t, f.home)); len(d) > 0 {
		t.Fatalf("undo left the disk changed:\n  %s", strings.Join(d, "\n  "))
	}
}
