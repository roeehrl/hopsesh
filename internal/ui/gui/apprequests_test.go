package gui

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/internal/agents/all"
)

// While the app runs it answers hopsesh programs that ask for a tab (the MCP server), and
// says so no longer when it shuts down, so they use the terminal app at once.
func TestAppAnswersTerminalRequestsUntilShutdown(t *testing.T) {
	home(t)
	a := NewApp(all.Registry())
	core := a.snapshot()
	alive := filepath.Join(core.StateDir, "app-terminal", "alive")
	wait := func(want bool) bool {
		for i := 0; i < 80; i++ {
			if _, err := os.Stat(alive); (err == nil) == want {
				return true
			}
			time.Sleep(50 * time.Millisecond)
		}
		return false
	}
	if core.AskAppTerminal(context.Background(), "terminal-cli", "0123456789abcdef") {
		t.Fatal("an app that serves no requests answered one")
	}
	a.ServeTerminalRequests()
	if !wait(true) {
		t.Fatal("the app never said it serves requests")
	}
	// A request is answered either way well inside the caller's wait: a tab opened, or
	// (no hopsesh command to run in it here) refused. It is never left hanging.
	id, err := core.SaveCommand([]string{"hosts", "auth", "nosuch", "password"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	opened := core.AskAppTerminal(context.Background(), "terminal-cli", id)
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("the app took %v to answer (opened=%v)", took, opened)
	}
	if left, _ := os.ReadDir(filepath.Join(core.StateDir, "app-terminal", "requests")); len(left) != 0 {
		t.Errorf("a request was left: %v", left)
	}
	if opened && len(a.TerminalTabs()) == 0 {
		t.Error("the app said it opened a tab and has none")
	}
	a.Shutdown()
	if !wait(false) {
		t.Error("the app still says it serves requests after shutting down")
	}
}
