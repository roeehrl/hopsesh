package grok

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/rewrite"
	"github.com/roeehrl/hopsesh/internal/testkit/fakegrok"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

type testRewriter struct {
	redact map[string]string
}

func (testRewriter) Text(s string, maps []agent.Mapping) string {
	var b strings.Builder
	if _, err := rewrite.Text(strings.NewReader(s), &b, maps); err != nil {
		return s
	}
	return b.String()
}

func (testRewriter) JSON(s string, maps []agent.Mapping) (string, error) {
	var b strings.Builder
	if _, err := rewrite.JSONL(strings.NewReader(s), &b, rewrite.Options{Mappings: maps}); err != nil {
		return "", err
	}
	return b.String(), nil
}

func (r testRewriter) Secrets(s string) string {
	for k, v := range r.redact {
		s = strings.ReplaceAll(s, k, v)
	}
	return s
}

func (r testRewriter) HasSecrets(b []byte) bool {
	s := string(b)
	for k := range r.redact {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

func TestReadWriteAndRecover(t *testing.T) {
	home := t.TempDir()
	grokDir := filepath.Join(home, ".grok")
	repo := filepath.Join(home, "git", "demo")
	ctx := context.Background()
	h := testHost(t, home)
	mod := New()
	in := agent.Install{
		Agent: id, Version: fakegrok.Version, Present: true, MainRoot: rootGrok,
		Roots: map[string]string{rootGrok: grokDir, rootCursor: filepath.Join(home, ".cursor")},
	}

	req := ir.WriteRequest{
		OperationID: "op-grok-write-1",
		Mode:        ir.WriteNew,
		Header: ir.Header{
			Agent:   "claude",
			CWD:     repo,
			Title:   "Cross-agent handoff",
			Created: time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC),
		},
		Items: []ir.Item{
			{Role: ir.RoleUser, Text: "Explain the build failure in " + repo},
			{Role: ir.RoleAgent, Text: "Missing import in main.go; I fixed it."},
		},
	}
	// A write goes by the capacity the transfer planned for it.
	small := req
	small.Capacity = &ir.Capacity{Window: 100}
	if _, err := mod.Write(ctx, h, in, small); err == nil {
		t.Fatal("a write over the capacity it was given was accepted")
	}
	res, err := mod.Write(ctx, h, in, req)
	if err != nil {
		t.Fatal(err)
	}
	sdir := filepath.Join(grokDir, "agent-host-daemon", "sessions", res.SessionID)
	if err := fakegrok.ValidateSession(sdir); err != nil {
		t.Fatalf("written session failed validation: %v", err)
	}

	// RecoverWrite must be idempotent for the same request.
	res2, err := mod.RecoverWrite(ctx, h, in, req)
	if err != nil || res2.SessionID != res.SessionID {
		t.Fatalf("RecoverWrite mismatch: %+v %v", res2, err)
	}

	// Read back full and incremental.
	sum := agent.Summary{Key: agent.SessionKey{Agent: id, Session: agent.SessionID(res.SessionID)}, Title: req.Header.Title, CWD: repo}
	seg, err := mod.Read(ctx, h, in, sum, ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if len(seg.Nodes) != 2 || seg.Nodes[0].Actor != ir.User || seg.Nodes[1].Actor != ir.Agent {
		t.Fatalf("unexpected nodes: %+v", seg.Nodes)
	}
	segInc, err := mod.Read(ctx, h, in, sum, seg.Cursor)
	if err != nil || len(segInc.Nodes) != 0 {
		t.Fatalf("expected empty incremental read, got %d nodes (%v)", len(segInc.Nodes), err)
	}
}

func TestRewriteFileMerkleRehashAndRedact(t *testing.T) {
	home := t.TempDir()
	grokDir := filepath.Join(home, ".grok")
	srcRepo := filepath.Join(home, "git", "src")
	dstRepo := filepath.Join(home, "git", "dst")
	winSrc := `C:\Users\alice\git\src`
	winDst := `C:\Users\bob\git\dst`
	secret := "sk-live-SUPERSECRET999"
	if err := fakegrok.Seed(grokDir, fakegrok.DemoMain, fakegrok.SeedOptions{
		Title: "Debug " + srcRepo,
		CWD:   srcRepo,
	}, fakegrok.Turn{
		User:      "Check " + srcRepo + " and " + winSrc + " with token " + secret,
		Assistant: "Updated " + srcRepo + " and " + winSrc + " cleanly.",
		Thinking:  "Inspecting path " + srcRepo + " and " + winSrc,
	}); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	h := testHost(t, home)
	mod := New()
	in := agent.Install{
		Agent: id, Version: fakegrok.Version, Present: true, MainRoot: rootGrok,
		Roots: map[string]string{rootGrok: grokDir, rootCursor: filepath.Join(home, ".cursor")},
	}
	s := agent.Summary{Key: agent.SessionKey{Agent: id, Session: fakegrok.DemoMain}, Title: "Debug " + srcRepo, CWD: srcRepo}
	b, err := mod.Bundle(ctx, h, in, s)
	if err != nil {
		t.Fatal(err)
	}
	data, err := mod.Materialize(ctx, h, in, s, b.Files[0])
	if err != nil {
		t.Fatal(err)
	}
	newID := agent.SessionID("aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee")
	p := agent.Placement{
		Key:      agent.SessionKey{Agent: id, Session: newID},
		SourceID: fakegrok.DemoMain,
		CWD:      dstRepo,
		Mappings: []agent.Mapping{{From: srcRepo, To: dstRepo}, {From: winSrc, To: winDst}},
	}
	pf := agent.PlacedFile{From: b.Files[0], ToRoot: rootGrok, ToRel: agent.AnchorRel(id, newID)}
	rw := testRewriter{redact: map[string]string{secret: "[REDACTED]"}}
	rewritten, err := mod.RewriteFile(ctx, h, in, pf, data, p, rw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(rewritten), secret) {
		t.Fatalf("secret leaked after RewriteFile")
	}
	anchor := filepath.Join(grokDir, filepath.FromSlash(pf.ToRel))
	if err := h.FS().WriteFile(anchor, rewritten, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mod.AfterInstall(ctx, h, in, p.Key, p); err != nil {
		t.Fatal(err)
	}
	dstDir := filepath.Join(grokDir, "agent-host-daemon", "sessions", string(newID))
	if err := fakegrok.ValidateSession(dstDir); err != nil {
		t.Fatalf("rewritten session failed Merkle/manifest validation: %v", err)
	}
	seg, err := mod.Read(ctx, h, in, agent.Summary{Key: p.Key, CWD: dstRepo}, ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(seg.Nodes[0].Text, dstRepo) || strings.Contains(seg.Nodes[0].Text, srcRepo) {
		t.Fatalf("path not rewritten in prompt: %q", seg.Nodes[0].Text)
	}
	if !strings.Contains(seg.Nodes[0].Text, winDst) || strings.Contains(seg.Nodes[0].Text, winSrc) {
		t.Fatalf("windows path not rewritten in prompt: %q", seg.Nodes[0].Text)
	}
	if !strings.Contains(seg.Nodes[0].Text, "[REDACTED]") {
		t.Fatalf("secret not redacted in prompt: %q", seg.Nodes[0].Text)
	}
}
