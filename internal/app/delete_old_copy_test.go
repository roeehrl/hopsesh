package app

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/config"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/testkit"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func setupDeleteFixture(t *testing.T) (*App, string) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	testkit.Setenv(t, testkit.Env(home))
	if err := testkit.DemoHome(home); err != nil {
		t.Fatal(err)
	}
	// Ensure both antigravity stores exist.
	for _, d := range []string{
		filepath.Join(home, ".gemini", "antigravity", "conversations"),
		filepath.Join(home, ".gemini", "antigravity-cli", "conversations"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.ReposDir = filepath.Join(home, "git")
	a := New(cfg, all.Registry(), config.StateDir(), nil)
	t.Cleanup(func() { _ = a.Catalog.Close() })
	return a, home
}

func findDemoEntry(t *testing.T, inv *Inventory, ag agent.ID, titleSub string) Entry {
	t.Helper()
	for _, e := range inv.Entries {
		if e.Agent == ag && (titleSub == "" || strings.Contains(e.Session.Title, titleSub)) {
			return e
		}
	}
	t.Fatalf("no %s entry matching %q in %d entries", ag, titleSub, len(inv.Entries))
	return Entry{}
}

func moveEntry(t *testing.T, a *App, inv *Inventory, src Entry, target agent.ID, opt move.Options) (*Inventory, *move.Plan, *move.Result) {
	t.Helper()
	ctx := context.Background()
	p, in, err := a.Plan(ctx, inv, src, target, opt)
	if err != nil {
		t.Fatalf("Plan(%s -> %s): %v", src.Session.Key, target, err)
	}
	if len(p.Blockers) > 0 {
		t.Fatalf("unexpected blockers for %s -> %s: %v", src.Session.Key, target, p.Blockers)
	}
	res, err := a.Apply(ctx, p, in, nil)
	if err != nil {
		t.Fatalf("Apply(%s -> %s): %v", src.Session.Key, target, err)
	}
	next := a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	return next, p, res
}

func TestDeleteOldCopyAntigravityStoreSwitchAndMoveBack(t *testing.T) {
	a, home := setupDeleteFixture(t)
	ctx := context.Background()

	inv := a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	cliEntry := findDemoEntry(t, inv, "antigravity", "Speed up the search index")
	cliID := string(cliEntry.Session.Key.Session)

	// Seed a presence lock file and brain/annotation files for the CLI copy so cleanup removes them too.
	lockPath := filepath.Join(home, ".gemini", "antigravity-cli", "presence", cliID+".lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	brainFile := filepath.Join(home, ".gemini", "antigravity-cli", "brain", cliID, "notes.txt")
	if err := os.MkdirAll(filepath.Dir(brainFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brainFile, []byte("cli brain"), 0o600); err != nil {
		t.Fatal(err)
	}

	opt := a.DefaultOptions()
	opt.TargetStore = "antigravity"
	opt.TargetDir = cliEntry.Session.CWD
	inv, p, _ := moveEntry(t, a, inv, cliEntry, "antigravity", opt)

	appKey := p.Placement.Key.String()
	oldKey := cliEntry.Session.Key.String()

	oldAfterMove, ok := findEntryExact(inv, LocalName(), oldKey)
	if !ok || oldAfterMove.Departure == nil || oldAfterMove.Departure.Status == "forked" {
		t.Fatalf("expected departed old CLI copy, got ok=%v %+v", ok, oldAfterMove.Departure)
	}
	appEntry, ok := findEntryExact(inv, LocalName(), appKey)
	if !ok || appEntry.Arrival == nil || appEntry.Arrival.StoreLabel != "agy CLI" {
		t.Fatalf("expected arrival with StoreLabel='agy CLI', got ok=%v arrival=%+v", ok, appEntry.Arrival)
	}

	// Refuse deleting active copy.
	if _, err := a.DeleteOldCopy(ctx, inv, LocalName(), appKey, DeleteOldCopyOptions{}); err == nil {
		t.Fatal("expected deleting active copy to fail")
	}

	// Delete old CLI copy.
	res, err := a.DeleteOldCopy(ctx, inv, LocalName(), oldKey, DeleteOldCopyOptions{})
	if err != nil {
		t.Fatalf("DeleteOldCopy: %v", err)
	}
	if res.ActiveKey != appKey {
		t.Fatalf("unexpected result %+v", res)
	}
	for _, gone := range []string{
		filepath.Join(home, ".gemini", "antigravity-cli", "conversations", cliID+".db"),
		filepath.Join(home, ".gemini", "antigravity-cli", "annotations", cliID+".pbtxt"),
		lockPath,
		filepath.Join(home, ".gemini", "antigravity-cli", "brain", cliID),
		cliEntry.Session.Path,
		lineage.PathFor(cliEntry.Session.Path),
	} {
		if _, statErr := os.Stat(gone); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected %s to be deleted, stat err=%v", gone, statErr)
		}
	}

	// Journal must now refuse normal undo because original was cleaned up.
	if _, err := a.Undo(ctx, "", false); !errors.Is(err, journal.ErrChanged) {
		t.Fatalf("expected ErrChanged from Undo after old copy cleanup, got %v", err)
	}
	acts, err := a.Activities()
	if err != nil || len(acts) == 0 || acts[0].CanUndo || !strings.Contains(acts[0].Why, "cleaned up") {
		t.Fatalf("expected Activity CanUndo=false explaining cleanup, got %+v err=%v", acts, err)
	}

	// Rescan: old CLI copy is gone, app copy retains Arrival store label, and has no zombie return slot.
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	if _, ok := findEntryExact(inv, LocalName(), oldKey); ok {
		t.Fatal("deleted old CLI copy still listed")
	}
	appEntry, ok = findEntryExact(inv, LocalName(), appKey)
	if !ok {
		t.Fatal("active app copy missing")
	}
	if appEntry.Arrival == nil || appEntry.Arrival.StoreLabel != "agy CLI" {
		t.Fatalf("expected preserved Arrival StoreLabel='agy CLI' after cleanup, got %+v", appEntry.Arrival)
	}
	if len(appEntry.Returns) != 0 {
		t.Fatalf("expected cleaned old copy return slot to be retired, got %+v", appEntry.Returns)
	}

	// Move back from Antigravity app -> agy CLI natively on the same lineage family & branch.
	backOpt := a.DefaultOptions()
	backOpt.TargetStore = "antigravity-cli"
	backOpt.TargetDir = appEntry.Session.CWD
	inv, backPlan, _ := moveEntry(t, a, inv, appEntry, "antigravity", backOpt)
	if backPlan.Kind != move.KindMove {
		t.Fatalf("expected native KindMove back to agy CLI, got %s", backPlan.Kind)
	}
	backKey := backPlan.Placement.Key.String()
	backEntry, ok := findEntryExact(inv, LocalName(), backKey)
	if !ok || backEntry.Lineage == nil || backEntry.Lineage.Family != appEntry.Lineage.Family {
		t.Fatalf("expected new CLI copy on same family %s, got %+v", appEntry.Lineage.Family, backEntry.Lineage)
	}
	if backEntry.Lineage.Branch != appEntry.Lineage.Branch {
		t.Fatalf("expected same lineage branch %s, got %s", appEntry.Lineage.Branch, backEntry.Lineage.Branch)
	}
	// The app copy is now departed with a return candidate pointing to backEntry (never blocked by the older cleanup).
	appNow, _ := findEntryExact(inv, LocalName(), appKey)
	if appNow.Departure == nil || appNow.Departure.Key != backKey {
		t.Fatalf("expected app copy departed to %s, got %+v", backKey, appNow.Departure)
	}
}

func TestDeleteOldCopyClaudeToCodexMoveBackAndSafetyGuards(t *testing.T) {
	a, _ := setupDeleteFixture(t)
	ctx := context.Background()

	inv := a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	claudeEntry := findDemoEntry(t, inv, "claude", "Find the codeword")

	// Move/continue Claude -> Codex.
	opt := a.DefaultOptions()
	opt.TargetDir = claudeEntry.Session.CWD
	inv, p, _ := moveEntry(t, a, inv, claudeEntry, "codex", opt)
	codexKey := p.Placement.Key.String()
	claudeKey := claudeEntry.Session.Key.String()

	// Test Fork refusal: a forked move leaves Departure.Status == "forked" (never an old copy).
	forkOpt := a.DefaultOptions()
	forkOpt.TargetDir = claudeEntry.Session.CWD
	forkOpt.Fork = true
	codexEntry, _ := findEntryExact(inv, LocalName(), codexKey)
	inv, _, _ = moveEntry(t, a, inv, codexEntry, "claude", forkOpt)
	codexForked, _ := findEntryExact(inv, LocalName(), codexKey)
	if _, err := a.DeleteOldCopy(ctx, inv, LocalName(), codexForked.Session.Key.String(), DeleteOldCopyOptions{}); err == nil {
		t.Fatal("expected refusing to delete non-departed / forked session")
	}

	// Test Unverified Active Copy refusal & Force override: remove codexEntry temporarily from inv slice.
	invNoActive := *inv
	invNoActive.Entries = slices.DeleteFunc(slices.Clone(inv.Entries), func(e Entry) bool {
		return e.Session.Key.String() == codexKey
	})
	if _, err := a.DeleteOldCopy(ctx, &invNoActive, LocalName(), claudeKey, DeleteOldCopyOptions{}); err == nil || !strings.Contains(err.Error(), "unverified-active-copy:") {
		t.Fatalf("expected unverified-active-copy error, got %v", err)
	}

	// Test Diverged refusal & Force override: simulate newer user message appended to old Claude copy.
	f, err := os.OpenFile(claudeEntry.Session.Path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("\n{\"parentUuid\":\"a2\",\"isSidechain\":false,\"userType\":\"external\",\"cwd\":" +
		`"` + filepath.ToSlash(claudeEntry.Session.CWD) + `"` +
		",\"sessionId\":\"" + string(claudeEntry.Session.Key.Session) + "\",\"version\":\"2.1.284\",\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":\"late turn\"},\"uuid\":\"u_late\",\"timestamp\":\"2026-10-01T11:00:00.000Z\"}\n")
	f.Close()

	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	if _, err := a.DeleteOldCopy(ctx, inv, LocalName(), claudeKey, DeleteOldCopyOptions{}); err == nil || !strings.Contains(err.Error(), "diverged-old-copy:") {
		t.Fatalf("expected diverged-old-copy error, got %v", err)
	}

	// Delete with Force: true after diverged warning.
	res, err := a.DeleteOldCopy(ctx, inv, LocalName(), claudeKey, DeleteOldCopyOptions{Force: true})
	if err != nil {
		t.Fatalf("DeleteOldCopy force on diverged: %v", err)
	}
	if res.DeletedFiles == 0 {
		t.Fatal("expected deleted files > 0")
	}
	for _, gone := range []string{claudeEntry.Session.Path, lineage.PathFor(claudeEntry.Session.Path)} {
		if _, statErr := os.Stat(gone); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected %s deleted, err=%v", gone, statErr)
		}
	}

	// Moving Codex copy back to Claude Code works cleanly as a new session on the same branch.
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	codexNow, _ := findEntryExact(inv, LocalName(), codexKey)
	for _, r := range codexNow.Returns {
		if r.Key == claudeKey {
			t.Fatalf("expected cleaned Claude copy %s retired from Returns: %+v", claudeKey, codexNow.Returns)
		}
	}
	backOpt := a.DefaultOptions()
	backOpt.TargetDir = codexNow.Session.CWD
	inv, backPlan, _ := moveEntry(t, a, inv, codexNow, "claude", backOpt)
	backClaude, ok := findEntryExact(inv, LocalName(), backPlan.Placement.Key.String())
	if !ok || backClaude.Lineage == nil || backClaude.Lineage.Branch != codexNow.Lineage.Branch {
		t.Fatalf("expected returned Claude copy on same branch %s, got ok=%v %+v", codexNow.Lineage.Branch, ok, backClaude.Lineage)
	}
}

func TestDeleteOldCopyRefusesLiveEvenWithForceAndMultiHopCRDT(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("flock test requires POSIX")
	}
	a, home := setupDeleteFixture(t)
	ctx := context.Background()

	inv := a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	claudeEntry := findDemoEntry(t, inv, "claude", "Find the codeword")

	// Hop 1: Claude -> agy CLI
	opt1 := a.DefaultOptions()
	opt1.TargetStore = "antigravity-cli"
	opt1.TargetDir = claudeEntry.Session.CWD
	inv, p1, _ := moveEntry(t, a, inv, claudeEntry, "antigravity", opt1)
	cliKey := p1.Placement.Key.String()
	cliID := string(p1.Placement.Key.Session)

	// Hop 2: agy CLI -> Antigravity app
	cliEntry, _ := findEntryExact(inv, LocalName(), cliKey)
	opt2 := a.DefaultOptions()
	opt2.TargetStore = "antigravity"
	opt2.TargetDir = cliEntry.Session.CWD
	inv, p2, _ := moveEntry(t, a, inv, cliEntry, "antigravity", opt2)
	appKey := p2.Placement.Key.String()

	// Lock the intermediate CLI copy with flock via perl and verify Force: true still refuses!
	lockPath := filepath.Join(home, ".gemini", "antigravity-cli", "presence", cliID+".lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("perl", "-e", `use Fcntl qw(:flock); open(my $f, ">", $ARGV[0]) or die; flock($f, LOCK_EX) or die; print "locked\n"; $| = 1; sleep 30`, lockPath)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Skip("perl is not available")
	}
	locked := true
	stopLock := func() {
		if locked {
			locked = false
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
	defer stopLock()
	if line, _ := bufio.NewReader(out).ReadString('\n'); !strings.HasPrefix(line, "locked") {
		t.Fatal("lock not acquired")
	}

	if _, err := a.DeleteOldCopy(ctx, inv, LocalName(), cliKey, DeleteOldCopyOptions{Force: true}); !errors.Is(err, agent.ErrLive) {
		t.Fatalf("expected ErrLive even with Force: true, got %v", err)
	}
	stopLock()

	// Now delete intermediate agy CLI old copy cleanly while Claude (hop 1 source) stays intact.
	if _, err := a.DeleteOldCopy(ctx, inv, LocalName(), cliKey, DeleteOldCopyOptions{}); err != nil {
		t.Fatalf("DeleteOldCopy after closing lock: %v", err)
	}

	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	appEntry, _ := findEntryExact(inv, LocalName(), appKey)
	if _, ok := findEntryExact(inv, LocalName(), cliKey); ok {
		t.Fatal("expected deleted intermediate CLI copy to vanish")
	}
	if _, ok := findEntryExact(inv, LocalName(), claudeEntry.Session.Key.String()); !ok {
		t.Fatal("expected original Claude copy to remain")
	}
	// appEntry.Returns should retire cliKey while keeping Claude as a return candidate!
	var hasClaude, hasCLI bool
	for _, r := range appEntry.Returns {
		if r.Key == cliKey {
			hasCLI = true
		}
		if r.Key == claudeEntry.Session.Key.String() {
			hasClaude = true
		}
	}
	if hasCLI || !hasClaude {
		t.Fatalf("unexpected returns after middle cleanup: %+v", appEntry.Returns)
	}

	// Verify CRDT Merge between Claude's manifest and App's manifest (with Cleanups) succeeds cleanly.
	claudeNow, _ := findEntryExact(inv, LocalName(), claudeEntry.Session.Key.String())
	merged := appEntry.Lineage.Clone()
	if err := merged.Merge(claudeNow.Lineage); err != nil {
		t.Fatalf("CRDT Merge failed with Cleanups: %v", err)
	}
}
