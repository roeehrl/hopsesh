//go:build !windows

package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// A repeated probe starts a program for its version only when its file changed; an
// ordinary probe always asks.
func TestProbeLocalAgainAsksUnchangedProgramsOnce(t *testing.T) {
	dir := t.TempDir()
	asked := filepath.Join(dir, "asked")
	tool := filepath.Join(dir, "hopsesh-probe-tool")
	write := func(version string) {
		t.Helper()
		if err := os.WriteFile(tool, []byte("#!/bin/sh\necho x >> '"+asked+"'\necho '"+version+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", dir)
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	specs := []agent.Spec{{ID: "tool", Binaries: []agent.Binary{{Name: "hopsesh-probe-tool", VersionArgs: []string{"--version"}}}}}
	check := func(what string, f Facts, version string, times int) {
		t.Helper()
		b, _ := os.ReadFile(asked)
		if got := f.Binaries["hopsesh-probe-tool"].Version; got != version || strings.Count(string(b), "x") != times {
			t.Fatalf("%s: version %q after %d starts, want %q after %d", what, got, strings.Count(string(b), "x"), version, times)
		}
	}
	write("1.0")
	check("first", ProbeLocalAgain(t.Context(), specs), "1.0", 1)
	check("again", ProbeLocalAgain(t.Context(), specs), "1.0", 1)
	check("ordinary", ProbeLocal(t.Context(), specs), "1.0", 2)
	write("1.0.1 (updated)")
	check("updated", ProbeLocalAgain(t.Context(), specs), "1.0.1 (updated)", 3)
}
