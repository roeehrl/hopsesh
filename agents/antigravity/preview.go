package antigravity

import (
	"context"
	"regexp"
	"strings"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// Preview reads the end of a conversation: its newest prompts and replies (a window of
// steps that grows until it holds n messages), the tools each reply called, and its first
// prompt.
func (m *Module) Preview(ctx context.Context, h agent.Host, in agent.Install, s agent.Summary, n int) (agent.Preview, error) {
	st, err := locate(h, in, s.Key.Session)
	if err != nil {
		return agent.Preview{}, err
	}
	db := st.db(h, string(s.Key.Session))
	if _, err := readConv(ctx, h, db); err != nil {
		return agent.Preview{}, err // checks the format, as every read does
	}
	sq, err := sqlOf(h)
	if err != nil {
		return agent.Preview{}, err
	}
	window := max(4*n, 32)
	for {
		res, err := sq.Batch(ctx, db, []agent.Statement{
			{Query: `SELECT idx, step_payload FROM steps WHERE step_type IN (14, 15) ORDER BY idx DESC LIMIT ?`, Args: []any{window + 1}},
			{Query: `SELECT step_payload FROM steps WHERE step_type = 14 ORDER BY idx LIMIT 1`},
		})
		if err != nil {
			return agent.Preview{}, err
		}
		rows := res[0].Rows
		earlier := len(rows) > window
		if earlier {
			rows = rows[:window]
		}
		var steps []pb.Step
		for i := len(rows) - 1; i >= 0; i-- {
			step, err := pb.ReadStep(blob(rows[i], "step_payload"))
			if err != nil {
				return agent.Preview{}, &agent.FormatError{Path: db, Err: err}
			}
			steps = append(steps, step)
		}
		p := agent.BuildPreview(previewItems(steps), n, earlier)
		if p.Messages() >= n || !earlier || window >= 1<<14 {
			if b := blob(first(res[1]), "step_payload"); b != nil {
				if step, err := pb.ReadStep(b); err == nil {
					if t := agent.PreviewText(promptText(step.UserText)); t != "" {
						p.First = &agent.PreviewItem{Role: agent.PreviewUser, Text: t, Time: step.CreatedAt}
					}
				}
			}
			return p, nil
		}
		window *= 4
	}
}

func previewItems(steps []pb.Step) []agent.PreviewItem {
	var out []agent.PreviewItem
	for _, s := range steps {
		switch s.Type {
		case pb.StepUserInput:
			out = append(out, agent.PreviewItem{Role: agent.PreviewUser, Text: promptText(s.UserText), Time: s.CreatedAt})
		case pb.StepPlannerResponse:
			if s.Response != "" {
				out = append(out, agent.PreviewItem{Role: agent.PreviewAgent, Text: s.Response, Time: s.CreatedAt})
			}
			for _, c := range s.ToolCalls {
				out = append(out, agent.PreviewItem{Role: agent.PreviewTools, Time: s.CreatedAt, Tools: map[ir.ToolKind]int{toolKind(c.Name): 1}})
			}
		}
	}
	return out
}

// userRequestRE is the wrapper Antigravity puts around a prompt in what it sends the
// model, with its notes after it; the prompt as typed has none, but either is read.
var userRequestRE = regexp.MustCompile(`(?s)^\s*<USER_REQUEST>\s*(.*?)\s*</USER_REQUEST>`)

// promptText is a prompt as the person typed it.
func promptText(s string) string {
	if m := userRequestRE.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return s
}

// toolKind is what one of Antigravity's tools does.
func toolKind(name string) ir.ToolKind {
	switch name {
	case "read_file", "view_file", "list_dir", "list_directory", "view_file_outline", "view_code_item", "read_terminal":
		return ir.ToolRead
	case "edit_file", "write_file", "write_to_file", "replace_file_content", "multi_replace_file_content":
		return ir.ToolEdit
	case "delete_file":
		return ir.ToolDelete
	case "run_command", "send_command_input", "command_status":
		return ir.ToolExecute
	case "grep_search", "find_by_name", "codebase_search", "search_files":
		return ir.ToolSearch
	case "search_web", "read_url_content", "read_url", "browser_subagent":
		return ir.ToolFetch
	case "manage_task", "update_steps", "task_boundary", "schedule":
		return ir.ToolPlan
	case "invoke_subagent", "define_subagent", "manage_subagents", "send_message":
		return ir.ToolSubagent
	}
	if strings.HasPrefix(name, "swarm_") {
		return ir.ToolSubagent
	}
	return ir.ToolOther
}
