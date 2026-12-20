package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// RemoteControlDefaulter is an agent with its own "start Remote Control for every
// session" setting in a profile's settings file (Claude Code's remoteControlAtStartup).
type RemoteControlDefaulter interface {
	// RemoteControlDefault is the setting in in's profile; nil when this install has none.
	RemoteControlDefault(h Host, in Install) *SettingFile
}

// SettingFile is one boolean key of a shared JSON settings file. Set changes only that
// key: on writes true, off writes false. An absent key is neither: the agent's own
// default applies (for Claude Code's remoteControlAtStartup, the organization's admin
// default or Claude Code's, which may ask before it connects). All functions are pure;
// the app owns bounded local reads and atomic writes.
type SettingFile struct {
	Path     string
	Key      string
	Evidence string // the vendor's documentation of the key
	// Reason is why this install can't use it ("" when it can).
	Reason string
}

// The states of a SettingFile's key.
const (
	SettingOn      = "on"      // the JSON true
	SettingOff     = "off"     // the JSON false: turned off in this file
	SettingDefault = "default" // absent (or not a boolean): the agent's own default applies
)

// Get reads the key: on is true only when it is the JSON true.
func (f SettingFile) Get(b []byte) (on bool, err error) {
	st, err := f.State(b)
	return st == SettingOn, err
}

// State reads the key as SettingOn, SettingOff or SettingDefault. hopsesh before the
// explicit off removed the key to turn it off, which reads as SettingDefault: that is
// what the agent makes of it now.
func (f SettingFile) State(b []byte) (string, error) {
	doc, err := settingsDoc(b)
	if err != nil {
		return "", err
	}
	switch string(bytes.TrimSpace(doc[f.Key])) {
	case "true":
		return SettingOn, nil
	case "false":
		return SettingOff, nil
	}
	return SettingDefault, nil
}

// Set turns the key on (true) or off (false), leaving every other key as it was. Off is
// written, not removed: with the key absent the agent's default applies, which may be on.
func (f SettingFile) Set(b []byte, on bool) ([]byte, error) {
	doc, err := settingsDoc(b)
	if err != nil {
		return nil, err
	}
	want, value := SettingOff, "false"
	if on {
		want, value = SettingOn, "true"
	}
	if was, _ := f.State(b); was == want {
		return b, nil
	}
	doc[f.Key] = json.RawMessage(value)
	out, err := json.MarshalIndent(doc, "", "  ")
	return append(out, '\n'), err
}

func settingsDoc(b []byte) (map[string]json.RawMessage, error) {
	doc := map[string]json.RawMessage{}
	if len(bytes.TrimSpace(b)) > 0 {
		if err := json.Unmarshal(b, &doc); err != nil || doc == nil {
			return nil, fmt.Errorf("settings must be a JSON object; not changing them")
		}
	}
	return doc, nil
}
