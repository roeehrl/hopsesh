package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/testkit"
)

// Continue a session in Codex, then cleanup --dry-run --json plans to archive the Claude Code
// copy and changes nothing; --yes archives it and names the journal to undo.
func TestCleanupDryRunJSONThenArchive(t *testing.T) {
	home := t.TempDir()
	testkit.Setenv(t, testkit.Env(home))
	if err := testkit.DemoHome(home); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) []byte {
		t.Helper()
		var out bytes.Buffer
		cmd := NewRoot(&out, all.Registry())
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("hopsesh %s: %v\n%s", strings.Join(args, " "), err, out.String())
		}
		return out.Bytes()
	}
	run("pull", demoRef, "--in", "codex", "--yes", "--json")
	type item struct {
		Kind, Key, Path, Action, Relation string
	}
	var dry struct {
		DryRun bool `json:"dryRun"`
		Plan   struct {
			Active struct{ Key, Agent string }
			Items  []item
		} `json:"plan"`
	}
	if err := json.Unmarshal(run("cleanup", demoRef, "--dry-run", "--json"), &dry); err != nil {
		t.Fatal(err)
	}
	if !dry.DryRun || dry.Plan.Active.Agent != "codex" || len(dry.Plan.Items) != 1 || dry.Plan.Items[0].Action != "archive" {
		t.Fatalf("plan: %+v", dry)
	}
	old := dry.Plan.Items[0].Path
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("dry run changed something: %v", err)
	}
	out := run("cleanup", demoRef, "--yes")
	if !strings.Contains(string(out), "Archived") || !strings.Contains(string(out), "Undo: hopsesh undo ") {
		t.Fatalf("output:\n%s", out)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("old copy still there: %v", err)
	}
}
