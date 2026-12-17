package cli

import (
	"bytes"
	"testing"

	"github.com/roeehrl/hopsesh/internal/agents/all"
	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/config"
)

func TestPullAndPushTreeFlagsParsed(t *testing.T) {
	root := NewRoot(new(bytes.Buffer), all.Registry())
	for _, name := range []string{"pull", "plan", "push"} {
		cmd, _, err := root.Find([]string{name})
		if err != nil {
			t.Fatalf("find %s: %v", name, err)
		}
		if err := cmd.Flags().Parse([]string{
			"--root-only",
			"--with-forks",
			"--skip-live",
			"--children", "alpha,beta",
		}); err != nil {
			t.Fatalf("%s parse tree flags: %v", name, err)
		}
		r := &run{app: app.New(config.Config{}, all.Registry(), t.TempDir(), nil)}
		opt, err := r.pullOptions(cmd)
		if err != nil {
			t.Fatalf("%s pullOptions: %v", name, err)
		}
		if opt.IncludeChildren() {
			t.Fatalf("%s: expected --root-only to set IncludeChildren()=false", name)
		}
		if !opt.WithForks || !opt.SkipLive {
			t.Fatalf("%s: expected WithForks=true SkipLive=true, got %+v", name, opt)
		}
		if len(opt.OnlyChildren) != 2 || opt.OnlyChildren[0] != "alpha" || opt.OnlyChildren[1] != "beta" {
			t.Fatalf("%s: unexpected OnlyChildren=%v", name, opt.OnlyChildren)
		}
	}
}

func TestUnblockTreeFlagRegistered(t *testing.T) {
	root := NewRoot(new(bytes.Buffer), all.Registry())
	cmd, _, err := root.Find([]string{"unblock"})
	if err != nil {
		t.Fatalf("find unblock: %v", err)
	}
	if err := cmd.Flags().Parse([]string{"--tree", "--restore", "--yes", "--json"}); err != nil {
		t.Fatalf("parse unblock flags: %v", err)
	}
	for _, name := range []string{"tree", "restore", "yes", "json"} {
		if got, err := cmd.Flags().GetBool(name); err != nil || !got {
			t.Fatalf("flag --%s = (%v, %v), want true", name, got, err)
		}
	}
}
