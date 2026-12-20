package journal

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

type failingReceiptFS struct {
	host.FS
	fail bool
}

func (f *failingReceiptFS) WriteFile(path string, b []byte, perm os.FileMode) error {
	if f.fail {
		f.fail = false
		return errors.New("source offline")
	}
	return f.FS.WriteFile(path, b, perm)
}
func TestReceiptAcknowledgementRecoversWithoutNativeWrite(t *testing.T) {
	state, data := t.TempDir(), t.TempDir()
	native := filepath.Join(data, "conversation.jsonl")
	os.WriteFile(native, []byte("native bytes"), 0600)
	m := lineage.New("family")
	m.Upsert(lineage.Replica{Key: agent.SessionKey{Agent: "claude", Session: "session"}, Endpoint: "source", Location: "source"})
	j, _ := New(state, KindMove, "receipt")
	offline := &failingReceiptFS{FS: host.LocalFS(), fail: true}
	if err := j.WriteReceipt(offline, "source", lineage.PathFor(native), m.Encode(), false); err == nil {
		t.Fatal("fault not triggered")
	}
	disk, err := Load(state, j.ID)
	if err != nil || !disk.PendingReceipts() {
		t.Fatal("pending ack not durable", err)
	}
	if err = disk.RecoverReceipts(func(string) (host.FS, error) { return host.LocalFS(), nil }); err != nil {
		t.Fatal(err)
	}
	if disk.PendingReceipts() {
		t.Fatal("ack still pending")
	}
	raw, _ := os.ReadFile(native)
	if string(raw) != "native bytes" {
		t.Fatal("ack recovery rewrote transcript")
	}
	if err = disk.RecoverReceipts(func(string) (host.FS, error) { return host.LocalFS(), nil }); err != nil {
		t.Fatal("duplicate ack", err)
	}
}

func TestReceiptUnionPreservesOtherDestinationAcknowledgement(t *testing.T) {
	state, data := t.TempDir(), t.TempDir()
	native := filepath.Join(data, "native.jsonl")
	os.WriteFile(native, []byte("native"), 0600)
	base := lineage.New("receipt-union")
	key := agent.SessionKey{Agent: "claude", Session: "original"}
	base.Upsert(lineage.Replica{Endpoint: "A", Location: "A", Key: key})
	first, second := base.Clone(), base.Clone()
	first.Upsert(lineage.Replica{Endpoint: "B", Location: "B", Key: key})
	second.Upsert(lineage.Replica{Endpoint: "C", Location: "C", Key: key})
	j1, _ := New(state, KindMove, "first")
	j2, _ := New(state, KindMove, "second")
	if err := j1.WriteReceipt(host.LocalFS(), "A", lineage.PathFor(native), first.Encode(), false); err != nil {
		t.Fatal(err)
	}
	// Both bodies were created from the same old source metadata.
	if err := j2.WriteReceipt(host.LocalFS(), "A", lineage.PathFor(native), second.Encode(), false); err != nil {
		t.Fatal(err)
	}
	actual, err := lineage.Read(host.LocalFS(), native)
	if err != nil || len(actual.Replicas) != 3 {
		t.Fatalf("another acknowledgement was lost: %v %+v", err, actual)
	}
	if _, err = os.Stat(lineage.PathFor(native) + ".receipt-lock"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("receipt lock was left behind")
	}
}

func TestReceiptLockKeepsBusyAckDurableAndRecoversOwnCrash(t *testing.T) {
	state, data := t.TempDir(), t.TempDir()
	native := filepath.Join(data, "native.jsonl")
	os.WriteFile(native, []byte("native"), 0600)
	path := lineage.PathFor(native)
	m := lineage.New("lock-test")
	m.Upsert(lineage.Replica{Endpoint: "A", Location: "A", Key: agent.SessionKey{Agent: "claude", Session: "original"}})
	j, _ := New(state, KindMove, "locked receipt")
	os.WriteFile(path+".receipt-lock", []byte("another-operation"), 0600)
	if err := j.WriteReceipt(host.LocalFS(), "A", path, m.Encode(), false); err == nil || !j.PendingReceipts() {
		t.Fatal("busy receipt was neither blocked nor made recoverable")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("locked metadata was overwritten")
	}
	// Simulate this operation's crash after acquiring ownership, before writing.
	os.WriteFile(path+".receipt-lock", []byte(j.ID), 0600)
	disk, err := Load(state, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = disk.RecoverReceipts(func(string) (host.FS, error) { return host.LocalFS(), nil }); err != nil {
		t.Fatal(err)
	}
	if disk.PendingReceipts() {
		t.Fatal("owned stale lock could not recover")
	}
}

func TestReceiptRetryDoesNotBlessLaterNativeWorkForUndo(t *testing.T) {
	state, data := t.TempDir(), t.TempDir()
	native := filepath.Join(data, "native.jsonl")
	j, _ := New(state, KindMove, "ack pending")
	if err := j.WriteFile(host.LocalFS(), "A", native, []byte("native original"), 0600); err != nil {
		t.Fatal(err)
	}
	m := lineage.New("later-native")
	m.Upsert(lineage.Replica{Endpoint: "A", Location: "A", Key: agent.SessionKey{Agent: "claude", Session: "original"}})
	offline := &failingReceiptFS{FS: host.LocalFS(), fail: true}
	if err := j.WriteReceipt(offline, "A", lineage.PathFor(native), m.Encode(), false); err == nil {
		t.Fatal("fault not triggered")
	}
	if err := j.Seal(func(string) (host.FS, error) { return host.LocalFS(), nil }); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(native, []byte("native original plus later authored work"), 0600)
	if err := j.RecoverReceipts(func(string) (host.FS, error) { return host.LocalFS(), nil }); err != nil {
		t.Fatal(err)
	}
	if err := j.Changed(context.Background(), Files(func(string) (host.FS, error) { return host.LocalFS(), nil })); !errors.Is(err, ErrChanged) {
		t.Fatal("metadata recovery blessed later native work for destructive undo", err)
	}
}

func TestUnreachableSourceReceiptIsDurableBeforeConnection(t *testing.T) {
	state, data := t.TempDir(), t.TempDir()
	native := filepath.Join(data, "conversation.jsonl")
	if err := os.WriteFile(native, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	m := lineage.New("offline")
	j, err := New(state, KindMove, "offline source")
	if err != nil {
		t.Fatal(err)
	}
	if err = j.WriteReceipt(nil, "source", lineage.PathFor(native), m.Encode(), false); err == nil {
		t.Fatal("unreachable receipt claimed applied")
	}
	j, err = Load(state, j.ID)
	if err != nil || !j.PendingReceipts() {
		t.Fatal("lost notice receipt", err)
	}
	if err = j.RecoverReceipts(func(string) (host.FS, error) { return host.LocalFS(), nil }); err != nil {
		t.Fatal(err)
	}
	if j.PendingReceipts() {
		t.Fatal("receipt not delivered")
	}
	b, _ := os.ReadFile(native)
	if string(b) != "untouched" {
		t.Fatal("recovery changed native history")
	}
}

// keepBothReceipt is the source's lineage after an earlier move (on branch "old" after a
// fork), and the receipt a keep-both move of that source writes once its history changed:
// the same records plus a branch growing from "old".
func keepBothReceipt(t *testing.T) (current, receipt *lineage.Manifest) {
	t.Helper()
	key := agent.SessionKey{Agent: "antigravity", Session: "source"}
	base := lineage.New("keep-both")
	base.Upsert(lineage.Replica{Endpoint: "here", Location: "here", Key: agent.SessionKey{Agent: "claude", Session: "first"}})
	old := base.Fork("earlier-move", nil)
	base.Branch = old
	base.Upsert(lineage.Replica{Endpoint: "here", Location: "here", Key: key, Line: old})
	current = base.Clone()
	receipt = base.Clone()
	line := receipt.Fork("keep-both/rewritten", nil)
	receipt.Branch = line
	receipt.Upsert(lineage.Replica{Endpoint: "here", Location: "here", Key: key, Line: line})
	receipt.Upsert(lineage.Replica{Endpoint: "here", Location: "here", Key: agent.SessionKey{Agent: "claude", Session: "kept-both"}, Line: line})
	return current, receipt
}

func TestReceiptAddsKeepBothBranchAfterEarlierMove(t *testing.T) {
	state, data := t.TempDir(), t.TempDir()
	native := filepath.Join(data, "source.jsonl")
	os.WriteFile(native, []byte("native"), 0600)
	current, receipt := keepBothReceipt(t)
	os.WriteFile(lineage.PathFor(native), current.Encode(), 0600)
	j, _ := New(state, KindContinue, "keep both")
	if err := j.WriteReceipt(host.LocalFS(), "here", lineage.PathFor(native), receipt.Encode(), false); err != nil {
		t.Fatalf("keep-both receipt refused: %v", err)
	}
	got, err := lineage.Read(host.LocalFS(), native)
	if err != nil {
		t.Fatal(err)
	}
	if got.Branch != receipt.Branch || len(got.Branches) != 3 || len(got.Replicas) != 4 {
		t.Fatalf("branch %s (want %s), %d branches, %d replicas", got.Branch, receipt.Branch, len(got.Branches), len(got.Replicas))
	}
	if c := j.Counts(); c.Pending != 0 || c.Applied != 1 {
		t.Fatalf("counts %+v", c)
	}
}

// The journal of the real-world case: the receipt failed with the old check and stayed
// pending. lineage retry must now write it.
func TestReceiptRetryResolvesPendingKeepBothReceipt(t *testing.T) {
	state, data := t.TempDir(), t.TempDir()
	native := filepath.Join(data, "source.jsonl")
	os.WriteFile(native, []byte("native"), 0600)
	current, receipt := keepBothReceipt(t)
	os.WriteFile(lineage.PathFor(native), current.Encode(), 0600)
	j, _ := New(state, KindContinue, "keep both")
	j.Receipts = append(j.Receipts, Receipt{Machine: "here", Path: lineage.PathFor(native), Body: receipt.Encode()})
	must(t, j.Save())
	disk, err := Load(state, j.ID)
	if err != nil || !disk.PendingReceipts() {
		t.Fatal("pending receipt not saved", err)
	}
	if err := disk.RecoverReceipts(func(string) (host.FS, error) { return host.LocalFS(), nil }); err != nil {
		t.Fatalf("retry: %v", err)
	}
	if disk.PendingReceipts() {
		t.Fatal("still pending")
	}
	if got, _ := lineage.Read(host.LocalFS(), native); got.Branch != receipt.Branch {
		t.Fatal("source not moved on to the keep-both branch")
	}
}

// A receipt made before the session was acknowledged further along keeps the session where
// it is and adds only its own records.
func TestReceiptBehindCurrentBranchKeepsCurrent(t *testing.T) {
	state, data := t.TempDir(), t.TempDir()
	native := filepath.Join(data, "source.jsonl")
	os.WriteFile(native, []byte("native"), 0600)
	older, newer := keepBothReceipt(t)
	older.Upsert(lineage.Replica{Endpoint: "there", Location: "there", Key: agent.SessionKey{Agent: "codex", Session: "elsewhere"}, Line: older.Branch})
	os.WriteFile(lineage.PathFor(native), newer.Encode(), 0600)
	j, _ := New(state, KindMove, "late receipt")
	if err := j.WriteReceipt(host.LocalFS(), "here", lineage.PathFor(native), older.Encode(), false); err != nil {
		t.Fatal(err)
	}
	got, _ := lineage.Read(host.LocalFS(), native)
	if got.Branch != newer.Branch || len(got.Replicas) != 5 {
		t.Fatalf("branch %s (want %s), %d replicas", got.Branch, newer.Branch, len(got.Replicas))
	}
}

// Branches that do not grow from one another are a real conflict: the error says so and
// names the command; --skip-conflicts drops the receipt without writing.
func TestReceiptUnrelatedBranchConflictCanBeSkipped(t *testing.T) {
	state, data := t.TempDir(), t.TempDir()
	native := filepath.Join(data, "source.jsonl")
	os.WriteFile(native, []byte("native"), 0600)
	base := lineage.New("siblings")
	base.Upsert(lineage.Replica{Endpoint: "here", Location: "here", Key: agent.SessionKey{Agent: "claude", Session: "s"}})
	one, two := base.Clone(), base.Clone()
	one.Branch = one.Fork("one", nil)
	two.Branch = two.Fork("two", nil)
	os.WriteFile(lineage.PathFor(native), one.Encode(), 0600)
	j, _ := New(state, KindMove, "conflict")
	err := j.WriteReceipt(host.LocalFS(), "here", lineage.PathFor(native), two.Encode(), false)
	if !errors.Is(err, ErrBranchConflict) || !strings.Contains(err.Error(), "hopsesh lineage retry "+j.ID+" --skip-conflicts") {
		t.Fatalf("want an actionable branch conflict, got %v", err)
	}
	if err := j.RecoverReceipts(func(string) (host.FS, error) { return host.LocalFS(), nil }); !errors.Is(err, ErrBranchConflict) {
		t.Fatalf("plain retry: %v", err)
	}
	if err := j.RecoverReceiptsOpts(context.Background(), Files(func(string) (host.FS, error) { return host.LocalFS(), nil }), RecoverOptions{SkipConflicts: true}); err != nil {
		t.Fatal(err)
	}
	if c := j.Counts(); c.Pending != 0 || c.Skipped != 1 {
		t.Fatalf("counts %+v", c)
	}
	if got, _ := lineage.Read(host.LocalFS(), native); got.Branch != one.Branch {
		t.Fatal("a skipped receipt changed the session's lineage")
	}
}
