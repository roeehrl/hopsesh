package pb

import (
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
	if pr, ok := m.Last(20); ok {
		p, _ := Decode(pr.Bytes())
		s.Response = stringOf(p, 8)
		if s.Response == "" {
			s.Response = stringOf(p, 1)
		}
		s.Thinking = stringOf(p, 3)
		for _, tc := range p.All(7) {
			c, _ := Decode(tc.Bytes())
			s.ToolCalls = append(s.ToolCalls, ToolCall{ID: stringOf(c, 1), Name: stringOf(c, 2), Arguments: stringOf(c, 3)})
		}
	}
	return s, nil
}

// Trajectory is what hopsesh reads of a conversation's metadata (CortexTrajectoryMetadata,
// its trajectory_metadata_blob row "main").
type Trajectory struct {
	// Workspaces are the workspace folders' file:// URIs, in order: the workspaces'
	// workspace_folder_absolute_uri, then workspace_uris not among them.
	Workspaces []string
	Branch     string // the first workspace's git branch
	CreatedAt  time.Time
	ParentID   string // parent_conversation_id: set for a subagent's conversation
	RootID     string
	ProjectID  string
	Nesting    int // nesting_depth
}

// ReadTrajectory reads a conversation's metadata after checking its format.
func ReadTrajectory(b []byte) (Trajectory, error) {
	if err := Check(b, TrajectoryMessage); err != nil {
		return Trajectory{}, err
	}
	m, _ := Decode(b)
	t := Trajectory{CreatedAt: timeOf(sub(m, 2)), ParentID: stringOf(m, 5), RootID: stringOf(m, 6),
		ProjectID: stringOf(m, 18), Nesting: int(int32(uintOf(m, 17)))}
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
