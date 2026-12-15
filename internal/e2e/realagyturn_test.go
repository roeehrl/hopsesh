package e2e

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity"
	"github.com/roeehrl/hopsesh/agents/claude"
	"github.com/roeehrl/hopsesh/internal/core/move"
)

// Model turns against the installed agy: what V1, V4 and V5 of docs/antigravity-design.md
// checked by hand, each night. They need HOPSESH_REAL_AGENTS=1 and a Gemini API key in
// GEMINI_API_KEY (the nightly passes the repository secret AGY_GEMINI_API_KEY; with no
// secret they skip and say so). agy then bills the key, not an account: the sandbox's
// gemini folder gets agy's documented settings {"modelProvider": "gemini"}, and agy never
// signs in. Each runs one short turn with -p, in a home and a gemini folder of the test's.

// agyTurns is the installed agy, or a skip saying what is missing.
func agyTurns(t *testing.T) string {
	t.Helper()
	bin := realAgents(t, "agy")
	if runtime.GOOS == "windows" {
		t.Skip("the moves here use the stand-in's POSIX paths")
	}
	if os.Getenv("GEMINI_API_KEY") == "" {
		t.Skip("the model-turn checks (V1, V4, V5) need a Gemini API key and none is configured: " +
			"add the repository secret AGY_GEMINI_API_KEY, which the nightly passes to agy as GEMINI_API_KEY")
	}
	return bin
}

// askAgy resumes a conversation at a location with the real agy (`agy -r <id> -p`), and
// returns what the model answered.
func askAgy(t *testing.T, bin string, l location, id, prompt string) string {
	t.Helper()
	gemini := agyInstall(l).Root("gemini")
	if err := os.MkdirAll(agyStore(l), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyStore(l), "settings.json"), []byte(`{"modelProvider": "gemini"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "--gemini_dir="+gemini, "-r", id, "-p", prompt, "--print-timeout", "4m")
	cmd.Dir = l.repo
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + l.m.Facts.Home, "GEMINI_API_KEY=" + os.Getenv("GEMINI_API_KEY"),
		"TERM=dumb", "NO_COLOR=1", "LANG=C.UTF-8"}
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	if err := cmd.Run(); err != nil {
		t.Fatalf("agy -r %s -p: %v\n%s\n%s", id, err, o.String(), e.String())
	}
	t.Logf("agy -r %s -p %q: %s", id, prompt, strings.TrimSpace(o.String()))
	return o.String()
}

// V1 and V4: a conversation moved to another machine and folder resumes in the real agy,
// and the model works in the new folder.
func TestRealAgyResumesMoved(t *testing.T) {
	bin := agyTurns(t)
	box, here := agyWorld(t)
	m := antigravity.New()
	ctx := context.Background()
	in := agyInput(t, m, box, here, agyConv)
	p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Blockers) > 0 {
		t.Fatalf("blockers: %v", p.Blockers)
	}
	if _, err := move.Apply(ctx, p, in, move.Env{StateDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	out := askAgy(t, bin, here, agyConv, "Without running any tool: what is the full path of the folder you are working in? Answer with the path only.")
	if !strings.Contains(out, here.repo) || strings.Contains(out, box.repo) {
		t.Fatalf("the model does not answer the new folder %s: %s", here.repo, out)
	}
}

// V5: a conversation hopsesh writes (a Claude Code session continued in Antigravity)
// resumes in the real agy, and the model knows its history.
func TestRealAgyResumesWritten(t *testing.T) {
	bin := agyTurns(t)
	root := t.TempDir()
	box, here := newLocation(t, "box", root), newLocation(t, "here", root)
	seed(t, box)
	src := list(t, box)[sid]
	in := move.Input{Source: move.Side{Machine: box.m, Module: claude.New(), Install: box.in}, Session: src,
		Target: move.Side{Machine: here.m, Module: antigravity.New(), Install: agyInstall(here)}}
	ctx := context.Background()
	p, err := move.Build(ctx, in, move.Options{TargetDir: here.repo})
	if err != nil {
		t.Fatal(err)
	}
	if p.Kind != move.KindContinue || len(p.Blockers) > 0 {
		t.Fatalf("plan: %s %v", p.Kind, p.Blockers)
	}
	if _, err := move.Apply(ctx, p, in, move.Env{StateDir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	id := string(p.Placement.Key.Session)
	out := askAgy(t, bin, here, id, "Without running any tool: what was the codeword earlier in this conversation? Answer with the codeword only.")
	if !strings.Contains(out, "PLUM-7") {
		t.Fatalf("the model does not know the conversation's history: %s", out)
	}
}
