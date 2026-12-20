package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// A keep-both move after an earlier move left its source receipt pending (the old check
// called the new branch "another branch"). lineage retry writes it, and --json says so.
func TestLineageRetryJSONResolvesKeepBothReceipt(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOPSESH_CONFIG_DIR", filepath.Join(home, "config"))
	state := filepath.Join(home, "state")
	t.Setenv("HOPSESH_STATE_DIR", state)

	native := filepath.Join(home, "source.jsonl")
	os.WriteFile(native, []byte("native"), 0o600)
	key := agent.SessionKey{Agent: "antigravity", Session: "source"}
	current := lineage.New("retry-json")
	current.Upsert(lineage.Replica{Endpoint: "here", Location: app.LocalName(), Key: agent.SessionKey{Agent: "claude", Session: "first"}})
	current.Branch = current.Fork("earlier", nil)
	current.Upsert(lineage.Replica{Endpoint: "here", Location: app.LocalName(), Key: key, Line: current.Branch})
	receipt := current.Clone()
	receipt.Branch = receipt.Fork("keep-both/rewritten", nil)
	receipt.Upsert(lineage.Replica{Endpoint: "here", Location: app.LocalName(), Key: key, Line: receipt.Branch})
	os.WriteFile(lineage.PathFor(native), current.Encode(), 0o600)

	j, err := journal.New(state, journal.KindContinue, "keep both")
	if err != nil {
		t.Fatal(err)
	}
	j.Receipts = append(j.Receipts, journal.Receipt{Machine: app.LocalName(), Path: lineage.PathFor(native), Body: receipt.Encode()})
	if err := j.Save(); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	cmd := NewRoot(&out, all.Registry())
	cmd.SetArgs([]string{"lineage", "retry", j.ID, "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("lineage retry: %v\n%s", err, out.String())
	}
	var got struct {
		Journal string `json:"journal"`
		OK      bool   `json:"ok"`
		Applied int    `json:"applied"`
		Pending int    `json:"pending"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, out.String())
	}
	if !got.OK || got.Journal != j.ID || got.Applied != 1 || got.Pending != 0 {
		t.Fatalf("unexpected result %+v", got)
	}
	if m, _ := lineage.Read(host.LocalFS(), native); m == nil || m.Branch != receipt.Branch {
		t.Fatal("source not moved on")
	}
}
