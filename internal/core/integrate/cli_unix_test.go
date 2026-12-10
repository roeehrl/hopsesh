//go:build !windows

package integrate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPathBlock(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SHELL", "/bin/zsh")
	prof := filepath.Join(home, ".zprofile")
	os.WriteFile(prof, []byte("export FOO=1\n"), 0o644)
	if f, err := AddToPath(); err != nil || f != prof {
		t.Fatalf("%s %v", f, err)
	}
	AddToPath() // idempotent
	b, _ := os.ReadFile(prof)
	if strings.Count(string(b), blockStart) != 1 || !strings.Contains(string(b), `export PATH="$HOME/.local/bin:$PATH"`) {
		t.Fatalf("profile:\n%s", b)
	}
	if err := RemovePathBlock(); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(prof); string(b) != "export FOO=1\n" {
		t.Fatalf("after remove: %q", b)
	}
}

func TestCheckCLIStates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	link := LinkPath()
	if CheckCLI().State != CLIMissing {
		t.Fatal("missing")
	}
	os.MkdirAll(filepath.Dir(link), 0o755)
	app := filepath.Join(home, "Applications", "hopsesh.app", "Contents", "Resources", "bin", "hopsesh")
	os.MkdirAll(filepath.Dir(app), 0o755)
	os.WriteFile(app, []byte("#!/bin/sh\n"), 0o755)
	os.Symlink(app, link)
	if st := CheckCLI(); st.State != CLIOtherApp || st.Target != app {
		t.Fatalf("link into a hopsesh.app (not this process): %+v", st)
	}
	os.Remove(app)
	if CheckCLI().State != CLIDangling {
		t.Fatal("dangling")
	}
	os.Remove(link)
	os.WriteFile(link, []byte("bin"), 0o755)
	if CheckCLI().State != CLIStandalone {
		t.Fatal("standalone")
	}
	if _, err := InstallCLI(false); err == nil {
		t.Fatal("not an app: install must refuse")
	}
	if err := UninstallCLI(); err == nil {
		t.Fatal("a standalone copy is never removed by the app")
	}
}

// The login shell's PATH is read once, but a PATH line added since (by hopsesh, or by the
// user a while later) is seen without restarting the app.
func TestCheckCLISeesAPathLineAddedSince(t *testing.T) {
	if _, err := os.Stat("/bin/zsh"); err != nil {
		t.Skip("no zsh")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	if z, ok := os.LookupEnv("ZDOTDIR"); ok {
		os.Unsetenv("ZDOTDIR")
		t.Cleanup(func() { os.Setenv("ZDOTDIR", z) })
	}
	t.Setenv("SHELL", "/bin/zsh")
	ForgetLoginEnv()
	t.Cleanup(ForgetLoginEnv)
	if CheckCLI().DirOnPath {
		t.Skip("~/.local/bin of a new home is on the system PATH here")
	}
	if _, err := AddToPath(); err != nil {
		t.Fatal(err)
	}
	if !CheckCLI().DirOnPath {
		t.Fatal("the PATH line hopsesh added is not seen")
	}
	if err := RemovePathBlock(); err != nil {
		t.Fatal(err)
	}
	// Changed by the user: seen once the PATH read before is old enough.
	os.WriteFile(filepath.Join(home, ".zprofile"), []byte(`export PATH="$HOME/.local/bin:$PATH"`+"\n"), 0o644)
	loginMu.Lock()
	loginAt = loginAt.Add(-2 * loginMaxAge)
	loginMu.Unlock()
	if !CheckCLI().DirOnPath {
		t.Fatal("a PATH line the user added is not seen")
	}
}
