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
	// A path that does not exist is not found, not "installed (version unknown)".
	t.Setenv("HOPSESH_TAILSCALE", filepath.Join(t.TempDir(), "missing"))
	if v, ok := TailscaleVersion(context.Background()); ok || v != "" {
		t.Fatal("missing binary should be not found, got", v, ok)
	}
}

// The CLI is run with TAILSCALE_BE_CLI=1 so a Mac app bundle prints a version instead of opening the app.
func TestTailscaleVersionSetsBECLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX CLI fixture")
	}
	cli := filepath.Join(t.TempDir(), "tailscale")
	if err := os.WriteFile(cli, []byte("#!/bin/sh\n[ \"$TAILSCALE_BE_CLI\" = 1 ] && echo '1.80.0' || exit 3\n"), 0700); err != nil {
		t.Fatal("write fake tailscale CLI:", err)
	}
	t.Setenv("HOPSESH_TAILSCALE", cli)
	if v, ok := TailscaleVersion(context.Background()); !ok || v != "1.80.0" {
		t.Fatal("expected version with TAILSCALE_BE_CLI set, got", v, ok)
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
