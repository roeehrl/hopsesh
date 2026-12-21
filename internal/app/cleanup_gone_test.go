package app

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/internal/core/lineage"
)

func findKind(p *CopyCleanupPlan, kind, key string) (CleanupCopy, bool) {
	for _, it := range p.Items {
		if it.Kind == kind && it.Key == key {
			return it, true
		}
	}
	return CleanupCopy{}, false
}

// Claude Code → Codex, then the Claude Code transcript is deleted (as Claude Desktop does),
// leaving hopsesh's lineage files. Cleaning up after the Codex copy offers those files and
// archives them (undo brings them back); naming the deleted copy by its id finds it too.
func TestCleanupOffersLineageLeftOfDeletedCopy(t *testing.T) {
	a, _ := setupDeleteFixture(t)
	ctx := context.Background()
	inv := a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	claudeEntry := findDemoEntry(t, inv, "claude", "Find the codeword")
	opt := a.DefaultOptions()
	opt.TargetDir = claudeEntry.Session.CWD
	inv, p, _ := moveEntry(t, a, inv, claudeEntry, "codex", opt)
	codexKey, claudeKey := p.Placement.Key.String(), claudeEntry.Session.Key.String()
	old, _ := findEntryExact(inv, LocalName(), claudeKey)
	side := lineage.PathFor(old.Session.Path)
	if err := os.Remove(old.Session.Path); err != nil {
		t.Fatal(err)
	}
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	if _, ok := findEntryExact(inv, LocalName(), claudeKey); ok {
		t.Fatal("deleted copy still listed")
	}
	active, _ := findEntryExact(inv, LocalName(), codexKey)
	plan, err := a.PlanCopyCleanup(ctx, inv, active, CopyCleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	it, ok := findKind(plan, "gone", claudeKey)
	if !ok || it.Action != CleanupArchive || it.Relation != RelationGone || it.Files == 0 {
		t.Fatalf("gone copy: %+v (found %v) in %+v", it, ok, plan.Items)
	}

	// Named by its id: nothing continues it but the newer Codex copy, which is never taken;
	// its files are offered all the same.
	gp, err := a.PlanGoneCopyCleanup(ctx, inv, Ref{Query: string(claudeEntry.Session.Key.Session)[:8]}, CopyCleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !gp.Active.Gone || gp.Active.Key != claudeKey {
		t.Fatalf("active: %+v", gp.Active)
	}
	if c, ok := findItem(gp, codexKey); !ok || c.Action != CleanupSkip || c.Relation != RelationNewer {
		t.Fatalf("newer copy: %+v (found %v)", c, ok)
	}
	if g, ok := findKind(gp, "gone", claudeKey); !ok || g.Action != CleanupArchive {
		t.Fatalf("named gone copy: %+v (found %v)", g, ok)
	}

	res, err := a.CleanupCopies(ctx, inv, plan, CopyCleanupOptions{})
	if err != nil || len(res.Done) != 1 || len(res.Failed) != 0 {
		t.Fatalf("cleanup: %v %+v", err, res)
	}
	if onDisk(side) {
		t.Fatal("lineage files still there")
	}
	if !onDisk(active.Session.Path) {
		t.Fatal("the active copy was touched")
	}
	if _, err := a.Undo(ctx, res.Journal, false); err != nil {
		t.Fatal(err)
	}
	if !onDisk(side) {
		t.Fatal("undo did not bring the lineage files back")
	}
}

// Antigravity → Claude Code, then the Claude Code copy is deleted: naming the Antigravity
// original (or the deleted copy) plans after the deleted copy. The original is the only
// conversation left, so it needs force, and the deleted copy's files are kept while it
// stays, so the copy can still be named.
func TestCleanupAfterDeletedDestinationNeedsForce(t *testing.T) {
	a, _ := setupDeleteFixture(t)
	ctx := context.Background()
	inv := a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	src := findDemoEntry(t, inv, "antigravity", "Speed up the search index")
	opt := a.DefaultOptions()
	opt.TargetDir = src.Session.CWD
	inv, p, _ := moveEntry(t, a, inv, src, "claude", opt)
	claudeKey, srcKey := p.Placement.Key.String(), src.Session.Key.String()
	moved, ok := findEntryExact(inv, LocalName(), claudeKey)
	if !ok {
		t.Fatal("moved copy not listed")
	}
	if err := os.Remove(moved.Session.Path); err != nil {
		t.Fatal(err)
	}
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	orig, ok := findEntryExact(inv, LocalName(), srcKey)
	if !ok {
		t.Fatal("original not listed")
	}
	plan, err := a.PlanCopyCleanup(ctx, inv, orig, CopyCleanupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.Active.Gone || plan.Active.Key != claudeKey {
		t.Fatalf("active: %+v", plan.Active)
	}
	o, ok := findItem(plan, srcKey)
	if !ok || o.Action != CleanupSkip || !o.NeedsForce || !strings.Contains(o.Reason, "deleted") {
		t.Fatalf("original: %+v (found %v) in %+v", o, ok, plan.Items)
	}
	if g, ok := findKind(plan, "gone", claudeKey); !ok || g.Action != CleanupSkip || g.NeedsForce {
		t.Fatalf("gone files: %+v (found %v)", g, ok)
	}
	if plan.Actionable() != 0 {
		t.Fatalf("unforced plan acts: %+v", plan.Items)
	}

	plan, err = a.PlanCopyCleanup(ctx, inv, orig, CopyCleanupOptions{Force: true})
	if err != nil {
		t.Fatal(err)
	}
	if o, _ := findItem(plan, srcKey); o.Action != CleanupArchive {
		t.Fatalf("forced original: %+v", o)
	}
	if g, _ := findKind(plan, "gone", claudeKey); g.Action != CleanupArchive {
		t.Fatalf("forced gone files: %+v", g)
	}
	res, err := a.CleanupCopies(ctx, inv, plan, CopyCleanupOptions{Force: true})
	if err != nil || len(res.Done) != 2 || len(res.Failed) != 0 {
		t.Fatalf("cleanup: %v %+v", err, res)
	}
	if onDisk(lineage.PathFor(moved.Session.Path)) {
		t.Fatal("lineage files still there")
	}
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	if _, ok := findEntryExact(inv, LocalName(), srcKey); ok {
		t.Fatal("original still listed")
	}
}
