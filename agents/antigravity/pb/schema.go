package pb

import (
	"fmt"
	"strconv"

	"google.golang.org/protobuf/encoding/protowire"
)

// The partial schema: the messages hopsesh reads, and of each only the fields it reads or
// must know to rewrite paths safely. Names are Antigravity's own, so the drift check
// (PR 7) can compare each field's number and wire type with those of the latest release.
// Every other field is unknown here and kept as it is.

// Kind is what a field holds.
type Kind uint8

const (
	Varint  Kind = iota + 1 // an integer, bool or enum (packed when repeated)
	Fixed32                 // a float, fixed32 or sfixed32
	String                  // text: a rewrite maps the paths in it
	JSON                    // text holding JSON (a tool call's arguments): the JSON rewriter maps it
	Opaque                  // bytes or text a rewrite never changes (signatures)
	Msg                     // a message: of Field.Of, or of fields the schema does not know
)

// wire is the wire type a field of the kind is encoded with.
func (k Kind) wire() protowire.Type {
	switch k {
	case Varint:
		return protowire.VarintType
	case Fixed32:
		return protowire.Fixed32Type
	}
	return protowire.BytesType
}

// FieldSpec is a field the schema knows.
type FieldSpec struct {
	Name     string
	Kind     Kind
	Of       string // Msg: the message's name in the schema; "" when its fields are unknown
	Repeated bool
}

// MessageSpec is a message the schema knows, its fields by number.
type MessageSpec struct {
	Name   string
	Fields map[protowire.Number]FieldSpec
}

// Names of the messages hopsesh reads.
const (
	StepMessage       = "gemini_coder.Step"
	TrajectoryMessage = "exa.cortex_pb.CortexTrajectoryMetadata"
	GeneratorMessage  = "exa.cortex_pb.CortexStepGeneratorMetadata"
)

// Step types (CortexStepType) the module tells apart; a step's type is also its row's
// step_type column.
const (
	StepFinish              = 2
	StepCodeAction          = 5
	StepViewFile            = 8
	StepUserInput           = 14
	StepPlannerResponse     = 15
	StepRunCommand          = 21
	StepCheckpoint          = 23
	StepMCPTool             = 38
	StepBrainUpdate         = 55
	StepFileChange          = 86
	StepConversationHistory = 98
	StepSystemMessage       = 101
	StepInvokeSubagent      = 127
	StepGeneric             = 132
	StepDirectoryRules      = 139
	StepConfig              = 141
)

func f(name string, k Kind) FieldSpec   { return FieldSpec{Name: name, Kind: k} }
func rep(name string, k Kind) FieldSpec { return FieldSpec{Name: name, Kind: k, Repeated: true} }
func msg(name, of string) FieldSpec     { return FieldSpec{Name: name, Kind: Msg, Of: of} }
func msgs(name, of string) FieldSpec    { return FieldSpec{Name: name, Kind: Msg, Of: of, Repeated: true} }
func anyMsg(name string) FieldSpec      { return FieldSpec{Name: name, Kind: Msg} }
func spec(name string, fs map[protowire.Number]FieldSpec) *MessageSpec {
	return &MessageSpec{Name: name, Fields: fs}
}

const (
	timestamp  = "google.protobuf.Timestamp"
	duration   = "google.protobuf.Duration"
	toolCall   = "exa.codeium_common_pb.ChatToolCall"
	usageStats = "exa.codeium_common_pb.ModelUsageStats"
	stringMap  = "map<string,string>"
)

// schema is every message the partial schema knows, by name.
var schema = map[string]*MessageSpec{}

func init() {
	for _, m := range []*MessageSpec{
		spec(StepMessage, map[protowire.Number]FieldSpec{
			1:   f("type", Varint),
			4:   f("status", Varint),
			5:   msg("metadata", "exa.cortex_pb.CortexStepMetadata"),
			6:   anyMsg("subtrajectory"),
			10:  msg("code_action", "exa.cortex_pb.CortexStepCodeAction"),
			14:  msg("view_file", "exa.cortex_pb.CortexStepViewFile"),
			19:  msg("user_input", "exa.cortex_pb.CortexStepUserInput"),
			20:  msg("planner_response", "exa.cortex_pb.CortexStepPlannerResponse"),
			23:  msg("write_to_file", "exa.cortex_pb.CortexStepWriteToFile"),
			28:  msg("run_command", "exa.cortex_pb.CortexStepRunCommand"),
			31:  msg("error", "exa.cortex_pb.CortexErrorDetails"),
			47:  msg("mcp_tool", "exa.cortex_pb.CortexStepMcpTool"),
			98:  msg("file_change", "exa.cortex_pb.CortexStepFileChange"),
			114: anyMsg("system_message"),
			133: anyMsg("permissions"),
			140: msg("generic", "exa.cortex_pb.CortexStepGeneric"),
			143: msg("invoke_subagent", "exa.cortex_pb.CortexStepInvokeSubagent"),
			147: {Name: "completed_interactions", Kind: Msg, Repeated: true},
			148: anyMsg("task_details"),
			158: anyMsg("custom_extensions"),
			159: msg("generic_step", StepMessage),
		}),
		spec("exa.cortex_pb.CortexStepMetadata", map[protowire.Number]FieldSpec{
			1:  msg("created_at", timestamp),
			3:  f("source", Varint),
			4:  msg("tool_call", toolCall),
			6:  msg("viewable_at", timestamp),
			7:  msg("finished_generating_at", timestamp),
			8:  msg("completed_at", timestamp),
			9:  msg("model_usage", usageStats),
			11: f("generator_model", Varint),
			12: f("execution_id", String),
			16: msgs("tool_call_choices", toolCall),
			21: f("step_generation_version", Varint),
			29: msg("modified_tool_call", toolCall),
			32: msg("started_at", timestamp),
			35: f("model_api_content_id", String),
		}),
		spec("exa.cortex_pb.CortexStepUserInput", map[protowire.Number]FieldSpec{
			1:  f("query", String),
			2:  f("user_response", String),
			3:  msgs("items", "exa.codeium_common_pb.TextOrScopeItem"),
			12: anyMsg("user_config"),
			13: anyMsg("last_user_config"),
			16: rep("tags", String),
			19: f("client_message_id", String),
		}),
		spec("exa.codeium_common_pb.TextOrScopeItem", map[protowire.Number]FieldSpec{
			1: f("text", String),
			2: anyMsg("item"),
		}),
		spec("exa.cortex_pb.CortexStepPlannerResponse", map[protowire.Number]FieldSpec{
			1:  f("response", String),
			3:  f("thinking", String),
			4:  f("signature", Opaque),
			5:  f("thinking_redacted", Varint),
			6:  f("message_id", String),
			7:  msgs("tool_calls", toolCall),
			8:  f("modified_response", String),
			11: msg("thinking_duration", duration),
			12: f("stop_reason", Varint),
			14: f("thinking_signature", Opaque),
			15: f("provider_assigned_message_id", String),
			16: f("raw_thinking", String),
		}),
		// The tool steps' results the reader lifts (PR 5): only the fields it reads.
		spec("exa.cortex_pb.CortexStepGeneric", map[protowire.Number]FieldSpec{
			1: msgs("args", "exa.cortex_pb.CortexStepGeneric.ArgsEntry"),
			2: msg("result", "exa.cortex_pb.GenericStepResult"),
		}),
		spec("exa.cortex_pb.CortexStepGeneric.ArgsEntry", map[protowire.Number]FieldSpec{
			1: f("key", String),
			2: f("value", String),
		}),
		spec("exa.cortex_pb.GenericStepResult", map[protowire.Number]FieldSpec{
			1: f("result", String),
			6: anyMsg("payload"),
			7: f("full_output_uri", String),
		}),
		spec("exa.cortex_pb.CortexStepRunCommand", map[protowire.Number]FieldSpec{
			1:  f("command", String),
			2:  f("cwd", String),
			4:  f("stdout", String),
			5:  f("stderr", String),
			6:  f("exit_code", Varint),
			21: msg("combined_output", "exa.cortex_pb.RunCommandOutput"),
			23: f("command_line", String),
		}),
		spec("exa.cortex_pb.RunCommandOutput", map[protowire.Number]FieldSpec{
			1: f("full", String),
			2: f("truncated", String),
		}),
		spec("exa.cortex_pb.CortexStepViewFile", map[protowire.Number]FieldSpec{
			1: f("absolute_path_uri", String),
			4: f("content", String),
		}),
		spec("exa.cortex_pb.CortexStepMcpTool", map[protowire.Number]FieldSpec{
			1: f("server_name", String),
			2: msg("tool_call", toolCall),
			3: f("result_string", String),
		}),
		spec("exa.cortex_pb.CortexStepFileChange", map[protowire.Number]FieldSpec{
			1: f("absolute_path_uri", String),
			5: f("instruction", String),
		}),
		spec("exa.cortex_pb.CortexStepCodeAction", map[protowire.Number]FieldSpec{
			8:  f("code_instruction", String),
			26: f("description", String),
		}),
		spec("exa.cortex_pb.CortexStepWriteToFile", map[protowire.Number]FieldSpec{
			1: f("target_file_uri", String),
		}),
		spec("exa.cortex_pb.CortexStepInvokeSubagent", map[protowire.Number]FieldSpec{
			1:  f("subagent_name", String),
			2:  f("prompt", String),
			5:  f("conversation_id", String),
			10: msgs("results", "exa.cortex_pb.SubagentResult"),
		}),
		spec("exa.cortex_pb.SubagentResult", map[protowire.Number]FieldSpec{
			1: f("conversation_id", String),
			2: f("log_absolute_uri", String),
		}),
		spec("exa.cortex_pb.CortexErrorDetails", map[protowire.Number]FieldSpec{
			1: f("user_error_message", String),
			2: f("short_error", String),
			3: f("full_error", String),
		}),
		spec(toolCall, map[protowire.Number]FieldSpec{
			1: f("id", String),
			2: f("name", String),
			3: f("arguments_json", JSON),
			4: f("invalid_json_str", String),
			5: f("invalid_json_err", String),
			6: f("thought_signature", Opaque),
			7: f("thinking_signature", Opaque),
			8: f("original_arguments_json", JSON),
			9: f("original_name", String),
		}),
		spec(usageStats, map[protowire.Number]FieldSpec{
			1:  f("model", Varint),
			2:  f("input_tokens", Varint),
			3:  f("output_tokens", Varint),
			4:  f("cache_write_tokens", Varint),
			5:  f("cache_read_tokens", Varint),
			6:  f("api_provider", Varint),
			7:  f("message_id", String),
			8:  msgs("response_header", stringMap),
			9:  f("thinking_output_tokens", Varint),
			10: f("response_output_tokens", Varint),
			11: f("response_id", String),
			12: f("provider_assigned_message_id", String),
			13: f("service_tier", String),
		}),
		spec(TrajectoryMessage, map[protowire.Number]FieldSpec{
			1:  msgs("workspaces", "exa.cortex_pb.CortexWorkspaceMetadata"),
			2:  msg("created_at", timestamp),
			3:  f("initialization_state_id", String),
			5:  f("parent_conversation_id", String),
			6:  f("root_conversation_id", String),
			7:  rep("workspace_uris", String),
			8:  msg("subagent_spec", "exa.cortex_pb.SubagentSpec"),
			15: rep("mendel_experiment_ids", Varint),
			17: f("nesting_depth", Varint),
			18: f("project_id", String),
			19: f("environment_id", String),
			20: rep("tags", String),
			25: f("interaction_mode", Varint),
		}),
		spec("exa.cortex_pb.CortexWorkspaceMetadata", map[protowire.Number]FieldSpec{
			1: f("workspace_folder_absolute_uri", String),
			2: f("git_root_absolute_uri", String),
			3: anyMsg("repository"),
			4: f("branch_name", String),
		}),
		spec("exa.cortex_pb.SubagentSpec", map[protowire.Number]FieldSpec{
			1:  f("type_name", String),
			2:  f("role", String),
			3:  f("initial_prompt", String),
			4:  f("inherit", Varint),
			5:  f("branch", String),
			6:  f("workspace_uri", String),
			9:  f("run_as_task", Varint),
			10: f("share", String),
			11: f("fork", Varint),
			12: f("model_option", String),
		}),
		spec(GeneratorMessage, map[protowire.Number]FieldSpec{
			1: msg("chat_model", "exa.cortex_pb.ChatModelMetadata"),
			2: rep("step_indices", Varint),
			3: anyMsg("planner_config"),
			4: f("execution_id", String),
			5: f("error", String),
			9: f("prompt_debug_str", String),
		}),
		spec("exa.cortex_pb.ChatModelMetadata", map[protowire.Number]FieldSpec{
			1:  f("system_prompt", String),
			2:  {Name: "message_prompts", Kind: Msg, Repeated: true},
			3:  f("model", Varint),
			4:  msg("usage", usageStats),
			5:  f("model_cost", Fixed32),
			9:  msg("chat_start_metadata", "exa.cortex_pb.ChatStartMetadata"),
			19: f("response_model", String),
			20: msgs("custom_metadata", stringMap),
			21: f("model_display_name", String),
			22: f("response_model_full", String),
		}),
		spec("exa.cortex_pb.ChatStartMetadata", map[protowire.Number]FieldSpec{
			1:  f("start_step_index", Varint),
			2:  f("checkpoint_index", Varint),
			4:  msg("created_at", timestamp),
			10: msg("context_window_metadata", "exa.cortex_pb.ContextWindowMetadata"),
		}),
		spec("exa.cortex_pb.ContextWindowMetadata", map[protowire.Number]FieldSpec{
			1: f("estimated_tokens_used", Varint),
			2: f("truncation_reason", Varint),
			3: anyMsg("token_breakdown"),
			4: f("max_context_tokens", Varint),
		}),
		spec(timestamp, map[protowire.Number]FieldSpec{1: f("seconds", Varint), 2: f("nanos", Varint)}),
		spec(duration, map[protowire.Number]FieldSpec{1: f("seconds", Varint), 2: f("nanos", Varint)}),
		spec(stringMap, map[protowire.Number]FieldSpec{1: f("key", String), 2: f("value", String)}),
	} {
		schema[m.Name] = m
	}
}

// Schema is the message the partial schema knows by name (nil when it knows none).
func Schema(name string) *MessageSpec { return schema[name] }

// Messages are the names of every message the partial schema knows.
func Messages() []string {
	out := make([]string, 0, len(schema))
	for n := range schema {
		out = append(out, n)
	}
	return out
}

// field is the spec of a field of ms (ok=false when ms or the field is unknown).
func (ms *MessageSpec) field(num protowire.Number) (FieldSpec, bool) {
	if ms == nil {
		return FieldSpec{}, false
	}
	fs, ok := ms.Fields[num]
	return fs, ok
}

// name is a field's name for errors: its name, or its number when unknown.
func (ms *MessageSpec) name(num protowire.Number) string {
	if fs, ok := ms.field(num); ok {
		return fs.Name
	}
	return "#" + strconv.Itoa(int(num))
}

// wireOK reports whether a field the schema knows came with a wire type it may have: its
// kind's, or a packed list's for a repeated integer.
func (fs FieldSpec) wireOK(t protowire.Type) bool {
	return t == fs.Kind.wire() || fs.Repeated && t == protowire.BytesType && (fs.Kind == Varint || fs.Kind == Fixed32)
}

// Check checks that every field the schema knows, at any depth, has the wire type the
// schema knows it by and that every message it knows parses: a field that changed type
// is a format hopsesh does not read (ErrFormat, naming the field).
func Check(b []byte, name string) error {
	return check(b, schema[name], name)
}

func check(b []byte, ms *MessageSpec, path string) error {
	m, err := Decode(b)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for _, fd := range m {
		fs, ok := ms.field(fd.Num)
		if !ok {
			continue
		}
		at := path + "." + fs.Name
		if !fs.wireOK(fd.Type) {
			return fmt.Errorf("%w: %s is wire type %d, not %d", ErrFormat, at, fd.Type, fs.Kind.wire())
		}
		if fs.Kind != Msg {
			continue
		}
		if fs.Of != "" {
			if err := check(fd.Bytes(), schema[fs.Of], at); err != nil {
				return err
			}
		} else if _, err := Decode(fd.Bytes()); err != nil {
			return fmt.Errorf("%s: %w", at, err)
		}
	}
	return nil
}
