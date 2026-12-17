package move

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
)

func TestRollbackFailedCleansPlacedFilesAndOperationRecord(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	srcFile := filepath.Join(dir, "staged.txt")
	dstFile := filepath.Join(dir, "dest", "session.jsonl")
	if err := os.WriteFile(srcFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	j, err := journal.New(stateDir, journal.KindMove, "test move")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Place("local", srcFile, dstFile, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dstFile); err != nil {
		t.Fatalf("expected dstFile placed before rollback: %v", err)
	}
	opID := "op-rollback-test"
	env := Env{StateDir: stateDir}
	if err := os.MkdirAll(filepath.Dir(operationPath(env, opID)), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(operationPath(env, opID), []byte(`{"phase":"native"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	local := &host.Machine{Name: "local", Local: true}
	p := &Plan{OperationID: opID}
	in := Input{Source: Side{Machine: local}, Target: Side{Machine: local}}
	res := &Result{Journal: j.ID}
	cause := errors.New("destination changed after native installation")

	got := rollbackFailed(context.Background(), p, in, env, j, res, cause)
	if !errors.Is(got, cause) {
		t.Fatalf("got err %v, want %v", got, cause)
	}
	if _, err := os.Stat(dstFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected placed dstFile removed after rollback, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "journal", j.ID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected journal dir removed after rollback, stat err = %v", err)
	}
	if _, err := os.Stat(operationPath(env, opID)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected operation record removed after rollback, stat err = %v", err)
	}
	if res.Journal != "" {
		t.Fatalf("expected res.Journal cleared after rollback, got %q", res.Journal)
	}
}

func TestRollbackFailedPreservesFailpointCrash(t *testing.T) {
	dir := t.TempDir()
	stateDir := filepath.Join(dir, "state")
	srcFile := filepath.Join(dir, "staged.txt")
	dstFile := filepath.Join(dir, "dest", "session.jsonl")
	if err := os.WriteFile(srcFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	j, err := journal.New(stateDir, journal.KindMove, "test failpoint")
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Place("local", srcFile, dstFile, 0o600); err != nil {
		t.Fatal(err)
	}
	local := &host.Machine{Name: "local", Local: true}
	in := Input{Source: Side{Machine: local}, Target: Side{Machine: local}}
	cause := errors.New("injected crash")

	got := rollbackFailed(context.Background(), &Plan{}, in, Env{StateDir: stateDir}, j, &Result{Journal: j.ID}, errFailpoint{err: cause})
	if !errors.Is(got, cause) {
		t.Fatalf("got err %v, want %v", got, cause)
	}
	if _, err := os.Stat(dstFile); err != nil {
		t.Fatalf("expected failpoint to keep placed file for crash recovery, stat err = %v", err)
	}
	// Verify local host FS still reads it cleanly.
	if b, err := host.LocalFS().ReadFile(dstFile, 1024); err != nil || string(b) != "hello" {
		t.Fatalf("unexpected file content after failpoint: %q, %v", string(b), err)
	}
}

func TestWithProgressDetailClampsPercent(t *testing.T) {
	var got []ProgressUpdate
	ctx := WithProgressDetail(context.Background(), func(u ProgressUpdate) {
		got = append(got, u)
	})
	emitProgress(ctx, Env{}, ProgressUpdate{Label: "a", Percent: -5})
	emitProgress(ctx, Env{}, ProgressUpdate{Label: "b", Percent: 50})
	emitProgress(ctx, Env{}, ProgressUpdate{Label: "c", Percent: 140})
	if len(got) != 3 {
		t.Fatalf("expected 3 updates, got %d", len(got))
	}
	if got[0].Percent != 0 || got[1].Percent != 50 || got[2].Percent != 100 {
		t.Fatalf("unexpected percents: %+v", got)
	}
}
