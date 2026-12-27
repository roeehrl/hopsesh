package agent

import (
	"context"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/ir"
)

// ContextSizer measures the destination's active context using its native semantics.
// A nil session resolves capacity for a new conversation on this host/account.
type ContextSizer interface {
	ContextCapacity(context.Context, Host, Install, *Summary) (ir.Capacity, error)
}

func CapacityFor(ctx context.Context, m Module, h Host, in Install, s *Summary) (ir.Capacity, error) {
	if c, ok := m.(ContextSizer); ok {
		return c.ContextCapacity(ctx, h, in, s)
	}
	return ir.Capacity{Source: "unknown adapter; conservative fallback", Unknown: s != nil}, nil
}

// CheckWrite checks that what a write adds fits: against the capacity the core measured
// for it before the operation wrote anything (req.Capacity), else against one measured now
// (s is the session appended to, nil for a new one).
func CheckWrite(ctx context.Context, m ContextSizer, h Host, in Install, s *Summary, req ir.WriteRequest) error {
	if req.Capacity != nil {
		return req.Capacity.Check(req.Items)
	}
	c, err := m.ContextCapacity(ctx, h, in, s)
	if err != nil {
		return err
	}
	return c.Check(req.Items)
}

// ArchivedSessions are the sessions of an agent's root that hopsesh wrote from another
// conversation: those with a portable archive. Until the agent answers in one, it says
// nothing about the model the agent uses.
func ArchivedSessions(h Host, root string) map[SessionID]bool {
	out := map[SessionID]bool{}
	entries, err := h.FS().ReadDir(h.Path().Join(root, "hopsesh", "archives"))
	if err != nil {
		return out
	}
	for _, e := range entries {
		if id, ok := strings.CutSuffix(e.Name(), ".jsonl"); ok && !e.IsDir() {
			out[SessionID(id)] = true
		}
	}
	return out
}
