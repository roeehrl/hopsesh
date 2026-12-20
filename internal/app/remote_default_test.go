package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/roeehrl/hopsesh/internal/core/peer"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// The Remote Control default goes in the same folders as the protection hooks (the
// default and the registered ones here, never another machine's), changing that one key.
func TestRemoteDefaultsAllLocalFolders(t *testing.T) {
	a, m, root := movementHookFixture(t)
	defer m.Close()
	other := filepath.Join(filepath.Dir(root), "other")
	remote := filepath.Join(filepath.Dir(root), "remote")
	for _, r := range []string{other, remote} {
		if err := os.MkdirAll(r, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(other, "settings.json"), []byte(`{"model":"opus"}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []agent.RuntimeProfile{
		{ID: strings.Repeat("2", 32), Agent: "claude", Endpoint: m.Facts.Endpoint, Machine: m.Name, Root: other, Name: "work"},
		{ID: strings.Repeat("3", 32), Agent: "claude", Endpoint: strings.Repeat("c", 64), Machine: m.Name, Root: remote, Name: "remote"},
	} {
		if _, err := a.accountStore().Register(p); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	r, err := a.remoteDefaultsOn(ctx, m, nil)
	if err != nil || len(r.Folders) != 2 || r.Folders[0].On || r.Folders[1].On || !r.Local {
		t.Fatalf("read: %+v %v", r, err)
	}
	// Not set: Claude Code follows the organization's or its own default.
	for _, f := range r.Folders {
		if f.State != agent.SettingDefault {
			t.Fatalf("an unset folder: %+v", f)
		}
	}
	on := true
	if r, err = a.remoteDefaultsOn(ctx, m, &on); err != nil || !r.Folders[0].On || !r.Folders[1].On {
		t.Fatalf("on: %+v %v", r, err)
	}
	b, _ := os.ReadFile(filepath.Join(other, "settings.json"))
	if !strings.Contains(string(b), `"remoteControlAtStartup": true`) || !strings.Contains(string(b), `"model": "opus"`) {
		t.Fatalf("other keys or the setting: %s", b)
	}
	if _, err := os.Stat(filepath.Join(remote, "settings.json")); !os.IsNotExist(err) {
		t.Fatal("touched another machine's folder")
	}
	off := false
	if r, err = a.remoteDefaultsOn(ctx, m, &off); err != nil || r.Folders[0].On || r.Folders[1].On ||
		r.Folders[0].State != agent.SettingOff || r.Folders[1].State != agent.SettingOff {
		t.Fatalf("off: %+v %v", r, err)
	}
	// Off is written: with the key removed, an organization's default could turn it on.
	if b, _ := os.ReadFile(filepath.Join(other, "settings.json")); !strings.Contains(string(b), `"remoteControlAtStartup": false`) || !strings.Contains(string(b), `"model": "opus"`) {
		t.Fatalf("off: %s", b)
	}
	// An older hopsesh's off (the key removed) reads as default, as Claude Code reads it.
	if err := os.WriteFile(filepath.Join(other, "settings.json"), []byte(`{"model":"opus"}`), 0600); err != nil {
		t.Fatal(err)
	}
	r, err = a.remoteDefaultsOn(ctx, m, nil)
	states := map[string]bool{}
	for _, f := range r.Folders {
		states[f.State] = true
	}
	if err != nil || !states[agent.SettingDefault] || !states[agent.SettingOff] {
		t.Fatalf("legacy off: %+v %v", r, err)
	}
}

// Only hopsesh in the login session answers it, and a hopsesh that does says so in hello,
// so an older one is asked to update instead of failing on an unknown request.
func TestRemoteDefaultIsALoginRequest(t *testing.T) {
	if !peer.LoginMethod(peer.MethodRemoteDefault) {
		t.Fatal("not a login request")
	}
}
