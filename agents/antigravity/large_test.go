package antigravity

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// A long conversation's database is mostly what each model call was sent: 230 MiB of the
// 235 of a real one with 5,300 messages, whose move to another agent stopped at a fixed
// 128 MiB. Its history reads without that, and its file carries it; both keep to the
// limits the user sets, and name them.
func TestLargeConversation(t *testing.T) {
	if testing.Short() {
		t.Skip("writes 160 MiB")
	}
	fh, m, in := toolsFixture(t, true)
	h := confined(fh, m, in)
	small := readAll(t, m, h, in, convTools)
	db := cliDir + "/conversations/" + convTools + ".db"
	if err := fh.ExecSQL(db, `WITH RECURSIVE n(i) AS (SELECT 100 UNION ALL SELECT i+1 FROM n WHERE i < 419)
		INSERT INTO executor_metadata (idx, data) SELECT i, zeroblob(512*1024) FROM n`); err != nil {
		t.Fatal(err)
	}
	key := agent.SessionKey{Agent: id, Profile: in.ProfileID(), Session: convTools}
	seg, err := m.Read(context.Background(), h, in, agent.Summary{Key: key}, ir.Cursor{})
	if err != nil || len(seg.Nodes) != len(small.Nodes) {
		t.Fatalf("read %d nodes, want %d: %v", len(seg.Nodes), len(small.Nodes), err)
	}
	// What the history does not need does not count against the memory for reading it.
	tight := ir.WithLimits(context.Background(), ir.Limits{ReadBytes: 1 << 20, NativeFileBytes: 64 << 20})
	if _, err := m.Read(tight, h, in, agent.Summary{Key: key}, ir.Cursor{}); err != nil {
		t.Fatalf("within 1 MiB: %v", err)
	}
	st, err := locate(h, in, convTools)
	if err != nil {
		t.Fatal(err)
	}
	b, err := exportConv(context.Background(), h, st, convHeader{ID: convTools})
	if err != nil || len(b) < 160<<20 {
		t.Fatalf("the file holds %d MiB: %v", len(b)>>20, err)
	}
	_, err = exportConv(tight, h, st, convHeader{ID: convTools})
	if !errors.Is(err, agent.ErrTooLarge) || !errors.Is(err, ir.ErrLimit) || !strings.Contains(err.Error(), "history.native_file_mb") {
		t.Fatalf("over the limit: %v", err)
	}
}
