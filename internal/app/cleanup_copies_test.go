package app

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func findItem(p *CopyCleanupPlan, key string) (CleanupCopy, bool) {
	for _, it := range p.Items {
		if it.Key == key && it.Kind == "copy" {
			return it, true
		}
	}
	return CleanupCopy{}, false
}

// lockPresence holds agy's presence lock on a conversation, as an open agy does, until the
// returned func is called.
func lockPresence(t *testing.T, lockPath string) func() {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("flock test requires POSIX")
	}
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("perl", "-e", `use Fcntl qw(:flock); open(my $f, ">", $ARGV[0]) or die; flock($f, LOCK_EX) or die; print "locked\n"; $| = 1; sleep 60`, lockPath)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Skip("perl is not available")
	}
	locked := true
	stop := func() {
		if locked {
			locked = false
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
	t.Cleanup(stop)
	if line, _ := bufio.NewReader(out).ReadString('\n'); !strings.HasPrefix(line, "locked") {
		t.Fatal("lock not acquired")
	}
	return stop
}

func onDisk(p string) bool { _, err := os.Stat(p); return err == nil }

// Claude Code → Codex, then cleanup: naming the old copy finds the copy you continue, the
// plan offers only the old one, archiving moves it into the journal and retires it in the
// active copy's lineage, and undo brings it back. --delete removes it for good. A plan
// naming the active copy is refused at execution.
func TestCleanupCopiesArchiveUndoDeleteAndActiveGuard(t *testing.T) {
	a, _ := setupDeleteFixture(t)
	ctx := context.Background()
	inv := a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	claudeEntry := findDemoEntry(t, inv, "claude", "Find the codeword")
	opt := a.DefaultOptions()
	opt.TargetDir = claudeEntry.Session.CWD
	inv, p, _ := moveEntry(t, a, inv, claudeEntry, "codex", opt)
	codexKey, claudeKey := p.Placement.Key.String(), claudeEntry.Session.Key.String()
	old, _ := findEntryExact(inv, LocalName(), claudeKey)
	claudePath := old.Session.Path

	plan, err := a.PlanCopyCleanup(ctx, inv, old, CopyCleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Active.Key != codexKey || plan.Mode != CleanupArchive {
		t.Fatalf("active %s (want %s), mode %s", plan.Active.Key, codexKey, plan.Mode)
	}
	if _, ok := findItem(plan, codexKey); ok {
		t.Fatal("the copy you continue is in the plan")
	}
	it, ok := findItem(plan, claudeKey)
	if !ok || it.Action != CleanupArchive || it.Relation != RelationMovedOut {
		t.Fatalf("old copy: %+v (found %v)", it, ok)
	}
	if b, err := json.Marshal(plan); err != nil || !strings.Contains(string(b), `"action":"archive"`) {
		t.Fatalf("plan JSON: %v %s", err, b)
	}
	if !onDisk(claudePath) {
		t.Fatal("planning changed something")
	}

	// Naming the old copy when its departure is not recorded (an acknowledgement still
	// pending) must not make the copy you continue look superseded: it is newer, and never
	// taken, even forced.
	stale := old
	stale.Departure = nil
	sp, err := a.PlanCopyCleanup(ctx, inv, stale, CopyCleanupOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if it, ok := findItem(sp, codexKey); !ok || it.Action != CleanupSkip || it.Relation != RelationNewer || it.NeedsForce {
		t.Fatalf("newer copy: %+v (found %v)", it, ok)
	}

	// A forged plan naming the active copy is refused.
	forged := *plan
	active, _ := findEntryExact(inv, LocalName(), codexKey)
	forged.Items = []CleanupCopy{{ID: "x", Kind: "copy", Machine: LocalName(), Key: codexKey, Action: CleanupArchive}}
	res, err := a.CleanupCopies(ctx, inv, &forged, CopyCleanupOptions{})
	if err != nil || len(res.Failed) != 1 || !strings.Contains(res.Failed[0].Error, "copy you continue") || len(res.Done) != 0 {
		t.Fatalf("active copy not refused: %v %+v", err, res)
	}
	if !onDisk(active.Session.Path) {
		t.Fatal("the active copy was touched")
	}

	res, err = a.CleanupCopies(ctx, inv, plan, CopyCleanupOptions{})
	if err != nil || len(res.Done) != 1 || len(res.Failed) != 0 || res.Journal == "" {
		t.Fatalf("archive: %v %+v", err, res)
	}
	if onDisk(claudePath) || onDisk(lineage.PathFor(claudePath)) {
		t.Fatal("old copy still in place")
	}
	j, err := journal.Load(a.StateDir, res.Journal)
	if err != nil || j.Kind != journal.KindCleanupCopies {
		t.Fatalf("journal: %v %+v", err, j)
	}
	archived := false
	for _, e := range j.Entries {
		if e.Op == journal.OpRename && e.From == claudePath && onDisk(e.Path) {
			archived = true
		}
	}
	if !archived {
		t.Fatal("old copy not kept in the journal")
	}
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	if _, ok := findEntryExact(inv, LocalName(), claudeKey); ok {
		t.Fatal("archived copy still listed")
	}
	codexNow, _ := findEntryExact(inv, LocalName(), codexKey)
	for _, r := range codexNow.Returns {
		if r.Key == claudeKey {
			t.Fatalf("active copy still offers to return to the archived one: %+v", codexNow.Returns)
		}
	}

	if _, err := a.Undo(ctx, res.Journal, false); err != nil {
		t.Fatalf("undo: %v", err)
	}
	if !onDisk(claudePath) || !onDisk(lineage.PathFor(claudePath)) {
		t.Fatal("undo did not bring the copy back")
	}

	// A copy whose lineage acknowledgement is still pending waits for lineage retry: gone, a
	// retry would write its lineage beside nothing.
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	old, _ = findEntryExact(inv, LocalName(), claudeKey)
	pj, err := journal.New(a.StateDir, journal.KindContinue, "pending receipt")
	if err != nil {
		t.Fatal(err)
	}
	pj.Receipts = append(pj.Receipts, journal.Receipt{Machine: LocalName(), Path: lineage.PathFor(claudePath), Body: []byte("{}")})
	if err := pj.Save(); err != nil {
		t.Fatal(err)
	}
	plan, err = a.PlanCopyCleanup(ctx, inv, old, CopyCleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if it, ok := findItem(plan, claudeKey); !ok || it.Action != CleanupSkip || !it.NeedsForce || !strings.Contains(it.Reason, "lineage retry "+pj.ID) {
		t.Fatalf("pending receipt: %+v", it)
	}
	if len(plan.PendingReceipts) != 1 || plan.PendingReceipts[0] != pj.ID {
		t.Fatalf("pending receipts: %v", plan.PendingReceipts)
	}
	pj.Undone = true
	if err := pj.Save(); err != nil {
		t.Fatal(err)
	}

	// --delete: gone for good, nothing kept.
	plan, err = a.PlanCopyCleanup(ctx, inv, old, CopyCleanupOptions{Delete: true})
	if err != nil {
		t.Fatal(err)
	}
	if it, ok := findItem(plan, claudeKey); !ok || it.Action != CleanupDelete {
		t.Fatalf("delete plan: %+v", plan.Items)
	}
	res, err = a.CleanupCopies(ctx, inv, plan, CopyCleanupOptions{Delete: true})
	if err != nil || len(res.Done) != 1 {
		t.Fatalf("delete: %v %+v", err, res)
	}
	if onDisk(claudePath) {
		t.Fatal("not deleted")
	}
	j, _ = journal.Load(a.StateDir, res.Journal)
	for _, e := range j.Entries {
		if e.Op == journal.OpRename {
			t.Fatalf("delete archived instead: %+v", e)
		}
	}
	if !onDisk(active.Session.Path) {
		t.Fatal("the active copy was touched")
	}
}

// A copy open in its agent (here agy, through its presence lock) is listed but never taken,
// even with --force; once closed it is archived from the agent's database and undo imports
// it again.
func TestCleanupCopiesRefusesOpenCopyAndRestoresDatabaseSession(t *testing.T) {
	a, home := setupDeleteFixture(t)
	ctx := context.Background()
	inv := a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	cliEntry := findDemoEntry(t, inv, "antigravity", "Speed up the search index")
	cliID := string(cliEntry.Session.Key.Session)
	opt := a.DefaultOptions()
	opt.TargetStore = "antigravity"
	opt.TargetDir = cliEntry.Session.CWD
	_, p, _ := moveEntry(t, a, inv, cliEntry, "antigravity", opt)
	appKey, cliKey := p.Placement.Key.String(), cliEntry.Session.Key.String()

	stop := lockPresence(t, filepath.Join(home, ".gemini", "antigravity-cli", "presence", cliID+".lock"))
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	appEntry, _ := findEntryExact(inv, LocalName(), appKey)
	plan, err := a.PlanCopyCleanup(ctx, inv, appEntry, CopyCleanupOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	it, ok := findItem(plan, cliKey)
	if !ok || it.Action != CleanupSkip || !it.Live || it.NeedsForce {
		t.Fatalf("open copy: %+v (found %v)", it, ok)
	}
	// Even a plan that says otherwise is checked again at execution.
	forced := *plan
	forced.Items = []CleanupCopy{it}
	forced.Items[0].Action = CleanupArchive
	res, err := a.CleanupCopies(ctx, inv, &forced, CopyCleanupOptions{Force: true})
	if err != nil || len(res.Failed) != 1 || !strings.Contains(res.Failed[0].Error, "open") {
		t.Fatalf("open copy cleaned up: %v %+v", err, res)
	}
	stop()

	db := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", cliID+".db")
	if !onDisk(db) {
		t.Fatalf("fixture: %s missing", db)
	}
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	appEntry, _ = findEntryExact(inv, LocalName(), appKey)
	plan, err = a.PlanCopyCleanup(ctx, inv, appEntry, CopyCleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if it, ok := findItem(plan, cliKey); !ok || it.Action != CleanupArchive {
		t.Fatalf("closed copy: %+v", plan.Items)
	}
	res, err = a.CleanupCopies(ctx, inv, plan, CopyCleanupOptions{})
	if err != nil || len(res.Done) != 1 {
		t.Fatalf("archive: %v %+v", err, res)
	}
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	if _, ok := findEntryExact(inv, LocalName(), cliKey); ok {
		t.Fatal("archived agy copy still listed")
	}
	if _, ok := findEntryExact(inv, LocalName(), appKey); !ok {
		t.Fatal("the copy you continue is gone")
	}
	if _, err := a.Undo(ctx, res.Journal, false); err != nil {
		t.Fatalf("undo: %v", err)
	}
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	if _, ok := findEntryExact(inv, LocalName(), cliKey); !ok {
		t.Fatal("undo did not restore the agy copy")
	}
}

// A pull that never finished (journal never sealed, transfer still "prepared") is offered:
// undoing it removes what it wrote. One that is too recent, or that wrote the copy you
// continue, is not.
func TestCleanupCopiesUndoesFailedPullLeftovers(t *testing.T) {
	a, home := setupDeleteFixture(t)
	ctx := context.Background()
	inv := a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	claudeEntry := findDemoEntry(t, inv, "claude", "Find the codeword")
	opt := a.DefaultOptions()
	opt.TargetDir = claudeEntry.Session.CWD
	inv, p, _ := moveEntry(t, a, inv, claudeEntry, "codex", opt)
	active, _ := findEntryExact(inv, LocalName(), p.Placement.Key.String())

	leftover := func(transfer string, keys []agent.SessionKey, file string, age time.Duration) *journal.Journal {
		t.Helper()
		j, err := journal.New(a.StateDir, journal.KindContinue, "Find the codeword → Claude Code")
		if err != nil {
			t.Fatal(err)
		}
		j.TransferID = transfer
		j.Time = time.Now().Add(-age)
		for _, k := range keys {
			j.AddKey(k)
		}
		if err := j.RecordCreated(LocalName(), file); err != nil {
			t.Fatal(err)
		}
		os.MkdirAll(filepath.Dir(file), 0o700)
		if err := os.WriteFile(file, []byte("partial\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := j.Save(); err != nil {
			t.Fatal(err)
		}
		rec := map[string]any{"phase": "prepared", "plan": map[string]any{"key": claudeEntry.Session.Key}, "manifest": map[string]any{"family": active.Lineage.Family}}
		b, _ := json.Marshal(rec)
		os.MkdirAll(filepath.Join(a.StateDir, "operations"), 0o700)
		if err := os.WriteFile(filepath.Join(a.StateDir, "operations", transfer+".json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
		return j
	}
	partial := filepath.Join(home, ".claude", "hopsesh", "archives", "partial.jsonl")
	failed := leftover("transfer-failed", []agent.SessionKey{{Agent: "claude", Session: "partial"}}, partial, time.Hour)
	recentFile := filepath.Join(home, ".claude", "hopsesh", "archives", "recent.jsonl")
	recent := leftover("transfer-recent", nil, recentFile, time.Minute)
	touchFile := filepath.Join(home, ".claude", "hopsesh", "archives", "touch.jsonl")
	touching := leftover("transfer-touch", []agent.SessionKey{active.Session.Key}, touchFile, time.Hour)

	plan, err := a.PlanCopyCleanup(ctx, inv, active, CopyCleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{failed.ID: CleanupUndo, recent.ID: CleanupSkip, touching.ID: CleanupSkip}
	got := map[string]string{}
	for _, it := range plan.Items {
		if it.Kind == "leftover" {
			got[it.Journal] = it.Action
		}
	}
	for id, w := range want {
		if got[id] != w {
			t.Fatalf("leftover %s: %q, want %q (all %v)", id, got[id], w, got)
		}
	}
	res, err := a.CleanupCopies(ctx, inv, plan, CopyCleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if onDisk(partial) || !onDisk(recentFile) || !onDisk(touchFile) {
		t.Fatalf("leftovers: partial %v recent %v touch %v; result %+v", onDisk(partial), onDisk(recentFile), onDisk(touchFile), res)
	}
	if j, _ := journal.Load(a.StateDir, failed.ID); !j.Undone {
		t.Fatal("failed pull's journal not undone")
	}
}

func TestClassifyCopyNeverTakesNewerCopies(t *testing.T) {
	m := lineage.New("classify")
	root := m.Branch
	child := m.Fork("child", nil)
	m.Branch = root
	sibling := m.Fork("sibling", nil)
	for _, tc := range []struct {
		active, cand string
		departed     bool
		rel          string
		ok, force    bool
	}{
		{child, root, false, RelationEarlierBranch, true, true},
		{root, child, false, RelationNewer, false, false},
		{root, root, true, RelationMovedOut, true, true},
		{root, root, false, RelationSameBranch, false, true},
		{child, sibling, false, RelationOtherBranch, false, true},
	} {
		rel, ok, force := ClassifyCopy(m, tc.active, tc.cand, tc.departed)
		if rel != tc.rel || ok != tc.ok || force != tc.force {
			t.Errorf("ClassifyCopy(%.6s, %.6s) = %s %v %v, want %s %v %v", tc.active, tc.cand, rel, ok, force, tc.rel, tc.ok, tc.force)
		}
	}
}

func TestMovedOnFollowsHopsAndRoundTrips(t *testing.T) {
	m := lineage.New("hops")
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	m.Hops = []lineage.Hop{
		{ID: "1", From: "a", To: "b", Time: t0, Line: m.Branch, Kind: lineage.HopMove},
		{ID: "2", From: "b", To: "c", Time: t0.Add(time.Hour), Line: m.Branch, Kind: lineage.HopMove},
	}
	if !MovedOnTo(m, "a", "c") || MovedOnTo(m, "c", "a") || !MovedOn(m, "a") || MovedOn(m, "c") {
		t.Fatal("chain a → b → c")
	}
	m.Hops = append(m.Hops, lineage.Hop{ID: "3", From: "c", To: "a", Time: t0.Add(2 * time.Hour), Line: m.Branch, Kind: lineage.HopMove})
	if MovedOn(m, "a") {
		t.Fatal("a round trip came back to a: it has not moved on")
	}
}

func TestCleanupPathAllowedGuardsMountsAndForeignPaths(t *testing.T) {
	root := t.TempDir()
	in := agent.Install{Agent: "claude", Roots: map[string]string{"claude": root}}
	ok := filepath.Join(root, "projects", "x.jsonl")
	os.MkdirAll(filepath.Dir(ok), 0o700)
	os.WriteFile(ok, nil, 0o600)
	if err := cleanupPathAllowed(ok, in, true); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		root, // the folder itself
		filepath.Join(filepath.Dir(root), "elsewhere", "x.jsonl"),
		filepath.Join(root, "Library", "Developer", "CoreDevice", "DeviceFS", "x"),
		"/Users/x/Library/Developer/CoreDevice/DeviceFS/iPad/app",
	} {
		if err := cleanupPathAllowed(bad, in, true); err == nil {
			t.Errorf("%s allowed", bad)
		}
	}
}
