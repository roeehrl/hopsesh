package fakegrok

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func TestDemoAndValidate(t *testing.T) {
	home := t.TempDir()
	grokDir := filepath.Join(home, ".grok")
	if err := Demo(grokDir, filepath.Join(home, "git", "demo")); err != nil {
		t.Fatal(err)
	}
	for _, sid := range []string{DemoMain, DemoChild} {
		if err := ValidateSession(filepath.Join(grokDir, "agent-host-daemon", "sessions", sid)); err != nil {
			t.Errorf("ValidateSession(%s): %v", sid, err)
		}
	}
	var out bytes.Buffer
	if code := Main(Proc{Args: []string{"--version"}, Stdout: &out}); code != 0 || !strings.HasPrefix(out.String(), Version) {
		t.Fatalf("Main(--version) = %d %q", code, out.String())
	}
}
