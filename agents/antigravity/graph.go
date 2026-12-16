package antigravity

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

type subagentSidecarJSON struct {
	ConversationID     string `json:"conversationId"`
	SubagentDescriptor struct {
		TypeName string `json:"typeName"`
		Role     string `json:"role"`
	} `json:"subagentDescriptor"`
	State          string   `json:"state"`
	SpawnStepIndex int      `json:"spawnStepIndex"`
	WorkspaceUris  []string `json:"workspaceUris,omitempty"`
}

// GraphProfile describes Antigravity's native subagent capabilities.
func (*Module) GraphProfile(agent.Install) ir.GraphProfile {
	return ir.GraphProfile{
		NativeSubagents:   true,
		WakeableSubagents: true,
		NativeForks:       false,
		PerChildAppend:    false,
		ParentFirst:       false,
		MaxDepth:          4,
	}
}

// WriteChild writes a child subagent or fork conversation into agy's store.
func (m *Module) WriteChild(ctx context.Context, h agent.Host, in agent.Install, req ir.WriteRequest) (ir.WriteResult, error) {
	if req.Edge != ir.EdgeFork && req.ParentID != "" && !uuidRE(req.ParentID) {
		return ir.WriteResult{}, fmt.Errorf("antigravity parent id %q is not a UUID", req.ParentID)
	}
	if req.RootID != "" && !uuidRE(req.RootID) {
		return ir.WriteResult{}, fmt.Errorf("antigravity root id %q is not a UUID", req.RootID)
	}
	return m.Write(ctx, h, in, req)
}

// FinalizeGraph writes Antigravity's native .system_generated/subagents/<child>.json
// descriptors for each non-fork child so manage_subagents & send_message can discover and
// wake children, writes shared notes under trees/<rootID>/notes/, and drops any stale
// conversation_summaries.db cache.
func (m *Module) FinalizeGraph(ctx context.Context, h agent.Host, in agent.Install, rootKey agent.SessionKey, children []agent.WrittenChild, notes []ir.SharedArtifact) error {
	sts := stores(h, in)
	if len(sts) == 0 {
		return fmt.Errorf("antigravity: no store root configured")
	}
	st := sts[0]
	for idx, child := range children {
		if child.Edge == ir.EdgeFork {
			continue
		}
		parentID := string(child.ParentID)
		if parentID == "" {
			parentID = string(rootKey.Session)
		}
		desc := subagentSidecarJSON{
			ConversationID: string(child.TargetID),
			State:          "SUBAGENT_STATE_ALIVE",
			SpawnStepIndex: idx + 1,
		}
		desc.SubagentDescriptor.TypeName = firstNonEmptyStr(child.TypeName, "general")
		desc.SubagentDescriptor.Role = firstNonEmptyStr(child.Role, child.Name, child.Title, string(child.TargetID))
		if child.CWD != "" {
			desc.WorkspaceUris = []string{fileURI(h, child.CWD)}
		}
		b, err := json.Marshal(desc)
		if err != nil {
			return err
		}
		sidecar := h.Path().Join(st.Dir, "brain", parentID, ".system_generated", "subagents", string(child.TargetID)+".json")
		if child.Unchanged {
			if _, err := h.FS().Stat(sidecar); err == nil {
				continue
			}
		}
		if err := h.FS().WriteFile(sidecar, b, 0o600); err != nil {
			return fmt.Errorf("writing subagent descriptor %s: %w", sidecar, err)
		}
	}

	root := in.Root(rootGemini)
	for _, note := range notes {
		rel := strings.TrimPrefix(path.Clean(strings.ReplaceAll(note.RelPath, `\`, "/")), "/")
		if rel == "" || rel == "." || strings.HasPrefix(rel, "../") {
			continue
		}
		dst := h.Path().Join(append([]string{root, "hopsesh", string(id), "trees", string(rootKey.Session), "notes"}, strings.Split(rel, "/")...)...)
		if err := h.FS().WriteFile(dst, note.Content, 0o600); err != nil {
			return fmt.Errorf("writing shared note %s: %w", dst, err)
		}
	}

	if sq, ok := agent.HostSQL(h); ok {
		if mk, ok := sq.(agent.SQLMaker); ok {
			_ = mk.RemoveDB(ctx, st.summariesDB(h))
		}
	}
	return nil
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
