package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func branchRecord(typ, uuid, parent string) map[string]any {
	return map[string]any{"type": typ, "uuid": uuid, "parentUuid": parent, "sessionId": s1,
		"cwd": "/home/u/git/demo", "version": "2.1.284"}
}

func branchMessage(typ, uuid, parent, text string) map[string]any {
	r := branchRecord(typ, uuid, parent)
	r["message"] = map[string]any{"role": typ, "content": text}
	return r
}

func branchCheckpoint(leaf string) map[string]any {
	return map[string]any{"type": "last-prompt", "leafUuid": leaf, "sessionId": s1}
}

func branchJSON(t *testing.T, records ...map[string]any) []byte {
	t.Helper()
	var b bytes.Buffer
	for _, r := range records {
		if err := json.NewEncoder(&b).Encode(r); err != nil {
			t.Fatal(err)
		}
	}
	return b.Bytes()
}

func TestActiveBranchCheckpointOrderAndAncestry(t *testing.T) {
	u := branchMessage("user", "u", "", "question")
	old := branchMessage("assistant", "old", "u", "old answer")
	next := branchMessage("assistant", "next", "u", "next answer")
	// These deliberately disagree with file order. Clock skew and preserved turn
	// timestamps cannot decide whether a response extends a checkpoint.
	u["timestamp"] = "2030-01-01T00:00:00Z"
	next["timestamp"] = "2000-01-01T00:00:00Z"
	side := branchMessage("assistant", "side", "u", "side answer")
	side["isSidechain"] = true
	compact := branchRecord("system", "boundary", "")
	compact["parentUuid"] = nil
	compact["logicalParentUuid"] = "u"
	summary := branchMessage("user", "summary", "boundary", "compact summary")
	summary["isCompactSummary"] = true
	explicitRoot := branchRecord("system", "root", "")
	explicitRoot["logicalParentUuid"] = "u"

	for _, tc := range []struct {
		name    string
		records []map[string]any
		want    []string
		fail    bool
	}{
		{"stale checkpoint", []map[string]any{u, branchCheckpoint("u"), next}, []string{"u", "next"}, false},
		{"explicit rewind", []map[string]any{u, old, branchCheckpoint("u")}, []string{"u"}, false},
		{"rewind then continuation", []map[string]any{u, old, branchCheckpoint("u"), next}, []string{"u", "next"}, false},
		{"unrelated newer sibling", []map[string]any{u, old, branchCheckpoint("old"), next}, []string{"u", "old"}, false},
		{"ambiguous siblings", []map[string]any{u, branchCheckpoint("u"), old, next}, nil, true},
		{"later checkpoint resolves siblings", []map[string]any{u, branchCheckpoint("u"), old, next, branchCheckpoint("old")}, []string{"u", "old"}, false},
		{"sidechain sibling", []map[string]any{u, branchCheckpoint("u"), side, next}, []string{"u", "next"}, false},
		{"descendant through sidechain", []map[string]any{u, branchCheckpoint("u"), side, branchMessage("assistant", "child", "side", "child")}, []string{"u"}, false},
		{"compaction logical parent", []map[string]any{u, branchCheckpoint("u"), compact, summary}, []string{"u", "boundary", "summary"}, false},
		{"explicit empty parent wins", []map[string]any{u, branchCheckpoint("u"), explicitRoot}, []string{"u"}, false},
		{"missing checkpoint leaf", []map[string]any{u, branchCheckpoint("missing")}, nil, true},
		{"sidechain checkpoint leaf", []map[string]any{u, side, branchCheckpoint("side")}, nil, true},
		{"forward checkpoint leaf", []map[string]any{branchCheckpoint("u"), u}, nil, true},
		{"cyclic ancestry", []map[string]any{branchMessage("user", "u", "old", "question"), old}, nil, true},
		{"repeated continuation anchor", []map[string]any{u, branchCheckpoint("u"), next, next}, nil, true},
		{"no checkpoint", []map[string]any{u, old, side}, []string{"u", "old"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recs, _, err := readRecords(bytes.NewReader(branchJSON(t, tc.records...)))
			if err != nil {
				t.Fatal(err)
			}
			indexes, err := activeBranch(recs)
			if tc.fail {
				if !errors.Is(err, agent.ErrDiverged) {
					t.Fatalf("unverified branch accepted: %v %v", indexes, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, i := range indexes {
				got = append(got, recs[i].UUID)
			}
			if !slices.Equal(got, tc.want) {
				t.Fatalf("branch %v, want %v", got, tc.want)
			}
		})
	}
}

// Mirrors the ordering that exposed the legacy bug: the checkpoint is written
// after the prompt's attachment, before the assistant/tool response. Everything
// in this response is already on disk when a future handoff reads it.
func staleBranchFixture(t *testing.T) (*agenttest.FakeHost, agent.Host, agent.Install, agent.Summary, []byte) {
	t.Helper()
	fh, h, in, ss := setup(t)
	s := ss[s1]
	u := branchMessage("user", "prompt", "", "check protections")
	u["timestamp"] = "2030-01-01T00:00:00Z"
	call := branchRecord("assistant", "call", "attachment")
	call["timestamp"] = "2000-01-01T00:00:00Z"
	call["message"] = map[string]any{"role": "assistant", "model": "claude-sonnet-5", "content": []any{
		map[string]any{"type": "thinking", "thinking": "check the rules", "signature": "synthetic-test-signature"},
		map[string]any{"type": "tool_use", "id": "tool-test", "name": "Bash", "input": map[string]any{"command": "echo protected"}},
	}}
	result := branchRecord("user", "result", "call")
	result["message"] = map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "tool_result", "tool_use_id": "tool-test", "content": "protected"},
	}}
	reply := branchMessage("assistant", "reply", "result", "protections checked")
	reply["message"].(map[string]any)["model"] = "claude-sonnet-5"
	reply["message"].(map[string]any)["usage"] = map[string]int{"input_tokens": 10, "cache_read_input_tokens": 2000, "output_tokens": 5}
	body := branchJSON(t, u, branchRecord("attachment", "attachment", "prompt"), branchCheckpoint("attachment"),
		call, result, reply, branchRecord("system", "stop", "reply"))
	fh.Put(s.Path, body, time.Now())
	return fh, h, in, s, body
}

func endBranchMetadata(t *testing.T) []byte {
	t.Helper()
	exit := branchRecord("system", "exit", "stop")
	exit["subtype"], exit["content"] = "local_command", "/exit"
	out := branchRecord("system", "exit-output", "exit")
	out["subtype"], out["content"] = "local_command", "<local-command-stdout>/exit isn't available in this environment.</local-command-stdout>"
	out["commandOutcome"] = map[string]any{"kind": "unavailable_headless"}
	return branchJSON(t, map[string]any{"type": "queue-operation"}, exit, out,
		map[string]any{"type": "bridge-session"}, branchCheckpoint("exit-output"), map[string]any{"type": "cost-state"})
}

func TestFutureHandoffStaleCheckpointAndEndMetadata(t *testing.T) {
	fh, h, in, s, body := staleBranchFixture(t)
	m, ctx := New(), context.Background()
	before, err := m.Read(ctx, h, in, s, ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Nodes) != 5 || before.Nodes[4].Text != "protections checked" {
		t.Fatalf("handoff would omit the completed response: %v", before.Nodes)
	}
	capacity, err := m.ContextCapacity(ctx, h, in, &s)
	if err != nil || capacity.Existing != 2015 {
		t.Fatalf("capacity omitted the same response: %+v %v", capacity, err)
	}
	// Model a future portable handoff's module receipt. The final response is
	// available before shutdown; only explicitly supplied coverage is recorded.
	items := []ir.Item{{Node: "handoff/prompt", Role: ir.RoleUser, Text: "check protections", Coverage: []ir.NodeID{before.Nodes[0].ID}},
		{Node: "handoff/reply", Role: ir.RoleAgent, Text: "protections checked", Coverage: []ir.NodeID{before.Nodes[4].ID}}}
	handoff, err := m.Write(ctx, h, in, ir.WriteRequest{OperationID: "future-handoff", Mode: ir.WriteNew,
		SessionID: "future-handoff", Header: ir.Header{CWD: s.CWD}, Items: items})
	if err != nil || len(handoff.Projection) != 2 {
		t.Fatalf("handoff receipt: %+v %v", handoff, err)
	}
	for i, p := range handoff.Projection {
		if !slices.Equal(p.Coverage, items[i].Coverage) || p.Generated {
			t.Fatalf("handoff invented coverage: %+v", p)
		}
	}
	fh.Put(s.Path, append(body, endBranchMetadata(t)...), time.Now())
	after, err := m.Read(ctx, h, in, s, ir.Cursor{})
	if err != nil || !reflect.DeepEqual(before.Nodes, after.Nodes) || after.Cursor.Head != before.Cursor.Head || after.Cursor.Offset <= before.Cursor.Offset {
		t.Fatalf("end metadata changed conversation evidence: %v %v", after.Cursor, err)
	}
	delta, err := m.Read(ctx, h, in, s, before.Cursor)
	if err != nil || len(delta.Nodes) != 0 {
		t.Fatalf("end metadata became new work: %v %v", delta.Nodes, err)
	}
	afterCapacity, err := m.ContextCapacity(ctx, h, in, &s)
	if err != nil || afterCapacity != capacity {
		t.Fatalf("end metadata changed capacity: %+v %v", afterCapacity, err)
	}
	if err := m.Rename(ctx, h, in, s, "Renamed after the end metadata"); err != nil {
		t.Fatal(err)
	}
	marked, err := m.Read(ctx, h, in, s, ir.Cursor{})
	if err != nil || !reflect.DeepEqual(after.Nodes, marked.Nodes) || marked.Cursor.Offset <= after.Cursor.Offset {
		t.Fatalf("a title record changed conversation evidence: %v %v", marked.Cursor, err)
	}
	// A plan made before the metadata/title is still stale for a native append.
	if _, err := m.Write(ctx, h, in, ir.WriteRequest{Mode: ir.WriteAppend, SessionID: s1, Expect: before.Cursor}); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("stale physical cursor accepted: %v", err)
	}
	// Actual work after the end metadata must remain visible and unacknowledged.
	markedBody, _ := fh.Get(s.Path)
	fh.Put(s.Path, append(markedBody, branchJSON(t, branchMessage("user", "independent", "exit-output", "independent work"))...), time.Now())
	independent, err := m.Read(ctx, h, in, s, marked.Cursor)
	if err != nil || len(independent.Nodes) != 1 || independent.Nodes[0].Text != "independent work" || independent.Nodes[0].Generated || len(independent.Nodes[0].Coverage) != 0 {
		t.Fatalf("independent work hidden or acknowledged: %v %v", independent.Nodes, err)
	}
}

func TestAppendAndRecoveryUseCompletedCheckpointBranch(t *testing.T) {
	for _, ended := range []bool{false, true} {
		t.Run(map[bool]string{false: "stale checkpoint", true: "end metadata"}[ended], func(t *testing.T) {
			fh, h, in, s, body := staleBranchFixture(t)
			if ended {
				fh.Put(s.Path, append(body, endBranchMetadata(t)...), time.Now())
			}
			m, ctx := New(), context.Background()
			before, err := m.Read(ctx, h, in, s, ir.Cursor{})
			if err != nil {
				t.Fatal(err)
			}
			original, _ := fh.Get(s.Path)
			req := ir.WriteRequest{OperationID: "return", Mode: ir.WriteAppend, SessionID: s1, Expect: before.Cursor,
				Header: ir.Header{CWD: s.CWD}, Items: []ir.Item{{Node: "return/prompt", Role: ir.RoleUser, Text: "returned work", Coverage: []ir.NodeID{"returned-revision"}}}}
			w, err := m.Write(ctx, h, in, req)
			if err != nil {
				t.Fatal(err)
			}
			written, _ := fh.Get(s.Path)
			if !bytes.HasPrefix(written, original) {
				t.Fatal("append changed original records")
			}
			recs, _, err := readRecords(bytes.NewReader(written[len(original):]))
			if err != nil {
				t.Fatal(err)
			}
			parent := "stop"
			if ended {
				parent = "exit-output"
			}
			if recs[0].parentUUID() != parent {
				t.Fatalf("append used stale native parent %q, want %q", recs[0].parentUUID(), parent)
			}
			delta, err := m.Read(ctx, h, in, s, before.Cursor)
			if err != nil || len(delta.Nodes) != 1 || delta.Nodes[0].Text != "returned work" || delta.Nodes[0].Parent != before.Cursor.Head {
				t.Fatalf("append lost original response: %v %v", delta.Nodes, err)
			}
			recovered, err := m.RecoverWrite(ctx, h, in, req)
			if err != nil || recovered.Cursor != w.Cursor || !reflect.DeepEqual(recovered.Projection, w.Projection) {
				t.Fatalf("recovery disagrees with append: %+v %v", recovered, err)
			}
		})
	}
}

func TestLegacyOmittedResponseDoesNotBecomeAcknowledged(t *testing.T) {
	fh, h, in, s, body := staleBranchFixture(t)
	m, ctx := New(), context.Background()
	// Simulate the old reader's evidence at the stale attachment checkpoint,
	// while retaining the actual physical offset containing the completed work.
	recs, _, err := readRecords(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	prompt := nodes(recs[0])
	ir.Chain(prompt, "")
	legacy := ir.Cursor{Head: prompt[0].ID, Offset: int64(len(body))}
	delta, err := m.Read(ctx, h, in, s, legacy)
	if err != nil || len(delta.Nodes) != 4 {
		t.Fatalf("legacy omitted work disappeared: %v %v", delta.Nodes, err)
	}
	for _, n := range delta.Nodes {
		if n.Generated || len(n.Coverage) != 0 {
			t.Fatal("reader fabricated acknowledgement of omitted work")
		}
	}
	// Matching bytes alone cannot authorize appending to the legacy logical head.
	if _, err := m.Write(ctx, h, in, ir.WriteRequest{Mode: ir.WriteAppend, SessionID: s1, Expect: legacy}); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("legacy head accepted despite unacknowledged response: %v", err)
	}
	fh.Put(s.Path, append(body, endBranchMetadata(t)...), time.Now())
	after, err := m.Read(ctx, h, in, s, legacy)
	if err != nil || !reflect.DeepEqual(delta.Nodes, after.Nodes) {
		t.Fatalf("end metadata changed legacy evidence: %v %v", after.Nodes, err)
	}
	// Even a completed operation cannot authorize a legacy request whose old
	// byte range already contains the omitted response. All projection/count
	// checks would pass; the corrected prefix-head check must reject it.
	req := ir.WriteRequest{OperationID: "legacy", Mode: ir.WriteAppend, SessionID: s1, Expect: legacy,
		Header: ir.Header{CWD: s.CWD}, Items: []ir.Item{{Node: "legacy/return", Role: ir.RoleUser, Text: "return"}}}
	current, err := m.Read(ctx, h, in, s, ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	valid := req
	valid.Expect = current.Cursor
	if _, err := m.Write(ctx, h, in, valid); err != nil {
		t.Fatal(err)
	}
	if _, err := m.RecoverWrite(ctx, h, in, req); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("legacy recovery fabricated success: %v", err)
	}
}

func TestAmbiguousCheckpointRejectedByModuleConsumers(t *testing.T) {
	fh, h, in, ss := setup(t)
	s := ss[s1]
	body := branchJSON(t, branchMessage("user", "u", "", "question"), branchCheckpoint("u"),
		branchMessage("assistant", "a", "u", "answer A"), branchMessage("assistant", "b", "u", "answer B"))
	fh.Put(s.Path, body, time.Now())
	m, ctx := New(), context.Background()
	if _, err := m.Read(ctx, h, in, s, ir.Cursor{}); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("reader chose an ambiguous branch: %v", err)
	}
	if _, err := m.ContextCapacity(ctx, h, in, &s); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("capacity chose an ambiguous branch: %v", err)
	}
	req := ir.WriteRequest{Mode: ir.WriteAppend, SessionID: s1, Expect: ir.Cursor{Offset: int64(len(body))}, Header: ir.Header{CWD: s.CWD}}
	if _, err := m.Write(ctx, h, in, req); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("writer chose an ambiguous branch: %v", err)
	}
	if _, err := m.RecoverWrite(ctx, h, in, req); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("recovery chose an ambiguous branch: %v", err)
	}
	after, _ := fh.Get(s.Path)
	if !bytes.Equal(body, after) {
		t.Fatal("failed module operation changed the transcript")
	}
}

// Native compaction can replay preserved messages under the same UUIDs and
// reparent their head to a compact summary. The boundary's logical parent names
// the pre-boundary tail, not the replayed tail that follows it on disk.
func TestActiveBranchCompactionReplayOccurrences(t *testing.T) {
	u := branchMessage("user", "root", "", "question")
	head := branchMessage("assistant", "head", "root", "saved response")
	tail := branchMessage("user", "tail", "head", "follow up")
	boundary := branchRecord("system", "boundary", "")
	boundary["parentUuid"], boundary["logicalParentUuid"] = nil, "tail"
	summary := branchMessage("user", "summary", "boundary", "compact summary")
	summary["isCompactSummary"] = true
	replayHead := branchMessage("assistant", "head", "summary", "saved response")
	final := branchMessage("assistant", "final", "tail", "final response")
	for _, rewrite := range []bool{false, true} {
		t.Run(fmt.Sprint("rewritten=", rewrite), func(t *testing.T) {
			replay := maps.Clone(replayHead)
			if rewrite {
				replay["message"] = map[string]any{"role": "assistant", "content": "rewritten response"}
			}
			recs, _, err := readRecords(bytes.NewReader(branchJSON(t, u, head, tail, boundary, summary, replay, tail, final, branchCheckpoint("final"))))
			if err != nil {
				t.Fatal(err)
			}
			indexes, err := activeBranch(recs)
			if rewrite {
				if !errors.Is(err, agent.ErrDiverged) {
					t.Fatalf("rewritten UUID accepted: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, i := range indexes {
				got = append(got, recs[i].UUID)
			}
			want := []string{"root", "boundary", "summary", "head", "tail", "final"}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("replay branch=%v want=%v", got, want)
			}
		})
	}
}

// A session forked after compaction starts at the compaction boundary. Its logical
// parent names a preserved message that the fork copied after the boundary, so the
// link points forward in the file: the boundary starts the history here. (A real
// session forked from a compacted one, 9,500 records, was refused as "both copies
// changed: forward parent reference".) A real parent pointing forward still fails.
func TestActiveBranchForkedAfterCompaction(t *testing.T) {
	boundary := branchRecord("system", "boundary", "")
	boundary["parentUuid"], boundary["logicalParentUuid"] = nil, "kept"
	summary := branchMessage("user", "summary", "boundary", "compact summary")
	summary["isCompactSummary"] = true
	answer := branchMessage("assistant", "answer", "summary", "preserved answer")
	kept := branchMessage("user", "kept", "answer", "preserved question")
	next := branchMessage("assistant", "next", "kept", "new work in the fork")
	recs, _, err := readRecords(bytes.NewReader(branchJSON(t, boundary, summary, answer, kept, next, branchCheckpoint("next"))))
	if err != nil {
		t.Fatal(err)
	}
	indexes, err := activeBranch(recs)
	if err != nil {
		t.Fatalf("forked session after compaction refused: %v", err)
	}
	var got []string
	for _, i := range indexes {
		got = append(got, recs[i].UUID)
	}
	if want := []string{"boundary", "summary", "answer", "kept", "next"}; !slices.Equal(got, want) {
		t.Fatalf("branch %v, want %v", got, want)
	}

	// A real parent far ahead that was written twice still fails: which one it means
	// cannot be told (written once, it can: TestActiveBranchLateParent).
	early := branchMessage("assistant", "early", "late", "names a later parent")
	late := branchMessage("user", "late", "", "later record")
	records := []map[string]any{early}
	for i := range reorderWindow {
		records = append(records, branchMessage("user", fmt.Sprint("other", i), "", "unrelated"))
	}
	recs, _, err = readRecords(bytes.NewReader(branchJSON(t, append(records, late, late, branchCheckpoint("early"))...)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := activeBranch(recs); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("an ambiguous forward parent was accepted: %v", err)
	}
}

// Two windows on one session: a reply is saved at once, and the turn before it, which
// the other window wrote, 749 records later (a real session of 20,000 records, refused as
// "forward parent reference" whichever agent it went to).
func TestActiveBranchLateParent(t *testing.T) {
	records := []map[string]any{
		branchMessage("user", "q1", "", "first question"),
		branchMessage("assistant", "a1", "q1", "first answer"),
		branchMessage("user", "q3", "a2", "third question"), // its parent comes late
	}
	want := []string{"q1", "a1", "q2", "a2", "q3"}
	last := "q3"
	for i := range 700 {
		id, role := fmt.Sprint("w", i), "assistant"
		if i%2 == 1 {
			role = "user"
		}
		records = append(records, branchMessage(role, id, last, "later work"))
		want, last = append(want, id), id
	}
	records = append(records,
		branchMessage("user", "q2", "a1", "second question"),
		branchMessage("assistant", "a2", "q2", "second answer"),
		branchCheckpoint(last))
	if got := branchUUIDs(t, records...); !slices.Equal(got, want) {
		t.Fatalf("branch of %d records, want %d: starts %v", len(got), len(want), got[:min(6, len(got))])
	}
}

func branchUUIDs(t *testing.T, records ...map[string]any) []string {
	t.Helper()
	recs, _, err := readRecords(bytes.NewReader(branchJSON(t, records...)))
	if err != nil {
		t.Fatal(err)
	}
	indexes, err := activeBranch(recs)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, i := range indexes {
		got = append(got, recs[i].UUID)
	}
	return got
}

// Claude Code can write a child one record before its parent: a tool result ahead of
// its tool call, a reply ahead of the attachment it follows (two real sessions, 12,000
// and 560 records, were refused as "forward parent reference"). The walk takes them in
// write order; the indexes it returns are still positions in the file.
func TestActiveBranchWriteOrder(t *testing.T) {
	u := branchMessage("user", "u", "", "run it")
	call := branchMessage("assistant", "call", "u", "tool call")
	result := branchMessage("user", "result", "call", "tool result")
	reply := branchMessage("assistant", "reply", "result", "done")
	got := branchUUIDs(t, u, result, call, reply, branchCheckpoint("reply"))
	if want := []string{"u", "call", "result", "reply"}; !slices.Equal(got, want) {
		t.Fatalf("branch %v, want %v", got, want)
	}
	// The last record written is the early child's parent: the leaf is still the child.
	got = branchUUIDs(t, u, result, call)
	if want := []string{"u", "call", "result"}; !slices.Equal(got, want) {
		t.Fatalf("leaf written before its parent: branch %v, want %v", got, want)
	}
	// A cycle is not a write race.
	recs, _, err := readRecords(bytes.NewReader(branchJSON(t, branchMessage("user", "a", "b", "a"), branchMessage("assistant", "b", "a", "b"))))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := activeBranch(recs); !errors.Is(err, agent.ErrDiverged) {
		t.Fatalf("cyclic parents accepted: %v", err)
	}
}

// A parent Claude Code never wrote does not end the history. The shapes are from real
// sessions: a turn's first reply naming an unsaved record (294 times in one session),
// two records lost to a full disk, and a compaction boundary whose logical parent is
// missing. Before, the walk stopped at the first one and dropped everything earlier.
func TestActiveBranchBridgesUnwrittenParents(t *testing.T) {
	u := branchMessage("user", "u", "", "first question")
	att := branchRecord("attachment", "att", "u")
	reply := branchMessage("assistant", "reply", "never-written", "first reply")
	u2 := branchMessage("user", "u2", "reply", "second question")
	reply2 := branchMessage("assistant", "reply2", "also-never-written", "second reply")
	if got, want := branchUUIDs(t, u, att, reply, u2, reply2, branchCheckpoint("reply2")), []string{"u", "att", "reply", "u2", "reply2"}; !slices.Equal(got, want) {
		t.Fatalf("unsaved turn parents: branch %v, want %v", got, want)
	}

	call := branchMessage("assistant", "call", "u", "tool call")
	lost1 := branchRecord("attachment", "lost1", "result-lost-to-disk")
	lost2 := branchRecord("attachment", "lost2", "second-result-lost")
	stop := branchMessage("assistant", "stop", "lost2", "the disk is full")
	if got, want := branchUUIDs(t, u, call, lost1, lost2, stop), []string{"u", "call", "lost1", "lost2", "stop"}; !slices.Equal(got, want) {
		t.Fatalf("records lost to a full disk: branch %v, want %v", got, want)
	}

	boundary := branchRecord("system", "boundary", "")
	boundary["parentUuid"], boundary["logicalParentUuid"] = nil, "unsaved-tail"
	summary := branchMessage("user", "summary", "boundary", "compact summary")
	summary["isCompactSummary"] = true
	after := branchMessage("assistant", "after", "summary", "after compaction")
	if got, want := branchUUIDs(t, u, call, boundary, summary, after), []string{"u", "call", "boundary", "summary", "after"}; !slices.Equal(got, want) {
		t.Fatalf("boundary with an unsaved logical parent: branch %v, want %v", got, want)
	}

	// A checkpoint is extended across a gap too.
	if got, want := branchUUIDs(t, u, branchCheckpoint("u"), reply), []string{"u", "reply"}; !slices.Equal(got, want) {
		t.Fatalf("continuation across a gap: branch %v, want %v", got, want)
	}

	// The record before the gap already has a child: there is no telling where the
	// conversation went on, so the history starts at the gap, as before.
	sibling := branchMessage("assistant", "sibling", "att", "another branch")
	if got, want := branchUUIDs(t, u, att, reply, sibling, branchCheckpoint("reply")), []string{"reply"}; !slices.Equal(got, want) {
		t.Fatalf("ambiguous gap: branch %v, want %v", got, want)
	}
}
