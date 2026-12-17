package pb

// EnumSpec is an enum whose values hopsesh relies on, by Antigravity's own names, so the
// drift check (internal/devtools/agydrift) can compare them with each release.
type EnumSpec struct {
	Name   string
	Values map[string]int32
	// ByName: hopsesh reads these values by name (as text, in the summaries cache), not
	// by number, so a renamed value breaks it.
	ByName bool
}

// Enums are the enum values hopsesh reads or writes: the step types the module tells
// apart (the constants in schema.go), the step statuses and sources and the trajectory
// sources it writes or reads, and the run statuses of the summaries cache.
func Enums() []EnumSpec {
	return []EnumSpec{
		{Name: "exa.cortex_pb.CortexStepType", Values: map[string]int32{
			"CORTEX_STEP_TYPE_FINISH":               StepFinish,
			"CORTEX_STEP_TYPE_CODE_ACTION":          StepCodeAction,
			"CORTEX_STEP_TYPE_VIEW_FILE":            StepViewFile,
			"CORTEX_STEP_TYPE_USER_INPUT":           StepUserInput,
			"CORTEX_STEP_TYPE_PLANNER_RESPONSE":     StepPlannerResponse,
			"CORTEX_STEP_TYPE_RUN_COMMAND":          StepRunCommand,
			"CORTEX_STEP_TYPE_CHECKPOINT":           StepCheckpoint,
			"CORTEX_STEP_TYPE_MCP_TOOL":             StepMCPTool,
			"CORTEX_STEP_TYPE_BRAIN_UPDATE":         StepBrainUpdate,
			"CORTEX_STEP_TYPE_FILE_CHANGE":          StepFileChange,
			"CORTEX_STEP_TYPE_CONVERSATION_HISTORY": StepConversationHistory,
			"CORTEX_STEP_TYPE_SYSTEM_MESSAGE":       StepSystemMessage,
			"CORTEX_STEP_TYPE_INVOKE_SUBAGENT":      StepInvokeSubagent,
			"CORTEX_STEP_TYPE_GENERIC":              StepGeneric,
			"CORTEX_STEP_TYPE_DIRECTORY_RULES":      StepDirectoryRules,
			"CORTEX_STEP_TYPE_CONFIG":               StepConfig,
		}},
		{Name: "exa.cortex_pb.CortexStepStatus", Values: map[string]int32{
			"CORTEX_STEP_STATUS_DONE":  StatusDone,
			"CORTEX_STEP_STATUS_ERROR": StatusError,
		}},
		{Name: "exa.cortex_pb.CortexStepSource", Values: map[string]int32{
			"CORTEX_STEP_SOURCE_MODEL":         SourceModel,
			"CORTEX_STEP_SOURCE_USER_EXPLICIT": SourceUser,
		}},
		{Name: "exa.cortex_pb.CortexTrajectoryType", Values: map[string]int32{
			"CORTEX_TRAJECTORY_TYPE_CASCADE": TrajectoryCascade,
		}},
		{Name: "exa.cortex_pb.CortexTrajectorySource", Values: map[string]int32{
			"CORTEX_TRAJECTORY_SOURCE_CASCADE_CLIENT": TrajectoryCascadeClient,
			"CORTEX_TRAJECTORY_SOURCE_SUBAGENT":       TrajectorySubagent,
			"CORTEX_TRAJECTORY_SOURCE_CLI":            TrajectoryCLI,
			"CORTEX_TRAJECTORY_SOURCE_JETBOX":         TrajectoryApp,
		}},
		{Name: "exa.cortex_pb.CascadeRunStatus", ByName: true, Values: map[string]int32{
			"CASCADE_RUN_STATUS_IDLE":      1,
			"CASCADE_RUN_STATUS_RUNNING":   2,
			"CASCADE_RUN_STATUS_CANCELING": 3,
			"CASCADE_RUN_STATUS_BUSY":      4,
		}},
	}
}

// Step statuses (CortexStepStatus) and sources (CortexStepSource), and a conversation's
// trajectory_meta type (CortexTrajectoryType) and source (CortexTrajectorySource: agy's
// CLI, the app, which agy calls Jetbox, or a subagent), as hopsesh reads and writes them.
const (
	StatusDone  = 3
	StatusError = 7
	SourceModel = 2
	SourceUser  = 4 // CORTEX_STEP_SOURCE_USER_EXPLICIT: the person typed it

	TrajectoryCascade       = 4
	TrajectoryCascadeClient = 1
	TrajectorySubagent      = 16
	TrajectoryCLI           = 17
	TrajectoryApp           = 18
)
