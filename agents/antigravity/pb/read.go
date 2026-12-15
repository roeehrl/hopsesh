package pb

import (
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

// Step is what hopsesh reads of a step (gemini_coder.Step, a steps row's step_payload).
type Step struct {
	Type      int
	Status    int
	CreatedAt time.Time
	// UserText is a USER_INPUT step's text as the person sent it: user_response, else
	// its items' text, else its query.
	UserText string
	// Response is a PLANNER_RESPONSE step's reply (modified_response, else response),
	// Thinking its reasoning and ToolCalls the tools it called.
	Response  string
	Thinking  string
	ToolCalls []ToolCall
	// Usage is the model's tokens for the step (metadata.model_usage).
	Usage Usage
	// Call is the tool call a tool's step answers (metadata.tool_call; an MCP tool's own
	// call when the metadata names none).
	Call *ToolCall
	// Result is what a tool's step returned: a GENERIC step's (every built-in tool of agy
	// 1.5), or a RUN_COMMAND, VIEW_FILE, FILE_CHANGE, CODE_ACTION, write_to_file or
	// MCP_TOOL step's. Nil for a step that holds none of those.
	Result *Result
	// Subagent is an INVOKE_SUBAGENT step's call.
	Subagent *SubagentRun
	// Error is the step's error (error: full_error, else short_error, else the message
	// for the user).
	Error string
}

// Result is what a tool's step holds of its result.
type Result struct {
	// Output is the tool's output as the step keeps it, which may be shortened:
	// OutputURI (a GENERIC result's full_output_uri) then names agy's file with all of it.
	Output, OutputURI string
	// ExitCode is a command's exit code, when the step records one.
	ExitCode *int
	// Path is the file a file step read or changed, as agy records it (a file:// URI).
	Path string
}

// SubagentRun is an INVOKE_SUBAGENT step: the subagent's name, type/role, the prompt it was
// given and the conversations it ran in (the step's conversation_id, then its results').
type SubagentRun struct {
	Name, TypeName, Role, Prompt string
	Conversations                []string
}

// ToolCall is a tool the model called.
type ToolCall struct {
	ID, Name  string
	Arguments string // JSON
}

// Usage is a model call's tokens (ModelUsageStats).
type Usage struct {
	Input, Output, CacheRead, CacheWrite, Thinking uint64
}

// Total is every token the call counted.
func (u Usage) Total() uint64 { return u.Input + u.Output + u.CacheRead + u.CacheWrite }

// ReadStep reads a step after checking its format (Check).
func ReadStep(b []byte) (Step, error) {
	if err := Check(b, StepMessage); err != nil {
		return Step{}, err
	}
	m, _ := Decode(b)
	s := Step{Type: int(uintOf(m, 1)), Status: int(uintOf(m, 4))}
	meta := sub(m, 5)
	s.CreatedAt = timeOf(sub(meta, 1))
	s.Usage = usageOf(sub(meta, 9))
	if in, ok := m.Last(19); ok {
		u, _ := Decode(in.Bytes())
		s.UserText = stringOf(u, 2)
		if s.UserText == "" {
			var parts []string
			for _, it := range u.All(3) {
				item, _ := Decode(it.Bytes())
				if t := stringOf(item, 1); t != "" {
					parts = append(parts, t)
				}
			}
			s.UserText = strings.Join(parts, "")
		}
		if s.UserText == "" {
			s.UserText = stringOf(u, 1)
		}
	}
	if c, ok := meta.Last(4); ok {
		s.Call = toolCallOf(c)
	}
	if e := sub(m, 31); e != nil {
		for _, num := range []protowire.Number{3, 2, 1} {
			if s.Error = stringOf(e, num); s.Error != "" {
				break
			}
		}
	}
	s.Result = resultOf(m, &s)
	if _, ok := m.Last(143); ok {
		inv := sub(m, 143)
		run := &SubagentRun{Name: stringOf(inv, 1), Prompt: stringOf(inv, 2)}
		add := func(cid string) {
			if cid != "" && !slices.Contains(run.Conversations, cid) {
				run.Conversations = append(run.Conversations, cid)
			}
		}
		add(stringOf(inv, 5))
		for _, r := range inv.All(10) {
			res, _ := Decode(r.Bytes())
			add(stringOf(res, 1))
		}
		s.Subagent = run
	}
	if s.Type == StepGeneric && s.Subagent == nil {
		if anyPayload := sub(sub(sub(m, 140), 2), 6); len(anyPayload) > 0 &&
			strings.HasSuffix(stringOf(anyPayload, 1), "/exa.cortex.core.tools.InvokeSubagent") {
			if f, ok := anyPayload.Last(2); ok {
				if inv, err := Decode(f.Bytes()); err == nil {
					run := &SubagentRun{}
					add := func(cid string) {
						if cid != "" && !slices.Contains(run.Conversations, cid) {
							run.Conversations = append(run.Conversations, cid)
						}
					}
					for _, spf := range inv.All(1) {
						sp, _ := Decode(spf.Bytes())
						if run.TypeName == "" {
							run.TypeName = stringOf(sp, 1)
						}
						if run.Role == "" {
							run.Role = stringOf(sp, 2)
						}
						if run.Prompt == "" {
							run.Prompt = stringOf(sp, 3)
						}
					}
					for _, rf := range inv.All(2) {
						sr, _ := Decode(rf.Bytes())
						add(stringOf(sr, 1))
					}
					if run.Role != "" {
						run.Name = run.Role
					} else {
						run.Name = run.TypeName
					}
					if len(run.Conversations) > 0 || run.Prompt != "" || run.Name != "" {
						s.Subagent = run
					}
				}
			}
		}
	}
	if pr, ok := m.Last(20); ok {
		p, _ := Decode(pr.Bytes())
		s.Response = stringOf(p, 8)
		if s.Response == "" {
			s.Response = stringOf(p, 1)
		}
		s.Thinking = stringOf(p, 3)
		for _, tc := range p.All(7) {
			s.ToolCalls = append(s.ToolCalls, *toolCallOf(tc))
		}
	}
	return s, nil
}

// toolCallOf reads a ChatToolCall field.
func toolCallOf(f Field) *ToolCall {
	c, _ := Decode(f.Bytes())
	return &ToolCall{ID: stringOf(c, 1), Name: stringOf(c, 2), Arguments: stringOf(c, 3)}
}

// resultOf is a tool step's result, from whichever of the result fields it has.
func resultOf(m Message, s *Step) *Result {
	if _, ok := m.Last(140); ok { // generic: every built-in tool of agy 1.5
		r := sub(sub(m, 140), 2)
		return &Result{Output: stringOf(r, 1), OutputURI: stringOf(r, 7)}
	}
	if _, ok := m.Last(28); ok { // run_command
		rc := sub(m, 28)
		out := stringOf(sub(rc, 21), 1)
		if out == "" {
			out = stringOf(sub(rc, 21), 2)
		}
		if out == "" {
			out = strings.TrimRight(strings.Join(slices.DeleteFunc([]string{stringOf(rc, 4), stringOf(rc, 5)}, func(x string) bool { return x == "" }), "\n"), "\n")
		}
		code := int(int32(uintOf(rc, 6))) // proto3: 0 is not written
		return &Result{Output: out, ExitCode: &code}
	}
	if _, ok := m.Last(14); ok { // view_file
		v := sub(m, 14)
		return &Result{Output: stringOf(v, 4), Path: stringOf(v, 1)}
	}
	if _, ok := m.Last(47); ok { // mcp_tool
		mt := sub(m, 47)
		if f, ok := mt.Last(2); ok && s.Call == nil {
			s.Call = toolCallOf(f)
		}
		return &Result{Output: stringOf(mt, 3)}
	}
	if _, ok := m.Last(98); ok { // file_change
		fc := sub(m, 98)
		return &Result{Output: stringOf(fc, 5), Path: stringOf(fc, 1)}
	}
	if _, ok := m.Last(10); ok { // code_action
		ca := sub(m, 10)
		out := stringOf(ca, 26)
		if out == "" {
			out = stringOf(ca, 8)
		}
		return &Result{Output: out}
	}
	if _, ok := m.Last(23); ok { // write_to_file
		return &Result{Path: stringOf(sub(m, 23), 1)}
	}
	return nil
}

// Trajectory is what hopsesh reads of a conversation's metadata (CortexTrajectoryMetadata,
// its trajectory_metadata_blob row "main").
type Trajectory struct {
	// Workspaces are the workspace folders' file:// URIs, in order: the workspaces'
	// workspace_folder_absolute_uri, then workspace_uris not among them.
	Workspaces []string
	Branch     string // the first workspace's git branch
	CreatedAt  time.Time
	ParentID        string // parent_conversation_id: set for a subagent's conversation
	RootID          string
	ProjectID       string
	Nesting         int // nesting_depth
	SubagentType    string
	SubagentRole    string
	SubagentPrompt  string
	SubagentInherit bool
}

// ReadTrajectory reads a conversation's metadata after checking its format.
func ReadTrajectory(b []byte) (Trajectory, error) {
	if err := Check(b, TrajectoryMessage); err != nil {
		return Trajectory{}, err
	}
	m, _ := Decode(b)
	t := Trajectory{CreatedAt: timeOf(sub(m, 2)), ParentID: stringOf(m, 5), RootID: stringOf(m, 6),
		ProjectID: stringOf(m, 18), Nesting: int(int32(uintOf(m, 17)))}
	if sp := sub(m, 8); len(sp) > 0 {
		t.SubagentType = stringOf(sp, 1)
		t.SubagentRole = stringOf(sp, 2)
		t.SubagentPrompt = stringOf(sp, 3)
		t.SubagentInherit = uintOf(sp, 4) != 0
	}
	seen := map[string]bool{}
	add := func(u string) {
		if u != "" && !seen[u] {
			seen[u] = true
			t.Workspaces = append(t.Workspaces, u)
		}
	}
	for i, w := range m.All(1) {
		ws, _ := Decode(w.Bytes())
		add(stringOf(ws, 1))
		if i == 0 {
			t.Branch = stringOf(ws, 4)
		}
	}
	for _, u := range m.All(7) {
		add(string(u.Bytes()))
	}
	return t, nil
}

// Generation is what hopsesh reads of one model call (CortexStepGeneratorMetadata, a
// gen_metadata row).
type Generation struct {
	// Model is the model that answered (chat_model.response_model), Display its name for
	// people (model_display_name).
	Model, Display string
	Usage          Usage
	// ContextUsed and ContextWindow are the conversation's estimated tokens when the call
	// started and the model's window, as Antigravity counted them (0 when unknown).
	ContextUsed, ContextWindow int
}

// ReadGeneration reads one model call's metadata after checking its format.
func ReadGeneration(b []byte) (Generation, error) {
	if err := Check(b, GeneratorMessage); err != nil {
		return Generation{}, err
	}
	m, _ := Decode(b)
	cm := sub(m, 1)
	g := Generation{Model: stringOf(cm, 19), Display: stringOf(cm, 21), Usage: usageOf(sub(cm, 4))}
	cw := sub(sub(cm, 9), 10)
	g.ContextUsed, g.ContextWindow = int(int32(uintOf(cw, 1))), int(int32(uintOf(cw, 4)))
	return g, nil
}

// MetadataTime is the newest time a step's metadata holds (CortexStepMetadata, a steps
// row's metadata column): completed, finished generating or created. It is zero when none
// reads.
func MetadataTime(b []byte) time.Time {
	m, err := Decode(b)
	if err != nil {
		return time.Time{}
	}
	var t time.Time
	for _, num := range []protowire.Number{1, 7, 8} {
		if x := timeOf(sub(m, num)); x.After(t) {
			t = x
		}
	}
	return t
}

func usageOf(m Message) Usage {
	return Usage{Input: uintOf(m, 2), Output: uintOf(m, 3), CacheWrite: uintOf(m, 4), CacheRead: uintOf(m, 5), Thinking: uintOf(m, 9)}
}

// sub is a message field's message (none when it is missing or does not parse).
func sub(m Message, num protowire.Number) Message {
	f, ok := m.Last(num)
	if !ok {
		return nil
	}
	out, _ := Decode(f.Bytes())
	return out
}

func stringOf(m Message, num protowire.Number) string {
	if f, ok := m.Last(num); ok {
		return string(f.Bytes())
	}
	return ""
}

func uintOf(m Message, num protowire.Number) uint64 {
	if f, ok := m.Last(num); ok {
		return f.Uint()
	}
	return 0
}

// timeOf is a google.protobuf.Timestamp (zero when it is missing).
func timeOf(m Message) time.Time {
	if uintOf(m, 1) == 0 {
		return time.Time{}
	}
	return time.Unix(int64(uintOf(m, 1)), int64(int32(uintOf(m, 2)))).UTC()
}
