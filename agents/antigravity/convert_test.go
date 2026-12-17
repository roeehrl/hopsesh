package antigravity

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/agent/agenttest"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// Conversations of the projection's fixture.
const (
	convTools = "66666666-6666-4666-8666-666666666666" // every step kind hopsesh reads or skips
	convHelp  = "77777777-7777-4777-8777-777777777777" // a subagent of convTools
)

// call is a tool call as agy records it: in a reply (field 7), the MCP tool's own
// (CortexStepMcpTool.tool_call), and in a tool step's metadata (field 4).
func call(id, name, args string) *pb.Builder {
	return new(pb.Builder).String(1, id).String(2, name).String(3, args)
}

// resultStep is a tool's result step: the call in its metadata (none when id is ""), and
// the step's own field.
func resultStep(typ int, sec int64, id, name string, status int, field int, body *pb.Builder) step {
	m := meta(sec).Varint(3, 2)
	if id != "" {
		m.Message(4, call(id, name, "{}"))
	}
	p := new(pb.Builder).Varint(1, uint64(typ)).Varint(4, uint64(status)).Message(5, m)
	if body != nil {
		p.Message(protowire.Number(field), body)
	}
	return step{typ: typ, meta: m.Encode(), payload: p.Encode()}
}

func generic(output, uri string) *pb.Builder {
	r := new(pb.Builder).String(1, output)
	if uri != "" {
		r.String(7, uri)
	}
	return new(pb.Builder).Message(1, new(pb.Builder).String(1, "CommandLine").String(2, "make")).Message(2, r)
}

// fullOutput is the whole output of convTools's first command, which agy shortened in the
// database (V10: its file is brain/<id>/.system_generated/steps/<n>/output.txt).
var fullOutput = "Command exited with code 2.\n\nCommand output:\n" + strings.Repeat("line of make output\n", 40) + "make: *** [all] Error 2\n"

// toolsFixture adds convTools, and its subagent convHelp when withChild, to the fixture.
func toolsFixture(t *testing.T, withChild bool) (*agenttest.FakeHost, *Module, agent.Install) {
	t.Helper()
	fh, m, in := fixture(t)
	reply := new(pb.Builder).String(1, "Building, then writing the fix.").String(3, "The build fails; run it first.").
		Message(7, call("call_a", "run_command", `{"CommandLine":"make","WaitMsBeforeAsync":500,"toolSummary":"build"}`)).
		Message(7, call("call_b", "write_file", `{"Path":"`+demoDir+`/fix.go","Content":"package main\n"}`))
	rm := meta(t0+10).Varint(3, 2)
	brainURI := "file://" + cliDir + "/brain/" + convTools + "/.system_generated/steps/2/output.txt"
	mcp := new(pb.Builder).String(1, "docs").Message(2, call("call_m", "lookup", `{"q":"make"}`)).String(3, "make builds the program")
	sub := new(pb.Builder).String(1, "tester").String(2, "Run the tests").String(5, convHelp)
	addConv(t, fh, cliDir, convTools, 17, trajectory(demoURI, "", 0), []step{
		userStep("<USER_REQUEST>\nFix the build\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nnone\n</ADDITIONAL_METADATA>", t0),
		{typ: pb.StepPlannerResponse, meta: rm.Encode(), payload: new(pb.Builder).Varint(1, pb.StepPlannerResponse).Varint(4, 3).Message(5, rm).Message(20, reply).Encode()},
		resultStep(pb.StepGeneric, t0+11, "call_a", "run_command", 3, 140, generic("Command exited with code 2.\n\nCommand output:\nmake: *** [all] Error 2\n", brainURI)),
		resultStep(pb.StepGeneric, t0+12, "call_b", "write_file", 3, 140, generic("Created file.", "")),
		resultStep(pb.StepRunCommand, t0+13, "call_c", "run_command", 3, 28,
			new(pb.Builder).String(1, "go vet").Varint(6, 0).Message(21, new(pb.Builder).String(1, "vet ok\n"))),
		resultStep(pb.StepViewFile, t0+14, "", "", 3, 14, new(pb.Builder).String(1, demoURI+"/main.go").String(4, "package main\n")),
		resultStep(pb.StepFileChange, t0+15, "", "", 3, 98, new(pb.Builder).String(1, demoURI+"/main.go").String(5, "Rename the flag")),
		resultStep(pb.StepCodeAction, t0+16, "", "", 3, 10, new(pb.Builder).String(8, "replace x").String(26, "Fixed the call")),
		resultStep(pb.StepMCPTool, t0+17, "", "", 3, 47, mcp),
		resultStep(pb.StepGeneric, t0+18, "call_e", "run_command", 7, 31, new(pb.Builder).String(2, "short").String(3, "the command could not start")),
		resultStep(pb.StepInvokeSubagent, t0+19, "call_s", "invoke_subagent", 3, 143, sub),
		resultStep(pb.StepCheckpoint, t0+20, "", "", 3, 30, new(pb.Builder).String(5, "a summary")),
		resultStep(pb.StepSystemMessage, t0+21, "", "", 3, 114, nil),
		resultStep(pb.StepConfig, t0+22, "", "", 3, 160, nil),
		resultStep(pb.StepSystemMessage, t0+23, "", "", 3, 114, nil),
		resultStep(999, t0+24, "", "", 3, 0, nil),
		userStep("Thanks", t0+30),
	})
	fh.Put(cliDir+"/brain/"+convTools+"/.system_generated/steps/2/output.txt", []byte(fullOutput), time.Unix(t0, 0))
	if !withChild {
		return fh, m, in
	}
	addConv(t, fh, cliDir, convHelp, 16, trajectory(demoURI, convTools, 1), []step{
		userStep("Run the tests", t0+19), replyStep("Running them.", t0+19, "run_command"), replyStep("All 12 tests pass.", t0+19),
	})
	return fh, m, in
}

func readAll(t *testing.T, m *Module, h agent.Host, in agent.Install, sid string) ir.Segment {
	t.Helper()
	key := agent.SessionKey{Agent: id, Profile: in.ProfileID(), Session: agent.SessionID(sid)}
	seg, err := m.Read(context.Background(), h, in, agent.Summary{Key: key}, ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	return seg
}

func TestReadProjection(t *testing.T) {
	fh, m, in := toolsFixture(t, true)
	seg := readAll(t, m, confined(fh, m, in), in, convTools)
	var got []string
	calls := map[string]*ir.ToolCall{}
	results := map[string]*ir.ToolResult{}
	for _, n := range seg.Nodes {
		switch n.Kind {
		case ir.KindToolCall:
			calls[n.Tool.CallID] = n.Tool
			got = append(got, "call "+n.Tool.Name+" "+n.Native.Anchor)
		case ir.KindToolResult:
			results[n.Result.CallID] = n.Result
			got = append(got, "result "+string(n.Result.Status)+" "+n.Native.Anchor)
		default:
			got = append(got, string(n.Kind)+" "+string(n.Actor)+" "+n.Native.Anchor+" "+n.Text)
		}
	}
	want := []string{
		"message user step:0 Fix the build",
		"reasoning agent step:1/thinking The build fails; run it first.",
		"message agent step:1 Building, then writing the fix.",
		"call run_command step:1/call/0",
		"call write_file step:1/call/1",
		"result failed step:2",
		"result completed step:3",
		"call run_command step:4/call",
		"result completed step:4",
		"call view_file step:5/call",
		"result completed step:5",
		"call edit_file step:6/call",
		"result completed step:6",
		"call edit_file step:7/call",
		"result completed step:7",
		"call lookup step:8/call",
		"result completed step:8",
		"call run_command step:9/call",
		"result failed step:9",
		"call invoke_subagent step:10/call",
		"result completed step:10",
		"message user step:16 Thanks",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("nodes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if seg.Cursor.Offset != 17 || seg.Cursor.Head != seg.Nodes[len(seg.Nodes)-1].ID {
		t.Errorf("cursor %+v", seg.Cursor)
	}
	if seg.Header.CWD != demoDir || seg.Header.Model != "" {
		t.Errorf("header %+v", seg.Header)
	}

	// Tools are understood by their names and arguments.
	if c := calls["call_a"]; c.Kind != ir.ToolExecute || c.Shell == nil || c.Shell.Command != "make" {
		t.Errorf("run_command: %+v", c)
	}
	if c := calls["call_b"]; c.Kind != ir.ToolEdit || c.Write == nil || c.Write.Path != demoDir+"/fix.go" || c.Write.Content != "package main\n" {
		t.Errorf("write_file: %+v", c)
	}
	if c := calls["call_m"]; c == nil || c.Kind != ir.ToolOther || string(c.Input) != `{"q":"make"}` {
		t.Errorf("the MCP tool's call: %+v", c)
	}
	// The whole output, from agy's file in brain/; the exit code from its text.
	if r := results["call_a"]; r.Output != fullOutput || r.ExitCode == nil || *r.ExitCode != 2 {
		t.Errorf("run_command's result: %+v", r)
	}
	if r := results["call_b"]; r.Output != "Created file." {
		t.Errorf("write_file's result: %+v", r)
	}
	if r := results["call_c"]; r.Output != "vet ok\n" || r.ExitCode == nil || *r.ExitCode != 0 {
		t.Errorf("RUN_COMMAND's result: %+v", r)
	}
	if r := results["call_m"]; r.Output != "make builds the program" {
		t.Errorf("MCP_TOOL's result: %+v", r)
	}
	if r := results["call_e"]; !strings.Contains(r.Output, "the command could not start") {
		t.Errorf("an error step's result: %+v", r)
	}
	if r := results["call_s"]; r.Output != "All 12 tests pass." {
		t.Errorf("the subagent's answer: %+v", r)
	}
	for _, n := range seg.Nodes {
		if n.Kind == ir.KindToolResult && strings.HasPrefix(n.Native.Anchor, "step:5") && n.Result.Output != "package main\n" {
			t.Errorf("VIEW_FILE's result: %+v", n.Result)
		}
		if n.Kind == ir.KindToolResult && n.Native.Anchor == "step:6" && n.Result.Output != "Rename the flag" {
			t.Errorf("FILE_CHANGE's result: %+v", n.Result)
		}
		if n.Kind == ir.KindToolResult && n.Native.Anchor == "step:7" && n.Result.Output != "Fixed the call" {
			t.Errorf("CODE_ACTION's result: %+v", n.Result)
		}
	}

	// What was left out, by kind.
	rows, err := m.readSteps(context.Background(), confined(fh, m, in), in, agent.Summary{Key: agent.SessionKey{Agent: id, Profile: in.ProfileID(), Session: convTools}})
	if err != nil {
		t.Fatal(err)
	}
	steps, idxs, err := decodeSteps(rows.rows)
	if err != nil {
		t.Fatal(err)
	}
	p := projector{}.project(steps, idxs)
	if note := p.skippedNote(); note != "1 checkpoint, 1 config, 1 other (type 999), 2 system message" {
		t.Errorf("skipped: %q", note)
	}

	// Read on from a point: the nodes of the steps after it.
	mid := ir.Cursor{Offset: 4}
	for i, n := range seg.Nodes {
		if n.Native.Anchor == "step:3" {
			mid.Head = n.ID
			rest, err := m.Read(context.Background(), confined(fh, m, in), in, agent.Summary{Key: agent.SessionKey{Agent: id, Profile: in.ProfileID(), Session: convTools}}, mid)
			if err != nil {
				t.Fatal(err)
			}
			if len(rest.Nodes) != len(seg.Nodes)-i-1 || rest.Nodes[0].Native.Anchor != "step:4/call" {
				t.Errorf("read on: %d nodes from %s", len(rest.Nodes), rest.Nodes[0].Native.Anchor)
			}
		}
	}
}

// A subagent whose conversation is not there: its call's result says so.
func TestReadSubagentMissing(t *testing.T) {
	fh, m, in := toolsFixture(t, false)
	for _, n := range readAll(t, m, confined(fh, m, in), in, convTools).Nodes {
		if n.Kind == ir.KindToolResult && n.Native.Anchor == "step:10" && !strings.Contains(n.Result.Output, "could not be read") {
			t.Errorf("result %q", n.Result.Output)
		}
	}
}

// writeReq is a made-up history as the core renders it for Antigravity: text only.
func writeReq(cwd string) ir.WriteRequest {
	at := time.Unix(t0, 0).UTC()
	return ir.WriteRequest{OperationID: "op-1", Mode: ir.WriteNew, SessionID: "claude-session-id",
		Header: ir.Header{CWD: cwd, Title: "Fix the build", GitBranch: "main"},
		Items: []ir.Item{
			{Node: "n1", Role: ir.RoleUser, Time: at, Text: "Fix the build"},
			{Node: "n2", Role: ir.RoleAgent, Time: at.Add(time.Minute), Text: "**[prior agent · Claude Code · execute · exit 2]**\n\n```text\n$ make\n```\n\nThe build fails in main.go."},
			{Node: "n3", Role: ir.RoleUser, Text: "Then fix it"},
			{Node: "n4", Role: ir.RoleAgent, Time: at.Add(2 * time.Minute), Text: ""},
			{Node: "n5", Role: ir.RoleAgent, Time: at.Add(3 * time.Minute), Text: "Fixed."},
		}}
}

func TestWriteRoundTrip(t *testing.T) {
	fh, in := target(t)
	m := New()
	h := confined(fh, m, in)
	ctx := context.Background()
	req := writeReq("/home/bob/src/demo")
	res, err := m.Write(ctx, h, in, req)
	if err != nil {
		t.Fatal(err)
	}
	if res.SessionID != derivedID("op-1", "conversation") || !uuidRE(res.SessionID) {
		t.Errorf("session id %q", res.SessionID)
	}
	if res.Cursor.Offset != 4 || res.To != 4 || res.Stamp == "" || res.Path != anchorOf(h, in, agent.SessionID(res.SessionID)) {
		t.Errorf("result %+v", res)
	}
	if len(res.Projection) != 4 {
		t.Errorf("projection %+v", res.Projection)
	}

	// It lists in the target's folder with its title, and reads back as the items.
	l, err := m.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := byID(l)[agent.SessionID(res.SessionID)]
	if !ok || s.CWD != "/home/bob/src/demo" || s.Title != "Fix the build" || s.Size != 4 {
		t.Fatalf("listed %+v", s)
	}
	seg, err := m.Read(ctx, h, in, s, ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, n := range seg.Nodes {
		got = append(got, string(n.Actor)+": "+n.Text)
	}
	want := []string{"user: Fix the build", "agent: " + req.Items[1].Text, "user: Then fix it", "agent: Fixed."}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("read back:\n%s", strings.Join(got, "\n"))
	}
	// An item with no time takes the one before.
	if !seg.Nodes[2].Time.Equal(seg.Nodes[1].Time) || seg.Header.GitBranch != "main" || seg.Header.CWD != "/home/bob/src/demo" {
		t.Errorf("times or header: %v %v %+v", seg.Nodes[1].Time, seg.Nodes[2].Time, seg.Header)
	}

	// The rows agy 1.5.30 needs: trajectory_meta (source 17), the trajectory with its
	// workspace and project, done steps with their metadata, and nothing else.
	db := toGemini + "/antigravity-cli/conversations/" + res.SessionID + ".db"
	meta := rows(t, fh, db, `SELECT trajectory_id AS tid, cascade_id AS cid, trajectory_type AS typ, source AS src FROM trajectory_meta`)
	if len(meta) != 1 || meta[0]["cid"] != res.SessionID || meta[0]["typ"] != int64(4) || meta[0]["src"] != int64(17) {
		t.Errorf("trajectory_meta %v", meta)
	}
	blob := rows(t, fh, db, `SELECT data FROM trajectory_metadata_blob WHERE id = 'main'`)
	b, _ := blob[0]["data"].([]byte)
	tr, err := pb.ReadTrajectory(b)
	if err != nil || tr.ProjectID != defaultProject || tr.RootID != res.SessionID || len(tr.Workspaces) == 0 || tr.Workspaces[0] != "file:///home/bob/src/demo" {
		t.Errorf("trajectory %+v %v", tr, err)
	}
	steps := rows(t, fh, db, `SELECT step_type AS typ, status, step_format AS format, metadata IS NOT NULL AS meta,
		step_payload IS NOT NULL AS payload, error_details IS NULL AND permissions IS NULL AS bare FROM steps ORDER BY idx`)
	if len(steps) != 4 || steps[0]["typ"] != int64(pb.StepUserInput) || steps[1]["typ"] != int64(pb.StepPlannerResponse) {
		t.Errorf("steps %v", steps)
	}
	for _, r := range steps {
		if r["status"] != int64(3) || r["format"] != int64(0) || r["meta"] != int64(1) || r["payload"] != int64(1) || r["bare"] != int64(1) {
			t.Errorf("step %v", r)
		}
	}
	for _, table := range []string{"gen_metadata", "executor_metadata", "parent_references"} {
		if n := rows(t, fh, db, `SELECT count(*) AS n FROM `+table); n[0]["n"] != int64(0) {
			t.Errorf("%s has rows", table)
		}
	}

	// The same request again: it is there (the core's recovery finds it instead).
	if _, err := m.Write(ctx, h, in, req); !errors.Is(err, agent.ErrDiverged) {
		t.Errorf("written twice: %v", err)
	}
	// A recovery returns the same result.
	again, err := m.RecoverWrite(ctx, h, in, req)
	if err != nil || again.SessionID != res.SessionID || again.Stamp != res.Stamp || again.Cursor != res.Cursor {
		t.Errorf("recovered %+v, %v", again, err)
	}
	// Another request under that id is not the write that placed it.
	other := writeReq("/home/bob/src/demo")
	other.Items[0].Text = "Something else"
	if _, err := m.RecoverWrite(ctx, h, in, other); !errors.Is(err, agent.ErrDiverged) {
		t.Errorf("recovered another: %v", err)
	}
}

// A write interrupted after its file was placed: the recovery makes the database.
func TestRecoverWriteFinishes(t *testing.T) {
	fh, in := target(t)
	m := New()
	h := confined(fh, m, in)
	ctx := context.Background()
	req := writeReq("/home/bob/src/demo")
	sid := writtenID(req)
	w, err := render(h, req, sid, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := m.placeWritten(ctx, h, in, w); err != nil {
		t.Fatal(err)
	}
	res, err := m.RecoverWrite(ctx, h, in, req)
	if err != nil || res.SessionID != string(sid) || res.Cursor.Offset != 4 {
		t.Fatalf("recovered %+v, %v", res, err)
	}
	if _, ok := fh.SQLFile(toGemini + "/antigravity-cli/conversations/" + string(sid) + ".db"); !ok {
		t.Error("no database")
	}
	// Nothing placed at all: the recovery writes it.
	fresh, ftin := target(t)
	if res, err := m.RecoverWrite(ctx, confined(fresh, m, ftin), ftin, req); err != nil || res.Cursor.Offset != 4 {
		t.Errorf("recovered from nothing: %+v, %v", res, err)
	}
}

func TestWriteRefuses(t *testing.T) {
	fh, in := target(t)
	m := New()
	h := confined(fh, m, in)
	ctx := context.Background()
	req := writeReq("/home/bob/src/demo")
	req.Mode = ir.WriteAppend
	if _, err := m.Write(ctx, h, in, req); !errors.Is(err, agent.ErrUnsupported) {
		t.Errorf("append: %v", err)
	}
	req = writeReq("")
	if _, err := m.Write(ctx, h, in, req); err == nil {
		t.Error("no folder: written")
	}
	// A history larger than the window the core was told.
	req = writeReq("/home/bob/src/demo")
	req.Items[0].Text = strings.Repeat("word ", ir.FallbackWindow)
	if _, err := m.Write(ctx, h, in, req); err == nil {
		t.Error("too large: written")
	}
	// A UUID the core chose is kept.
	req = writeReq("/home/bob/src/demo")
	req.SessionID = "ABCDEF01-2345-4678-9ABC-DEF012345678"
	res, err := m.Write(ctx, h, in, req)
	if err != nil || res.SessionID != "abcdef01-2345-4678-9abc-def012345678" {
		t.Errorf("chosen id: %+v, %v", res, err)
	}
}

func TestWriteToDesktopStoreAndDesktopResume(t *testing.T) {
	fh, in := target(t)
	m := New()
	h := confined(fh, m, in)
	ctx := context.Background()
	req := writeReq("/home/bob/src/demo")
	req.TargetStore = storeApp
	res, err := m.Write(ctx, h, in, req)
	if err != nil {
		t.Fatalf("Write to desktop store: %v", err)
	}
	db := toGemini + "/antigravity/conversations/" + res.SessionID + ".db"
	if _, ok := fh.SQLFile(db); !ok {
		t.Fatalf("expected DB under desktop store %s", db)
	}
	if srcRow := rows(t, fh, db, "SELECT source FROM trajectory_meta"); len(srcRow) == 0 || srcRow[0]["source"] != int64(pb.TrajectoryCascadeClient) {
		t.Fatalf("desktop write trajectory_meta.source = %+v, want %d", srcRow, pb.TrajectoryCascadeClient)
	}
	trBytes := rows(t, fh, db, "SELECT data FROM trajectory_metadata_blob")[0]["data"].([]byte)
	if tr, err := pb.ReadTrajectory(trBytes); err != nil || tr.ProjectID != defaultAppProject {
		t.Fatalf("desktop write ProjectID = %+v, %v (want %q)", tr, err, defaultAppProject)
	}
	l, err := m.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	s := byID(l)[agent.SessionID(res.SessionID)]
	if m.SessionStoreOf(s) != storeApp || len(s.Kinds) != 1 || s.Kinds[0] != kindApp {
		t.Fatalf("desktop write summary = %+v", s)
	}
	if cmd := m.Resume(in, s.Key, agent.Placement{TargetStore: storeApp, CWD: "/home/bob/src/demo"}, agent.ResumeOptions{}); len(cmd.Argv) != 0 {
		t.Fatalf("desktop Resume argv = %v, want empty", cmd.Argv)
	}
	if _, err := m.ResumeOn(ctx, h, in, s.Key, agent.Placement{CWD: "/home/bob/src/demo"}, agent.ResumeOptions{}); !errors.Is(err, agent.ErrUnsupported) {
		t.Fatalf("ResumeOn desktop session = %v, want ErrUnsupported", err)
	}
	if _, err := m.ResumeOn(ctx, h, in, s.Key, agent.Placement{CWD: "/home/bob/src/demo"}, agent.ResumeOptions{App: true}); !errors.Is(err, agent.ErrUnsupported) {
		t.Fatalf("ResumeOn App=true = %v, want ErrUnsupported", err)
	}
}

func TestReadStagedStoreResolvesSpilledBrainOutput(t *testing.T) {
	fh, m, in := toolsFixture(t, true)
	h := confined(fh, m, in)
	ctx := context.Background()
	listed, err := m.List(ctx, h, in)
	if err != nil {
		t.Fatal(err)
	}
	rootSum := byID(listed)[convTools]
	want, err := m.Read(ctx, h, in, rootSum, ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Bundle(ctx, h, in, rootSum)
	if err != nil {
		t.Fatal(err)
	}
	p := agent.Placement{
		Key:         agent.SessionKey{Agent: id, Session: convTools},
		TargetStore: storeApp,
		CWD:         demoDir,
	}
	mp, err := m.PlanMove(in, in, rootSum, b, p)
	if err != nil {
		t.Fatal(err)
	}
	const stagedGemini = "/tmp/stage/out/gemini"
	stagedHost := agenttest.NewFakeHost("/tmp")
	rw := testRewriter{}
	var stagedMain string
	for _, f := range mp.Files {
		var data []byte
		if f.From.Virtual {
			data, err = m.Materialize(ctx, h, in, rootSum, f.From)
		} else {
			data, err = h.FS().ReadFile(h.Path().Join(in.Root(f.From.Root), f.From.Rel), 1<<20)
		}
		if err != nil {
			t.Fatal(err)
		}
		rewritten, err := m.RewriteFile(ctx, h, in, f, data, p, rw)
		if err != nil {
			t.Fatal(err)
		}
		dst := stagedGemini + "/" + f.ToRel
		stagedHost.Put(dst, rewritten, time.Unix(t0, 0))
		if f.From.Role == agent.RoleMain {
			stagedMain = dst
		}
	}
	// Live antigravity desktop store has no files at all; reading stagedMain must use
	// /tmp/stage/out/gemini/antigravity/brain/... so Cursor matches want.Cursor.
	stagedSum := rootSum
	stagedSum.Path = stagedMain
	got, err := m.Read(ctx, stagedHost, in, stagedSum, ir.Cursor{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Cursor != want.Cursor {
		t.Fatalf("staged Cursor = %+v, want %+v (spilled brain output not resolved from stage)", got.Cursor, want.Cursor)
	}
}
