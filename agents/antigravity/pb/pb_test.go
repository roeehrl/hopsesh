package pb

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

// Every fixture is made here: made-up text and paths, never a real conversation.

func ts(sec int64) *Builder { return new(Builder).Varint(1, uint64(sec)).Varint(2, 5000) }

// userStep is a USER_INPUT step as Antigravity writes one, with fields the schema does not
// know around the ones it reads.
func userStep(text string) []byte {
	in := new(Builder).String(2, text).
		Message(3, new(Builder).String(1, text)).
		Message(12, new(Builder).Message(1, new(Builder).Message(13, new(Builder).String(1, "read_file(/Users/alice)")))).
		String(19, "client-1")
	meta := new(Builder).Message(1, ts(1797000000)).Varint(3, 4).String(12, "exec-1").
		Message(20, new(Builder).String(1, "traj-1").String(5, "conv-1"))
	return new(Builder).Varint(1, StepUserInput).Varint(4, 3).Message(5, meta).Message(19, in).Encode()
}

// plannerStep is a PLANNER_RESPONSE step with a reply, reasoning, a signature and a tool
// call whose arguments name a path.
func plannerStep(reply, args string) []byte {
	call := new(Builder).String(1, "call_1").String(2, "read_file").String(3, args).Raw(7, []byte("\x12\x8a\x10sig/Users/alice/src/demo"))
	pr := new(Builder).String(1, reply).String(3, "thinking about it").String(6, "msg-1").Message(7, call).
		String(8, reply).Raw(14, []byte{0x12, 0xff, 0x01, 0x02})
	usage := new(Builder).Varint(1, 532).Varint(2, 10187).Varint(3, 448).Varint(5, 21951).Varint(9, 417)
	meta := new(Builder).Message(1, ts(1797000005)).Varint(3, 2).Message(9, usage).Varint(11, 532)
	return new(Builder).Varint(1, StepPlannerResponse).Varint(4, 3).Message(5, meta).Message(20, pr).Encode()
}

func TestRoundTripIsByteForByte(t *testing.T) {
	odd := []byte{
		0x0a, 0x83, 0x80, 0x00, 'a', 'b', 'c', // a length in a longer varint than needed
		0x98, 0x80, 0x00, 0x07, // a tag in a longer varint than needed
		0x23, 0x08, 0x01, 0x24, // a group
		0x7a, 0x03, 0x01, 0x02, 0x03, // a packed list
		0x0d, 1, 2, 3, 4, // fixed32
		0x11, 1, 2, 3, 4, 5, 6, 7, 8, // fixed64
		0x08, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01, // -1 as an int32
	}
	for name, b := range map[string][]byte{
		"user":    userStep("Fix the build in /Users/alice/src/demo"),
		"planner": plannerStep("Done.", `{"path":"/Users/alice/src/demo/main.go"}`),
		"odd":     odd,
		"empty":   {},
	} {
		m, err := Decode(b)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := m.Encode(); !bytes.Equal(got, b) {
			t.Errorf("%s: decode and encode changed the bytes:\n%x\n%x", name, b, got)
		}
		out, err := Rewrite(b, StepMessage, Rewriter{Old: []string{"/Users/nobody"}, Text: func(s string) string { return s }})
		if err != nil || !bytes.Equal(out, b) {
			t.Errorf("%s: a rewrite with nothing to map changed the bytes (%v)", name, err)
		}
	}
}

func TestDecodeRefusesWhatIsNoMessage(t *testing.T) {
	for _, b := range [][]byte{{0x0a, 0x05, 'a'}, {0x00}, {0x0f}, {0x24}, {0x08}} {
		if _, err := Decode(b); !errors.Is(err, ErrFormat) {
			t.Errorf("%x: %v", b, err)
		}
	}
}

func TestReadStep(t *testing.T) {
	s, err := ReadStep(userStep("hello there"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Type != StepUserInput || s.Status != 3 || s.UserText != "hello there" || !s.CreatedAt.Equal(time.Unix(1797000000, 5000).UTC()) {
		t.Fatalf("user step: %+v", s)
	}
	s, err = ReadStep(plannerStep("All done.", `{"a":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if s.Type != StepPlannerResponse || s.Response != "All done." || s.Thinking != "thinking about it" ||
		len(s.ToolCalls) != 1 || s.ToolCalls[0].Name != "read_file" || s.ToolCalls[0].Arguments != `{"a":1}` {
		t.Fatalf("planner step: %+v", s)
	}
	if s.Usage != (Usage{Input: 10187, Output: 448, CacheRead: 21951, Thinking: 417}) || s.Usage.Total() != 10187+448+21951 {
		t.Fatalf("usage: %+v", s.Usage)
	}
	// Only the items: their text.
	b := new(Builder).Varint(1, StepUserInput).Message(19, new(Builder).Message(3, new(Builder).String(1, "from "))).Encode()
	b = append(b, new(Builder).Message(19, new(Builder).Message(3, new(Builder).String(1, "items"))).Encode()...)
	if s, err := ReadStep(b); err != nil || s.UserText != "items" {
		t.Fatalf("the last user_input counts: %+v %v", s, err)
	}
}

// A field the schema knows that comes with another wire type is a format hopsesh does
// not read, at any depth, named in the error.
func TestCheckRefusesAChangedWireType(t *testing.T) {
	for want, b := range map[string][]byte{
		"gemini_coder.Step.user_input": new(Builder).Varint(1, StepUserInput).Varint(19, 7).Encode(),
		"gemini_coder.Step.planner_response.tool_calls.name": new(Builder).Varint(1, StepPlannerResponse).
			Message(20, new(Builder).Message(7, new(Builder).Varint(2, 1))).Encode(),
		"gemini_coder.Step.type": new(Builder).String(1, "USER_INPUT").Encode(),
	} {
		_, err := ReadStep(b)
		if !errors.Is(err, ErrFormat) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	// A packed list of a repeated number is that number's field.
	traj := new(Builder).Raw(15, []byte{1, 2, 3}).Varint(17, 1).String(5, "parent-1").Encode()
	if tr, err := ReadTrajectory(traj); err != nil || tr.Nesting != 1 || tr.ParentID != "parent-1" {
		t.Fatalf("trajectory: %+v %v", tr, err)
	}
}

func TestReadTrajectoryAndGeneration(t *testing.T) {
	traj := new(Builder).
		Message(1, new(Builder).String(1, "file:///Users/alice/src/demo").Message(3, new(Builder))).
		Message(2, ts(1797000000)).String(6, "root-1").String(7, "file:///Users/alice/src/demo").String(7, "file:///Users/alice/src/other").
		String(18, "default-cli-project").Encode()
	tr, err := ReadTrajectory(traj)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(tr.Workspaces, " ") != "file:///Users/alice/src/demo file:///Users/alice/src/other" || tr.RootID != "root-1" || tr.ProjectID != "default-cli-project" || tr.CreatedAt.Unix() != 1797000000 {
		t.Fatalf("trajectory: %+v", tr)
	}
	cw := new(Builder).Varint(1, 28184).Varint(4, 512000)
	cm := new(Builder).String(1, "You are a test.").Varint(3, 532).Message(4, new(Builder).Varint(2, 2188).Varint(3, 77)).
		Message(9, new(Builder).Varint(2, 0xffffffffffffffff).Message(10, cw)).String(19, "gemini-test-model").String(21, "Gemini Test")
	g, err := ReadGeneration(new(Builder).Message(1, cm).Varint(2, 3).Encode())
	if err != nil {
		t.Fatal(err)
	}
	if g.Model != "gemini-test-model" || g.Display != "Gemini Test" || g.ContextUsed != 28184 || g.ContextWindow != 512000 || g.Usage.Input != 2188 {
		t.Fatalf("generation: %+v", g)
	}
}

// mapper is a text rewriter over every form of one mapping, as the core's would be.
func mapper(pairs ...string) Rewriter {
	rw := Rewriter{}
	for i := 0; i < len(pairs); i += 2 {
		rw.Old = append(rw.Old, pairs[i])
		rw.New = append(rw.New, pairs[i+1])
	}
	rw.Text = func(s string) string {
		for i := 0; i < len(pairs); i += 2 {
			s = strings.ReplaceAll(s, pairs[i], "\x00"+pairs[i+1]+"\x00")
		}
		return strings.ReplaceAll(s, "\x00", "")
	}
	return rw
}

func TestRewriteMapsKnownAndUnknownFields(t *testing.T) {
	const (
		oldDir = "/Users/alice/src/demo"
		newDir = "/home/alice/projects/demo-moved"
	)
	// A step field the schema does not declare (13, grep_search's): its text, a nested
	// message with a file:// URI, numbers and a binary field with no path.
	run := new(Builder).String(1, "cd "+oldDir+" && make").
		Message(2, new(Builder).String(1, "file://"+oldDir+"/out.txt").Varint(2, 9)).
		Raw(3, []byte{0xff, 0xfe, 0x00}).Varint(4, 1)
	step := new(Builder).Varint(1, StepRunCommand).Varint(4, 3).
		Message(5, new(Builder).Message(1, ts(1797000000)).
			Message(4, new(Builder).String(1, "call_9").String(2, "run_command").String(3, `{"cwd":"`+oldDir+`","cmd":"ls"}`).
				Raw(7, []byte("sig"+oldDir)))).
		Message(13, run).
		String(300, "a field from a newer Antigravity naming "+oldDir).
		Raw(301, []byte{0x01, 0x02})
	b := step.Encode()
	rw := mapper(oldDir, newDir, "file://"+oldDir, "file://"+newDir)
	var jsonCalls int
	rw.JSON = func(s string) (string, error) {
		jsonCalls++
		var v map[string]any
		if err := json.Unmarshal([]byte(s), &v); err != nil {
			return "", err
		}
		return rw.Text(s), nil
	}
	out, err := Rewrite(b, StepMessage, rw)
	if err != nil {
		t.Fatal(err)
	}
	if jsonCalls != 1 {
		t.Errorf("the JSON rewriter ran %d times", jsonCalls)
	}
	if bytes.Contains(out, []byte("cd "+oldDir)) || !bytes.Contains(out, []byte("cd "+newDir+" && make")) ||
		!bytes.Contains(out, []byte("file://"+newDir+"/out.txt")) || !bytes.Contains(out, []byte(`{"cwd":"`+newDir+`","cmd":"ls"}`)) ||
		!bytes.Contains(out, []byte("newer Antigravity naming "+newDir)) {
		t.Fatalf("not rewritten: %q", out)
	}
	// The signature is the same bytes, though it holds the old path.
	if !bytes.Contains(out, []byte("sig"+oldDir)) {
		t.Fatal("a signature changed")
	}
	// Lengths were re-encoded: the result parses to the same fields, and reads.
	m, err := Decode(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != 6 {
		t.Fatalf("%d fields", len(m))
	}
	nested, _ := Decode(m[3].Bytes())
	if len(nested) != 4 || !bytes.Equal(nested[2].Value, []byte{0x03, 0xff, 0xfe, 0x00}) || nested[3].Uint() != 1 {
		t.Fatalf("the unknown message's other fields changed: %+v", nested)
	}
	if !bytes.Equal(m[5].Value, []byte{0x02, 0x01, 0x02}) || !bytes.Equal(m[0].Tag, []byte{0x08}) {
		t.Fatal("fields without the path changed")
	}
	s, err := ReadStep(out)
	if err != nil || s.Type != StepRunCommand {
		t.Fatalf("%+v %v", s, err)
	}
}

// Bytes that hold an old path but are neither a message nor text are never guessed at.
func TestRewriteRefusesBinaryItCannotRead(t *testing.T) {
	b := new(Builder).Varint(1, StepGeneric).Raw(77, append([]byte{0xff, 0x00, 0xfe}, "/Users/alice/src/demo"...)).Encode()
	_, err := Rewrite(b, StepMessage, mapper("/Users/alice/src/demo", "/srv/demo"))
	if err == nil || !strings.Contains(err.Error(), "gemini_coder.Step.#77") {
		t.Fatalf("got %v", err)
	}
}

// A field the schema knows with another wire type is refused, not rewritten.
func TestRewriteRefusesAChangedWireType(t *testing.T) {
	b := new(Builder).Varint(1, StepUserInput).Varint(19, 7).String(300, "/Users/alice/src/demo").Encode()
	if _, err := Rewrite(b, StepMessage, mapper("/Users/alice/src/demo", "/srv/demo")); !errors.Is(err, ErrFormat) {
		t.Fatalf("got %v", err)
	}
}

// The check after the rewrite fails one that left an old path behind.
func TestRewriteChecksNothingIsLeft(t *testing.T) {
	b := userStep("look in /Users/alice/src/demo please")
	rw := mapper("/Users/alice/src/demo", "/srv/demo")
	rw.Text = func(s string) string { return s } // a rewriter that maps nothing
	_, err := Rewrite(b, StepMessage, rw)
	if err == nil || !strings.Contains(err.Error(), "user_input.user_response still holds") {
		t.Fatalf("got %v", err)
	}
	// A path that only starts like the old one is another path: one the core's rewriter
	// leaves, and the check too.
	rw = mapper("/Users/al", "/srv/al")
	rw.Text = func(s string) string { return s }
	if out, err := Rewrite(userStep("see /Users/alice"), StepMessage, rw); err != nil || !bytes.Contains(out, []byte("see /Users/alice")) {
		t.Fatalf("%v %q", err, out)
	}
}

// A folder moved into itself: the new path holds the old one, which is not left over.
func TestRewriteIntoASubfolder(t *testing.T) {
	out, err := Rewrite(userStep("open /Users/alice/src/demo/a.go"), StepMessage, mapper("/Users/alice/src/demo", "/Users/alice/src/demo/v2"))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := ReadStep(out)
	if s.UserText != "open /Users/alice/src/demo/v2/a.go" {
		t.Fatalf("%q", s.UserText)
	}
}

func TestRewriteNeedsAKnownMessageAndATextRewriter(t *testing.T) {
	if _, err := Rewrite(nil, "no.such.Message", mapper("/a", "/b")); err == nil {
		t.Fatal("an unknown message was rewritten")
	}
	if _, err := Rewrite(nil, StepMessage, Rewriter{Old: []string{"/a"}}); err == nil {
		t.Fatal("a rewrite without a text rewriter ran")
	}
}

// Every message a field names is in the schema, and every field's kind is one hopsesh
// encodes: the drift check compares these with Antigravity's own descriptors.
func TestSchemaIsWhole(t *testing.T) {
	for _, name := range Messages() {
		ms := Schema(name)
		for num, fs := range ms.Fields {
			if fs.Name == "" || fs.Kind == 0 || num < protowire.MinValidNumber {
				t.Errorf("%s.%d: %+v", name, num, fs)
			}
			if fs.Of != "" && Schema(fs.Of) == nil {
				t.Errorf("%s.%s names %s, which the schema does not have", name, fs.Name, fs.Of)
			}
		}
	}
}

func TestRewriteUnknown(t *testing.T) {
	rw := Rewriter{Old: []string{"/a/demo"}, New: []string{"/b/work"}, Text: func(s string) string { return strings.ReplaceAll(s, "/a/demo", "/b/work") }}
	b := new(Builder).Varint(1, 7).Message(2, new(Builder).String(1, "file:///a/demo/x.go")).String(3, "in /a/demo").Encode()
	out, err := RewriteUnknown(b, "executor_metadata", rw)
	if err != nil {
		t.Fatal(err)
	}
	want := new(Builder).Varint(1, 7).Message(2, new(Builder).String(1, "file:///b/work/x.go")).String(3, "in /b/work").Encode()
	if !bytes.Equal(out, want) {
		t.Fatalf("%x", out)
	}
	none := new(Builder).String(1, "nothing here").Encode()
	if out, err := RewriteUnknown(none, "x", rw); err != nil || !bytes.Equal(out, none) {
		t.Fatalf("untouched: %v", err)
	}
	if _, err := RewriteUnknown([]byte("\xff\xff/a/demo"), "x", rw); err == nil {
		t.Fatal("rewrote bytes that are no message")
	}
}

func TestFieldBytesAndSetBytes(t *testing.T) {
	b := new(Builder).Varint(1, 2).String(18, "proj-1").String(7, "x").Encode()
	if v, ok := FieldBytes(b, 18); !ok || string(v) != "proj-1" {
		t.Fatalf("%q %v", v, ok)
	}
	if _, ok := FieldBytes(b, 1); ok {
		t.Fatal("a varint read as bytes")
	}
	out, err := SetBytes(b, 18, []byte("default-cli-project"))
	if err != nil {
		t.Fatal(err)
	}
	if want := new(Builder).Varint(1, 2).String(18, "default-cli-project").String(7, "x").Encode(); !bytes.Equal(out, want) {
		t.Fatalf("%x", out)
	}
	if out, _ := SetBytes(new(Builder).Varint(1, 2).Encode(), 18, []byte("p")); !bytes.Equal(out, new(Builder).Varint(1, 2).String(18, "p").Encode()) {
		t.Fatalf("added: %x", out)
	}
	if _, err := SetBytes(b, 1, []byte("p")); err == nil {
		t.Fatal("set bytes on a varint")
	}
}

func TestReadGenericInvokeSubagentAndSpec(t *testing.T) {
	traj := new(Builder).
		String(5, "parent-uuid").
		String(6, "root-uuid").
		Varint(17, 1).
		Message(8, new(Builder).String(1, "research").String(2, "Echo Tester").String(3, "Reply PONG").Varint(4, 1)).
		Encode()
	tr, err := ReadTrajectory(traj)
	if err != nil {
		t.Fatalf("ReadTrajectory: %v", err)
	}
	if tr.SubagentType != "research" || tr.SubagentRole != "Echo Tester" || tr.SubagentPrompt != "Reply PONG" || !tr.SubagentInherit {
		t.Fatalf("unexpected subagent_spec in trajectory: %+v", tr)
	}

	inv := new(Builder).
		Message(1, new(Builder).String(1, "research").String(2, "Echo Tester").String(3, "Reply PONG")).
		Message(2, new(Builder).String(1, "sub-conv-1").String(2, "file:///Users/alice/src/demo/.gemini/brain/sub-conv-1/transcript.jsonl")).
		Encode()
	anyVal := new(Builder).
		String(1, "type.googleapis.com/exa.cortex.core.tools.InvokeSubagent").
		Raw(2, inv)
	res := new(Builder).
		String(1, `Created subagent {"conversationId":"sub-conv-1"}`).
		Message(6, anyVal)
	step := new(Builder).
		Varint(1, StepGeneric).
		Varint(4, 3).
		Message(140, new(Builder).Message(2, res)).
		Encode()

	st, err := ReadStep(step)
	if err != nil {
		t.Fatalf("ReadStep: %v", err)
	}
	if st.Subagent == nil || st.Subagent.TypeName != "research" || st.Subagent.Role != "Echo Tester" || st.Subagent.Prompt != "Reply PONG" {
		t.Fatalf("unexpected decoded SubagentRun: %+v", st.Subagent)
	}
	if len(st.Subagent.Conversations) != 1 || st.Subagent.Conversations[0] != "sub-conv-1" {
		t.Fatalf("expected conversation sub-conv-1, got %+v", st.Subagent.Conversations)
	}

	out, err := Rewrite(step, StepMessage, mapper("/Users/alice/src/demo", "/home/bob/demo", "file:///Users/alice/src/demo", "file:///home/bob/demo"))
	if err != nil {
		t.Fatalf("Rewrite failed on Generic InvokeSubagent: %v", err)
	}
	if !bytes.Contains(out, []byte("file:///home/bob/demo/.gemini/brain/sub-conv-1/transcript.jsonl")) {
		t.Fatalf("expected log_absolute_uri rewritten inside Any value")
	}
}
