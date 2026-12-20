package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/agents/claude"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// relocateLikeClaudeCode does what Claude Code does when a session changes its working
// folder: the transcript and its side folder move to the new folder's project, with a
// relocated record, and hopsesh's files stay where they were.
func relocateLikeClaudeCode(t *testing.T, e Entry, cwd string) string {
	t.Helper()
	if err := os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	sid := string(e.Session.Key.Session)
	project := filepath.Join(filepath.Dir(filepath.Dir(e.Session.Path)), claude.Slug(cwd))
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(project, sid+".jsonl")
	if err := os.Rename(e.Session.Path, moved); err != nil {
		t.Fatal(err)
	}
	if side := filepath.Join(filepath.Dir(e.Session.Path), sid); dirExists(side) {
		if err := os.Rename(side, filepath.Join(project, sid)); err != nil {
			t.Fatal(err)
		}
	}
	rec, _ := json.Marshal(map[string]any{"type": "relocated", "sessionId": sid, "relocatedCwd": cwd})
	f, err := os.OpenFile(moved, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(append(rec, '\n')); err != nil {
		t.Fatal(err)
	}
	return moved
}

func dirExists(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

// A Claude Code session continued in Codex, then moved to another folder by Claude Code:
// the scan moves its lineage after the transcript (journaled), so its family, its departure
// and the old-copy cleanup still find it.
func TestScanMovesLineageAfterATranscriptClaudeCodeMoved(t *testing.T) {
	a, home := setupDeleteFixture(t)
	ctx := context.Background()
	inv := a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	claudeEntry := findDemoEntry(t, inv, "claude", "Find the codeword")
	opt := a.DefaultOptions()
	opt.TargetDir = claudeEntry.Session.CWD
	inv, p, _ := moveEntry(t, a, inv, claudeEntry, "codex", opt)
	claudeKey, codexKey := claudeEntry.Session.Key.String(), p.Placement.Key.String()
	before, ok := findEntryExact(inv, LocalName(), claudeKey)
	if !ok || before.Lineage == nil || before.Departure == nil {
		t.Fatalf("the Claude copy before: ok=%v %+v", ok, before.Departure)
	}
	family := before.Lineage.Family
	oldPath := before.Session.Path
	var sides []string
	for _, at := range []func(string) string{lineage.PathFor, lineage.TreePathFor} {
		if _, err := os.Stat(at(oldPath)); err == nil {
			sides = append(sides, at(oldPath))
		}
	}
	if len(sides) == 0 {
		t.Fatal("no hopsesh file beside the Claude transcript")
	}

	moved := relocateLikeClaudeCode(t, before, filepath.Join(home, "git", "elsewhere"))
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})

	after, ok := findEntryExact(inv, LocalName(), claudeKey)
	if !ok || after.Session.Path != moved {
		t.Fatalf("the moved Claude copy: ok=%v path=%s", ok, after.Session.Path)
	}
	if after.Lineage == nil || after.Lineage.Family != family || after.Departure == nil {
		t.Fatalf("its lineage after the move: %+v departure=%+v err=%s", after.Lineage, after.Departure, after.LineageError)
	}
	for _, old := range sides {
		if _, err := os.Stat(old); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left behind: %v", old, err)
		}
		if _, err := os.Stat(filepath.Join(filepath.Dir(moved), filepath.Base(old))); err != nil {
			t.Fatalf("%s not beside the transcript: %v", filepath.Base(old), err)
		}
	}
	var strays []StrayLineage
	for _, m := range inv.Machines {
		for _, st := range m.Agents {
			strays = append(strays, st.Strays...)
		}
	}
	if len(strays) != len(sides) || strays[0].Moved == "" || strays[0].Journal == "" {
		t.Fatalf("strays %+v", strays)
	}
	b, err := os.ReadFile(filepath.Join(journal.Dir(a.StateDir), strays[0].Journal, "journal.json"))
	if err != nil || !strings.Contains(string(b), `"kind": "`+journal.KindRelocate+`"`) {
		t.Fatalf("journal: %v %s", err, b)
	}
	codex, ok := findEntryExact(inv, LocalName(), codexKey)
	if !ok || codex.Lineage == nil || codex.Lineage.Family != family {
		t.Fatalf("the Codex copy's family: ok=%v", ok)
	}
	returns := false
	for _, r := range codex.Returns {
		returns = returns || r.Key == claudeKey
	}
	if !returns {
		t.Fatalf("the Codex copy does not offer a return to the moved Claude copy: %+v", codex.Returns)
	}

	// Scanning again finds nothing left to move.
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	for _, m := range inv.Machines {
		for _, st := range m.Agents {
			if len(st.Strays) > 0 {
				t.Fatalf("strays again: %+v", st.Strays)
			}
		}
	}

	// Cleanup sees the moved copy as the old copy of the family and removes it, lineage too.
	res, err := a.DeleteOldCopy(ctx, inv, LocalName(), claudeKey, DeleteOldCopyOptions{})
	if err != nil || res.DeletedFiles == 0 {
		t.Fatalf("delete old copy: %v %+v", err, res)
	}
	for _, gone := range []string{moved, lineage.PathFor(moved)} {
		if _, err := os.Stat(gone); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s not deleted: %v", gone, err)
		}
	}
}

// A lineage file beside a transcript that only shares the session's name is not taken.
func TestScanLeavesAStrayThatNamesAnotherSession(t *testing.T) {
	a, home := setupDeleteFixture(t)
	ctx := context.Background()
	inv := a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	e := findDemoEntry(t, inv, "claude", "Find the codeword")
	other := lineage.New("someone-else")
	other.Upsert(lineage.Replica{Location: LocalName(), Key: agent.SessionKey{Agent: "claude", Session: "another-session"}})
	if err := os.WriteFile(lineage.PathFor(e.Session.Path), other.Encode(), 0o600); err != nil {
		t.Fatal(err)
	}
	moved := relocateLikeClaudeCode(t, e, filepath.Join(home, "git", "elsewhere"))
	inv = a.Scan(ctx, ScanOptions{NoCache: true, Hosts: []string{LocalName()}})
	if _, err := os.Stat(lineage.PathFor(moved)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("moved a lineage of another session: %v", err)
	}
	var problem string
	for _, m := range inv.Machines {
		for _, st := range m.Agents {
			for _, s := range st.Strays {
				if s.Moved != "" {
					t.Fatalf("moved %+v", s)
				}
				problem = s.Problem
			}
		}
	}
	if !strings.Contains(problem, "does not name this session") {
		t.Fatalf("problem %q", problem)
	}
}

// The movement notice hook gets the transcript's new path from Claude Code before any scan
// moved the lineage: it reads the lineage where the last scan saw it.
func TestMovementNoticeFindsLineageBesideTheTranscriptsOldPath(t *testing.T) {
	t.Setenv("HOPSESH_MACHINE", "alice-desktop")
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	a, g, from, _, _, _ := movementFixture(t)
	path := filepath.Join(root, "projects", "test", "alice-session.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("native history\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lineage.PathFor(path), g.Encode(), 0o600); err != nil {
		t.Fatal(err)
	}
	a.cacheMovement(Entry{Session: agent.Summary{Key: g.Replica(from).Key, Path: path}, Lineage: g, Movement: a.movementNotice(g, from, nil)})
	moved := filepath.Join(root, "projects", "elsewhere", "alice-session.jsonl")
	if err := os.MkdirAll(filepath.Dir(moved), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, moved); err != nil {
		t.Fatal(err)
	}
	s, err := a.SessionMovementNoticeForPath(context.Background(), "claude", "", "alice-session", moved)
	if err != nil || !strings.Contains(s, "Prepared in Codex on bob-laptop") {
		t.Fatalf("notice after Claude Code moved the transcript: %q %v", s, err)
	}
	// The old transcript back too: the lineage beside it is that one's.
	if err := os.WriteFile(path, []byte("native history\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, _ := a.SessionMovementNoticeForPath(context.Background(), "claude", "", "alice-session", moved); s != "" {
		t.Fatalf("notice for the other transcript: %q", s)
	}
}
