package hosts

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// doctor reports the Tailscale version when the CLI is there, and not-found otherwise.
func TestTailscaleVersion(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX CLI fixture")
	}
	cli := filepath.Join(t.TempDir(), "tailscale")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nprintf '%s\\n' '1.78.1' 'tailscale commit: abc'\n"), 0700); err != nil {
		t.Fatal("write fake tailscale CLI:", err)
	}
	t.Setenv("HOPSESH_TAILSCALE", cli)
	if v, ok := TailscaleVersion(context.Background()); !ok || v != "1.78.1" {
		t.Fatal("version", v, ok)
	}
	t.Setenv("HOPSESH_TAILSCALE", "off")
	if v, ok := TailscaleVersion(context.Background()); ok || v != "" {
		t.Fatal("expected not found, got", v, ok)
	}
}

// An installed CLI whose `tailscale version` fails is installed, not "not found".
func TestTailscaleVersionBroken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX CLI fixture")
	}
	cli := filepath.Join(t.TempDir(), "tailscale")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal("write fake tailscale CLI:", err)
	}
	t.Setenv("HOPSESH_TAILSCALE", cli)
	if v, ok := TailscaleVersion(context.Background()); !ok || v != "" {
		t.Fatal("broken CLI should count as installed with no version, got", v, ok)
	}
}
