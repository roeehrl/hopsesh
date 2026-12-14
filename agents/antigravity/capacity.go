package antigravity

import (
	"context"
	"strings"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// windows are the context windows of the models Antigravity offers, by name prefix: a
// fallback, since each model call records the window Antigravity used.
var windows = []struct {
	prefix string
	tokens int
}{
	{"gemini-", 1_048_576},
	{"claude-", 200_000},
	{"gpt-oss", 131_072},
}

// ContextCapacity takes a conversation's usage and window from its newest model call:
// the tokens Antigravity estimated it held and the window it gave the model, else the
// model's window from the table and the call's tokens. A new conversation, or one whose
// calls do not read, gets the fallback window (its usage unknown).
func (m *Module) ContextCapacity(ctx context.Context, h agent.Host, in agent.Install, s *agent.Summary) (ir.Capacity, error) {
	fallback := ir.Capacity{Window: ir.FallbackWindow, Source: "conservative fallback; Antigravity's model window unknown", Unknown: s != nil}
	if s == nil {
		return fallback, nil
	}
	g, ok := newestGeneration(ctx, h, in, s.Key.Session)
	if !ok {
		return fallback, nil
	}
	c := ir.Capacity{Model: g.Model, Window: g.ContextWindow, Existing: g.ContextUsed, Source: "Antigravity's count for its newest model call"}
	if c.Window <= 0 {
		c.Window, c.Source = windowOf(g.Model), "the model's window"
		if c.Window <= 0 {
			c.Window, c.Source = ir.FallbackWindow, "conservative fallback; the model's window unknown"
		}
	}
	if c.Existing <= 0 {
		c.Existing = int(min(g.Usage.Total(), 1<<31-1))
	} else {
		c.Existing += int(min(g.Usage.Output, 1<<31-1)) // the reply, which the estimate before it lacks
	}
	return c, nil
}

// newestGeneration is a conversation's newest model call (ok=false when there is none, or
// it does not read).
func newestGeneration(ctx context.Context, h agent.Host, in agent.Install, sid agent.SessionID) (pb.Generation, bool) {
	st, err := locate(h, in, sid)
	if err != nil {
		return pb.Generation{}, false
	}
	db := st.db(h, string(sid))
	if _, err := readConv(ctx, h, db); err != nil {
		return pb.Generation{}, false
	}
	sq, err := sqlOf(h)
	if err != nil {
		return pb.Generation{}, false
	}
	rows, err := sq.Query(ctx, db, `SELECT data FROM gen_metadata ORDER BY idx DESC LIMIT 1`)
	if err != nil {
		return pb.Generation{}, false
	}
	b := blob(first(rows), "data")
	if b == nil {
		return pb.Generation{}, false
	}
	g, err := pb.ReadGeneration(b)
	return g, err == nil
}

func windowOf(model string) int {
	for _, w := range windows {
		if strings.HasPrefix(model, w.prefix) {
			return w.tokens
		}
	}
	return 0
}
