package agent

import "testing"

func TestSettingFile(t *testing.T) {
	f := SettingFile{Key: "remoteControlAtStartup"}
	in := []byte(`{"model":"opus","hooks":{"SessionStart":[]}}`)
	if st, _ := f.State(in); st != SettingDefault {
		t.Fatalf("an absent key: %s", st)
	}
	on, err := f.Set(in, true)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := f.Get(on); !got {
		t.Fatalf("not on: %s", on)
	}
	if st, _ := f.State(on); st != SettingOn {
		t.Fatalf("on: %s", st)
	}
	if again, _ := f.Set(on, true); string(again) != string(on) {
		t.Fatalf("turning on twice rewrote it")
	}
	// Off is the JSON false: an absent key follows the organization's or Claude Code's
	// default, which may be on.
	off, _ := f.Set(on, false)
	if got, _ := f.Get(off); got || string(off) != "{\n  \"hooks\": {\n    \"SessionStart\": []\n  },\n  \"model\": \"opus\",\n  \"remoteControlAtStartup\": false\n}\n" {
		t.Fatalf("off: %s", off)
	}
	if st, _ := f.State(off); st != SettingOff {
		t.Fatalf("off: %s", st)
	}
	if again, _ := f.Set(off, false); string(again) != string(off) {
		t.Fatalf("turning off twice rewrote it")
	}
	// Turning off where the key is absent (default, or an older hopsesh's off) writes false.
	if fromDefault, _ := f.Set(in, false); string(fromDefault) != "{\n  \"hooks\": {\n    \"SessionStart\": []\n  },\n  \"model\": \"opus\",\n  \"remoteControlAtStartup\": false\n}\n" {
		t.Fatalf("off from default: %s", fromDefault)
	}
	explicit := []byte(`{"remoteControlAtStartup": false}`)
	if got, _ := f.Get(explicit); got {
		t.Fatal("false read as on")
	}
	if same, _ := f.Set(explicit, false); string(same) != string(explicit) {
		t.Fatalf("off when already off rewrote it: %s", same)
	}
	if st, _ := f.State([]byte(`{"remoteControlAtStartup": "yes"}`)); st != SettingDefault {
		t.Fatalf("a value that isn't a boolean: %s", st)
	}
	if _, err := f.Set([]byte(`[1]`), true); err == nil {
		t.Fatal("a settings file that isn't an object was changed")
	}
	if _, err := f.State([]byte(`[1]`)); err == nil {
		t.Fatal("a settings file that isn't an object was read")
	}
	if on, _ := f.Set(nil, true); string(on) != "{\n  \"remoteControlAtStartup\": true\n}\n" {
		t.Fatalf("new file: %s", on)
	}
	if off, _ := f.Set(nil, false); string(off) != "{\n  \"remoteControlAtStartup\": false\n}\n" {
		t.Fatalf("new file off: %s", off)
	}
}
