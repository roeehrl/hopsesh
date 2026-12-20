package codex

import (
	"errors"
	"testing"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// The version gate: 0.175.0 and later have no `codex cloud`; an unknown version and a
// pre-release of 0.175.0 take the old commands (their refusal is read as removal).
func TestThreadsCLI(t *testing.T) {
	for v, want := range map[string]bool{"0.153.2": false, "0.174.9": false, "0.175.0": true, "0.179.0": true, "codex-cli 0.179.0": true,
		"1.0.0": true, "0.175.0-alpha.3": false, "": false, "unknown": false} {
		if got := threadsCLI(agent.Install{Version: v}); got != want {
			t.Errorf("%q: %v", v, got)
		}
	}
}

// exec's JSONL: the thread's id from thread.started, admission at turn.started (once), a
// failure's message; anything else is skipped.
func TestThreadEvents(t *testing.T) {
	var e threadEvents
	for _, l := range []string{"warning: not JSON", `{"type":"turn.started"}`, `{"type":"thread.started","thread_id":"../x"}`} {
		if e.read([]byte(l)) {
			t.Errorf("admitted at %s", l)
		}
	}
	if e.thread != "" || e.admitted {
		t.Fatalf("%+v", e)
	}
	if e.read([]byte(`{"type":"thread.started","thread_id":"0199a6f0-1c2d-7e3f-8a4b-5c6d7e8f9a0b"}`)) || e.thread == "" {
		t.Fatalf("%+v", e)
	}
	if !e.read([]byte(` {"type":"turn.started"} `)) || e.read([]byte(`{"type":"turn.started"}`)) {
		t.Error("admission is reported once")
	}
	var f threadEvents
	f.read([]byte(`{"type":"turn.failed","error":{"message":"Codex Cloud is not available on your plan"}}`))
	f.read([]byte(`{"type":"error","message":"later"}`))
	if f.failed != "Codex Cloud is not available on your plan" || !errors.Is(refused(f.failed), agent.ErrNotEligible) {
		t.Errorf("%+v", f)
	}
}

// codex's refusal of a removed subcommand is a removal, not a confusing failure.
func TestRefusedUnrecognized(t *testing.T) {
	err := refused("error: unrecognized subcommand 'cloud'\n\nUsage: codex [OPTIONS] [PROMPT]")
	if !errors.Is(err, agent.ErrUnsupported) || trimSentinel(err) == err.Error() {
		t.Errorf("%v", err)
	}
}
