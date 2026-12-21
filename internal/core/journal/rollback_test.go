package journal

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// A rollback that stops part way leaves the writes it reversed marked, so the undo that
// finishes it reverses only the rest: an append already cut out is not cut again (which
// would fail, its bytes being gone), and a file put back is not taken for later work.
func TestRollbackPartialThenUndoFinishes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows ignores a folder's permission bits")
	}
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	state, data := t.TempDir(), t.TempDir()
	fsys := host.LocalFS()
	reach := Files(func(string) (host.FS, error) { return fsys, nil })
	log := filepath.Join(data, "log.jsonl")
	old := filepath.Join(data, "old.json")
	must(t, os.WriteFile(log, []byte("a\n"), 0o600))
	must(t, os.WriteFile(old, []byte("old"), 0o600))
	locked := filepath.Join(data, "locked")
	must(t, os.MkdirAll(locked, 0o755))

	j, err := New(state, KindContinue, "family")
	must(t, err)
	must(t, j.Append(fsys, "here", log, []byte("mine\n"), agent.AppendOptions{}))
	must(t, j.WriteFile(fsys, "here", old, []byte("new"), 0o600))
	stuck := filepath.Join(locked, "child.jsonl")
	must(t, j.WriteFile(fsys, "here", stuck, []byte("child"), 0o600))
	must(t, os.Chmod(locked, 0o500))
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

	cause := errors.New("writing child 3: boom")
	if err := j.Rollback(ctx, reach, cause); err == nil {
		t.Fatal("rollback reported done while a file could not be removed")
	}
	back, err := Load(state, j.ID)
	must(t, err)
	if back.Undone || back.RolledBack || back.Failure != cause.Error() {
		t.Fatalf("partial rollback: undone=%v rolledBack=%v failure=%q", back.Undone, back.RolledBack, back.Failure)
	}
	for _, e := range back.Entries {
		if want := e.Path != stuck; e.Reverted != want {
			t.Fatalf("%s reverted=%v, want %v", e.Path, e.Reverted, want)
		}
	}
	if b, _ := os.ReadFile(log); string(b) != "a\n" {
		t.Fatalf("append not cut out: %q", b)
	}
	if b, _ := os.ReadFile(old); string(b) != "old" {
		t.Fatalf("replaced file not put back: %q", b)
	}
	// Unforced, as the user runs hopsesh undo: nothing counts as changed since.
	must(t, os.Chmod(locked, 0o755))
	if err := back.Changed(ctx, reach); err != nil {
		t.Fatalf("after a partial rollback: %v", err)
	}
	must(t, back.Undo(ctx, reach, false))
	if _, err := os.Stat(stuck); !os.IsNotExist(err) {
		t.Fatalf("the file left by the rollback is still there: %v", err)
	}
	if b, _ := os.ReadFile(log); string(b) != "a\n" {
		t.Fatalf("pre-existing file changed by the second undo: %q", b)
	}
	if b, _ := os.ReadFile(old); string(b) != "old" {
		t.Fatalf("pre-existing file changed by the second undo: %q", b)
	}
	if _, err := os.Stat(locked); err != nil {
		t.Fatalf("a folder that was there before was removed: %v", err)
	}
}

// An append the operation recorded but never made (it stopped first) is nothing to undo.
func TestUndoAppendThatNeverHappened(t *testing.T) {
	state, data := t.TempDir(), t.TempDir()
	fsys := host.LocalFS()
	log := filepath.Join(data, "log.jsonl")
	must(t, os.WriteFile(log, []byte("a\n"), 0o600))
	j, err := New(state, KindMove, "killed")
	must(t, err)
	must(t, j.record(Entry{Op: OpAppend, Machine: "here", Path: log, Size: 2, Len: 5, Sum: "00"}))
	must(t, j.Rollback(ctx, Files(func(string) (host.FS, error) { return fsys, nil }), errors.New("killed")))
	if b, _ := os.ReadFile(log); string(b) != "a\n" {
		t.Fatalf("file changed: %q", b)
	}
	if !j.Undone || !j.RolledBack {
		t.Fatalf("undone=%v rolledBack=%v", j.Undone, j.RolledBack)
	}
}

// Place records a replace before it moves the old file aside: an undo after it stopped
// right after recording finds the old file still in place and leaves it.
func TestPlaceRecordedBeforeMovingOldFile(t *testing.T) {
	state, data := t.TempDir(), t.TempDir()
	fsys := host.LocalFS()
	dst := filepath.Join(data, "session.jsonl")
	must(t, os.WriteFile(dst, []byte("theirs"), 0o600))
	j, err := New(state, KindMove, "place")
	must(t, err)
	// What Place records first, as if it was killed before moving dst.
	must(t, j.record(Entry{Op: OpReplace, Machine: "here", Path: dst, Backup: j.backupName(dst)}))
	must(t, j.Undo(ctx, Files(func(string) (host.FS, error) { return fsys, nil }), true))
	if b, _ := os.ReadFile(dst); string(b) != "theirs" {
		t.Fatalf("pre-existing file: %q", b)
	}
}
