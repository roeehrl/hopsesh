package antigravity

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// The projection of a conversation's steps onto the IR (§4 of the design):
//
//	USER_INPUT          a prompt, as the person typed it (never agy's wrapper)
//	PLANNER_RESPONSE    its thinking (reasoning: the core keeps it for no other agent), its
//	                    reply, and each tool it called, understood by agy's tool name
//	tool steps          each call's result: GENERIC (every built-in tool of agy 1.5, file
//	                    edits included), RUN_COMMAND, VIEW_FILE, FILE_CHANGE, CODE_ACTION,
//	                    write_to_file and MCP_TOOL; a result shortened in the database is
//	                    read whole from agy's file of it in brain/<id>/.system_generated
//	INVOKE_SUBAGENT     the call's result: what each subagent's conversation answered last
//
// agy's own bookkeeping (CHECKPOINT, CONVERSATION_HISTORY, SYSTEM_MESSAGE, CONFIG,
// DIRECTORY_RULES, BRAIN_UPDATE) and any step that is none of those is left out and
// counted (projection.skipped). Every node is anchored to its step: "step:<idx>" for a
// prompt, a reply or a result, with "/thinking" or "/call/<n>" for a reply's other parts.

// skippedKinds names the bookkeeping steps the projection leaves out.
var skippedKinds = map[int]string{
	pb.StepCheckpoint:          "checkpoint",
	pb.StepConversationHistory: "conversation history",
	pb.StepSystemMessage:       "system message",
	pb.StepConfig:              "config",
	pb.StepDirectoryRules:      "directory rules",
	pb.StepBrainUpdate:         "brain update",
}

// projection is a conversation's nodes, the step each came from, and the steps left out
// by kind.
type projection struct {
	nodes   []ir.Node
	owner   []int // the row each node came from
	skipped map[string]int
	calls   map[string]bool // call ids a reply's tool calls carried
}

// projector reads what a step points to outside its row: a tool's whole output, and a
// subagent's conversation.
type projector struct {
	// fullOutput is the output agy keeps in its file at uri, when it can be read.
	fullOutput func(uri string) (string, bool)
	// subagentAnswer is the last reply of a subagent's conversation.
	subagentAnswer func(cid string) (string, error)
}

// project lifts every step of a conversation.
func (pj projector) project(steps []pb.Step, idxs []int64) *projection {
	p := &projection{skipped: map[string]int{}, calls: map[string]bool{}}
	for i, st := range steps {
		before := len(p.nodes)
		pj.lift(p, st, idxs[i])
		for range p.nodes[before:] {
			p.owner = append(p.owner, i)
		}
	}
	return p
}

// native is a node's native record: the step it came from.
func native(idx int64, typ int, part string) *ir.Native {
	payload, _ := json.Marshal(map[string]any{"idx": idx, "type": typ})
	return &ir.Native{Format: nativeFormat, Anchor: "step:" + strconv.FormatInt(idx, 10) + part, Payload: payload}
}

func (pj projector) lift(p *projection, st pb.Step, idx int64) {
	add := func(n ir.Node, part string) {
		if n.Time.IsZero() {
			n.Time = st.CreatedAt
		}
		n.Native = native(idx, st.Type, part)
		p.nodes = append(p.nodes, n)
	}
	switch {
	case st.Type == pb.StepUserInput:
		if t := promptText(st.UserText); strings.TrimSpace(t) != "" {
			add(ir.Node{Kind: ir.KindMessage, Actor: ir.User, Text: t}, "")
		}
	case st.Type == pb.StepPlannerResponse:
		if strings.TrimSpace(st.Thinking) != "" {
			add(ir.Node{Kind: ir.KindReasoning, Actor: ir.Agent, Text: st.Thinking, Reasoning: &ir.Reasoning{}}, "/thinking")
		}
		if strings.TrimSpace(st.Response) != "" {
			add(ir.Node{Kind: ir.KindMessage, Actor: ir.Agent, Text: st.Response}, "")
		}
		for i, c := range st.ToolCalls {
			p.calls[c.ID] = true
			add(ir.Node{Kind: ir.KindToolCall, Actor: ir.Agent, Tool: understand(c)}, "/call/"+strconv.Itoa(i))
		}
	case st.Subagent != nil:
		pj.subagent(p, st, idx, add)
	case st.Result != nil || st.Error != "" && st.Call != nil:
		pj.result(p, st, idx, add)
	default:
		kind := skippedKinds[st.Type]
		if kind == "" {
			kind = "other (type " + strconv.Itoa(st.Type) + ")"
		}
		p.skipped[kind]++
	}
}

// callFor is the call a tool's step answers: the reply's, or, for a step whose call no
// reply carried (an older agy recorded some calls only on their step), a call node of
// its own from the step's metadata, added first.
func (pj projector) callFor(p *projection, st pb.Step, idx int64, add func(ir.Node, string)) ir.ToolCall {
	c := st.Call
	if c == nil || c.ID == "" {
		id := "step:" + strconv.FormatInt(idx, 10)
		name := ""
		if c != nil {
			name = c.Name
		}
		c = &pb.ToolCall{ID: id, Name: name, Arguments: "{}"}
		if c.Name == "" {
			c.Name = stepToolName(st)
		}
	}
	call := understand(*c)
	if !p.calls[c.ID] {
		p.calls[c.ID] = true
		add(ir.Node{Kind: ir.KindToolCall, Actor: ir.Agent, Tool: call}, "/call")
	}
	return *call
}

// stepToolName names the tool of a step that does not: by its result's field.
func stepToolName(st pb.Step) string {
	switch {
	case st.Subagent != nil:
		return "invoke_subagent"
	case st.Type == pb.StepRunCommand:
		return "run_command"
	case st.Type == pb.StepViewFile:
		return "view_file"
	case st.Type == pb.StepFileChange, st.Type == pb.StepCodeAction:
		return "edit_file"
	case st.Type == pb.StepMCPTool:
		return "mcp_tool"
	}
	return "tool"
}

// exitRE is how agy's run_command reports a command's exit code in its result.
var exitRE = regexp.MustCompile(`^Command exited with code (-?\d+)`)

func (pj projector) result(p *projection, st pb.Step, idx int64, add func(ir.Node, string)) {
	call := pj.callFor(p, st, idx, add)
	r := st.Result
	if r == nil {
		r = &pb.Result{} // a call that failed before it had a result
	}
	out := r.Output
	if r.OutputURI != "" && pj.fullOutput != nil {
		if full, ok := pj.fullOutput(r.OutputURI); ok && len(full) > len(out) {
			out = full
		}
	}
	if out == "" && r.Path != "" {
		verb := "Changed"
		if call.Kind == ir.ToolRead {
			verb = "Read"
		}
		out = verb + " " + r.Path
	}
	res := &ir.ToolResult{CallID: call.CallID, Status: ir.StatusCompleted, Output: out, ExitCode: r.ExitCode}
	if res.ExitCode == nil && call.Kind == ir.ToolExecute {
		if m := exitRE.FindStringSubmatch(out); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				res.ExitCode = &n
			}
		}
	}
	if st.Status == stepError || res.ExitCode != nil && *res.ExitCode != 0 {
		res.Status = ir.StatusFailed
	}
	if st.Error != "" && (st.Status == stepError || st.Result == nil) {
		res.Status = ir.StatusFailed
		res.Output = strings.TrimSpace(strings.Join([]string{st.Error, res.Output}, "\n"))
	}
	add(ir.Node{Kind: ir.KindToolResult, Actor: ir.User, Result: res}, "")
}

// subagent is an INVOKE_SUBAGENT step: its call, and as its result what each subagent's
// conversation answered last.
func (pj projector) subagent(p *projection, st pb.Step, idx int64, add func(ir.Node, string)) {
	if st.Call == nil {
		argsMap := map[string]string{
			"SubagentName": st.Subagent.Name,
			"Prompt":       st.Subagent.Prompt,
		}
		if st.Subagent.Role != "" {
			argsMap["Role"] = st.Subagent.Role
		}
		if st.Subagent.TypeName != "" {
			argsMap["TypeName"] = st.Subagent.TypeName
		}
		args, _ := json.Marshal(argsMap)
		st.Call = &pb.ToolCall{ID: "step:" + strconv.FormatInt(idx, 10), Name: "invoke_subagent", Arguments: string(args)}
	}
	call := pj.callFor(p, st, idx, add)
	for i := len(p.nodes) - 1; i >= 0; i-- {
		if p.nodes[i].Kind == ir.KindToolCall && p.nodes[i].Tool != nil && p.nodes[i].Tool.CallID == call.CallID {
			if p.nodes[i].Tool.Subagent == nil {
				p.nodes[i].Tool.Subagent = &ir.Subagent{}
			}
			if len(st.Subagent.Conversations) > 0 && p.nodes[i].Tool.Subagent.ChildID == "" {
				p.nodes[i].Tool.Subagent.ChildID = st.Subagent.Conversations[0]
			}
			if st.Subagent.TypeName != "" {
				p.nodes[i].Tool.Subagent.TypeName = st.Subagent.TypeName
			}
			if st.Subagent.Role != "" {
				p.nodes[i].Tool.Subagent.Role = st.Subagent.Role
			}
			break
		}
	}
	var parts []string
	failed := st.Status == stepError
	for _, cid := range st.Subagent.Conversations {
		answer, err := "", fmt.Errorf("not read")
		if pj.subagentAnswer != nil {
			answer, err = pj.subagentAnswer(cid)
		}
		switch {
		case err != nil:
			parts = append(parts, fmt.Sprintf("[the subagent's conversation %s could not be read: %v]", cid, err))
		case strings.TrimSpace(answer) == "":
			parts = append(parts, fmt.Sprintf("[the subagent's conversation %s has no answer]", cid))
		default:
			parts = append(parts, answer)
		}
	}
	if len(parts) == 0 && st.Error != "" {
		parts = append(parts, st.Error)
	}
	add(ir.Node{Kind: ir.KindToolResult, Actor: ir.User, Result: &ir.ToolResult{CallID: call.CallID, Status: map[bool]ir.ToolStatus{false: ir.StatusCompleted, true: ir.StatusFailed}[failed],
		Output: strings.Join(parts, "\n\n")}}, "")
}

// stepError is CORTEX_STEP_STATUS_ERROR.
const stepError = pb.StatusError

// lastAnswer is a conversation's last reply.
func lastAnswer(steps []pb.Step) string {
	for i := len(steps) - 1; i >= 0; i-- {
		if steps[i].Type == pb.StepPlannerResponse && strings.TrimSpace(steps[i].Response) != "" {
			return steps[i].Response
		}
	}
	return ""
}

// understand is a tool call as the IR knows it: its name and arguments as agy recorded
// them, and its intent by agy's tool name (toolKind) with the arguments that intent has.
// agy 1.5 names arguments in Go's style (CommandLine, Path, Content, Target, Replacement);
// other spellings are read too.
func understand(c pb.ToolCall) *ir.ToolCall {
	input := json.RawMessage(c.Arguments)
	if strings.TrimSpace(c.Arguments) == "" {
		input = json.RawMessage("{}")
	} else if !json.Valid(input) {
		input, _ = json.Marshal(map[string]string{"arguments": c.Arguments})
	}
	var args map[string]any
	_ = json.Unmarshal(input, &args)
	get := func(keys ...string) string {
		for _, k := range keys {
			for ak, v := range args {
				if strings.EqualFold(ak, k) {
					if s, ok := v.(string); ok && s != "" {
						return s
					}
				}
			}
		}
		return ""
	}
	path := get("AbsolutePath", "Path", "FilePath", "TargetFile", "File", "DirectoryPath", "Uri")
	call := &ir.ToolCall{CallID: c.ID, Name: c.Name, Input: input, Kind: toolKind(c.Name)}
	switch call.Kind {
	case ir.ToolExecute:
		if cmd := get("CommandLine", "Command", "Cmd"); cmd != "" {
			call.Shell = &ir.Shell{Command: cmd, Dir: get("Cwd", "Dir", "WorkingDirectory")}
		}
	case ir.ToolEdit:
		switch {
		case c.Name == "write_file" || c.Name == "write_to_file":
			call.Write = &ir.Write{Path: path, Content: get("Content", "CodeContent")}
		default:
			call.Edit = &ir.Edit{Path: path, Old: get("Target", "TargetContent", "OldString"), New: get("Replacement", "ReplacementContent", "NewString")}
		}
	case ir.ToolRead, ir.ToolDelete:
		call.Path = path
	case ir.ToolSearch:
		call.Search = &ir.Search{Pattern: get("Query", "Pattern", "SearchPattern"), Path: get("SearchPath", "SearchDirectory", "DirectoryPath", "Path")}
	case ir.ToolFetch:
		if u := get("Url", "URL"); u != "" {
			call.URL = u
		} else if q := get("Query"); q != "" {
			call.Search = &ir.Search{Pattern: q}
		}
	case ir.ToolSubagent:
		if c.Name == "invoke_subagent" || c.Name == "browser_subagent" {
			call.Subagent = &ir.Subagent{
				Description: get("SubagentName", "Role", "Name", "TaskName", "Description"),
				Role:        get("Role"),
				TypeName:    get("TypeName"),
				Prompt:      get("Prompt", "Task", "Message"),
			}
		}
	}
	return call
}

// skippedNote says what a projection left out, for a test or a log: "2 system message, 1
// checkpoint".
func (p *projection) skippedNote() string {
	var parts []string
	for k, n := range p.skipped {
		parts = append(parts, fmt.Sprintf("%d %s", n, k))
	}
	slices.Sort(parts)
	return strings.Join(parts, ", ")
}
