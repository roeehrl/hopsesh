package e2e

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/testkit/fakecloud"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// With Codex 0.179 (no `codex cloud` since 0.175) a hand-off still works: the plan warns
// that the thread can't be listed or brought back, `codex exec --cloud --env --json` starts
// a Cloud thread with the briefing and the pushed branch named in its prompt, and the thread
// is listed from hopsesh's record in an unknown state. Bringing it back is refused with what
// Codex removed and what to do instead.
func TestHandoffToCodexCloudThreads(t *testing.T) {
	w := newCodexWorld(t)
	t.Setenv("FAKE_CODEX_VERSION", "0.179.0")
	w.dirty()
	ctx := context.Background()
	a := w.app()
	opt := a.HandoffDefaults("codex-cloud")
	opt.Env = "env_api"
	inv, p := planCodex(t, a, opt)
	defer inv.Close()
	hp := p.Handoff
	if len(p.Blockers) > 0 || strings.Join(hp.Steps, ",") != "snapshot,push,start,lineage" || hp.CanStartingDiff {
		t.Fatalf("plan: %v %+v", p.Blockers, hp)
	}
	if warn := strings.Join(p.Warnings, "\n"); !strings.Contains(warn, "Codex 0.175 removed `codex cloud list`, `status`, `diff` and `apply`") {
		t.Fatalf("warnings: %v", p.Warnings)
	}
	res, err := a.Apply(ctx, p, move.Input{}, nil)
	if err != nil {
		t.Fatalf("apply: %v %+v", err, res.Handoff)
	}
	hr := res.Handoff
	if len(hr.Session) != 36 || hr.URL != "https://chatgpt.com/codex" || !hr.Pushed || hr.Env != "env_api" {
		t.Fatalf("result: %+v", hr)
	}
	log, _ := os.ReadFile(os.Getenv("FAKE_AGENT_LOG"))
	if !strings.Contains(string(log), "codex exec --cloud --env env_api --json [hopsesh] This task continues a Claude Code session") ||
		!strings.Contains(string(log), "git fetch origin "+hp.Branch+" && git checkout "+hp.Branch) || strings.Contains(string(log), "codex cloud exec") {
		t.Fatalf("the driver ran as: %s", log)
	}
	s, err := fakecloud.Open(w.store).Get(hr.Session)
	if err != nil || s.Env != "env_api" || !strings.HasPrefix(s.Messages[0].Text, "[hopsesh] ") {
		t.Fatalf("the thread: %+v %v", s, err)
	}

	// Listed from the record: codex has no list command.
	inv2 := a.Scan(ctx, app.ScanOptions{})
	defer inv2.Close()
	e := cloudEntryFor(t, inv2, "codex-cloud", hr.Session)
	if e.Original != "here:"+p.Key.String() || e.Cloud.Branch != hp.Branch {
		t.Fatalf("listed: %+v %+v", e, e.Cloud)
	}
	if e.Cloud.State != agent.CloudUnknown && e.Cloud.State != agent.CloudRunning {
		t.Fatalf("state: %v", e.Cloud.State)
	}
	fp, _, err := a.Plan(ctx, inv2, e, "", move.Options{})
	why := "Codex 0.175 removed `codex cloud status`, `codex cloud diff` and `codex apply`"
	if err == nil && !hasBlockerContaining(fp, why) {
		t.Fatalf("bring-back: %+v", fp.Blockers)
	}
	if err != nil && !strings.Contains(err.Error(), why) {
		t.Fatalf("bring-back: %v", err)
	}
}

// hasBlockerContaining reports whether one of a plan's blockers contains s.
func hasBlockerContaining(p *move.Plan, s string) bool {
	for _, b := range p.Blockers {
		if strings.Contains(b, s) {
			return true
		}
	}
	return false
}
