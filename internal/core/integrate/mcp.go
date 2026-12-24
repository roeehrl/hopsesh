package integrate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// hopsesh's MCP server is one entry, named hopsesh, in each agent's own list of MCP
// servers (a shared settings file the agent and the user also write). A copy is "current"
// (the entry starts this hopsesh program with these arguments), "stale" (it starts
// hopsesh, but another copy of the program or with other arguments: safe to update),
// "foreign" (an entry of that name that does not start hopsesh: never replaced without
// force), "broken" (the file does not parse, or its table of servers is not a table:
// never rewritten) or absent. Only the entry's own bytes are edited; what the file holds
// besides is neither changed nor reported.

// Unmanaged is the state of a list of MCP servers hopsesh does not edit (the agent's own
// command adds the server).
const Unmanaged = "unmanaged"

// ErrMCPForeign means an MCP server called hopsesh is there that does not start hopsesh.
var ErrMCPForeign = errors.New("an MCP server called hopsesh already exists and does not start hopsesh")

// ErrMCPBroken means the agent's settings file cannot be read as its format.
var ErrMCPBroken = errors.New("the settings file is not valid, so it is left as it is")

// maxMCPFile bounds a settings file hopsesh reads whole.
const maxMCPFile = 64 << 20

// mcpBackupSuffix names the copy of the file as it was before hopsesh's last change.
const mcpBackupSuffix = ".hopsesh-backup"

// MCPStatus is hopsesh's entry in one agent settings file.
type MCPStatus struct {
	State string `json:"state"`
	Path  string `json:"path"`
	// Command and Args are what the entry starts now (empty when absent or unreadable).
	Command string   `json:"command,omitempty"`
	Args    []string `json:"args,omitempty"`
	Detail  string   `json:"detail,omitempty"` // why it is broken
}

// mcpParse reads the document into generic values, an empty file as an empty document.
func mcpParse(f *agent.MCPFile, doc []byte) (map[string]any, error) {
	root := map[string]any{}
	if len(bytes.TrimSpace(doc)) == 0 {
		return root, nil
	}
	switch f.Format {
	case agent.MCPJSON:
		dec := json.NewDecoder(bytes.NewReader(doc))
		dec.UseNumber() // numbers compare as they are spelled
		if err := dec.Decode(&root); err != nil {
			return nil, err
		}
		if dec.More() {
			return nil, errors.New("more than one JSON value")
		}
		if root == nil {
			return nil, errors.New("not a JSON object")
		}
	case agent.MCPTOML:
		if err := toml.Unmarshal(doc, &root); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("unknown format %q", f.Format)
	}
	return root, nil
}

// mcpEntry finds the entry called name. ok is false when the table of servers is there
// but is not a table.
func mcpEntry(f *agent.MCPFile, root map[string]any, name string) (entry any, found, ok bool) {
	cur := root
	for _, k := range f.Servers {
		v, has := cur[k]
		if !has || v == nil {
			return nil, false, true
		}
		next, isMap := v.(map[string]any)
		if !isMap {
			return nil, false, false
		}
		cur = next
	}
	entry, found = cur[name]
	return entry, found, true
}

func stringList(v any) ([]string, bool) {
	list, ok := v.([]any)
	if !ok {
		return nil, v == nil
	}
	out := make([]string, len(list))
	for i, x := range list {
		s, ok := x.(string)
		if !ok {
			return nil, false
		}
		out[i] = s
	}
	return out, true
}

// isHopsesh reports whether program is a hopsesh command-line program, by its name.
func isHopsesh(program string) bool {
	base := program
	if i := strings.LastIndexAny(base, `/\`); i >= 0 {
		base = base[i+1:]
	}
	base = strings.ToLower(base)
	return base == SkillName || base == SkillName+".exe"
}

func sameArgs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// mcpState classifies the document.
func mcpState(f *agent.MCPFile, doc []byte, want agent.MCPServer) MCPStatus {
	st := MCPStatus{State: Absent, Path: f.Path}
	root, err := mcpParse(f, doc)
	if err != nil {
		st.State, st.Detail = Broken, err.Error()
		return st
	}
	entry, found, ok := mcpEntry(f, root, want.Name)
	if !ok {
		st.State, st.Detail = Broken, strings.Join(f.Servers, ".")+" is not a table of servers"
		return st
	}
	if !found {
		return st
	}
	st.State = Foreign
	m, isMap := entry.(map[string]any)
	if !isMap {
		return st
	}
	switch f.Shape {
	case agent.MCPCommandArgs:
		cmd, isString := m["command"].(string)
		args, isList := stringList(m["args"])
		if !isString || !isList {
			return st
		}
		st.Command, st.Args = cmd, args
	case agent.MCPArgv:
		argv, isList := stringList(m["command"])
		if !isList || len(argv) == 0 {
			return st
		}
		st.Command, st.Args = argv[0], argv[1:]
	}
	if !isHopsesh(st.Command) {
		return st
	}
	st.State = Stale
	if st.Command != want.Command || !sameArgs(st.Args, want.Args) {
		return st
	}
	for k, v := range f.Fields {
		if s, _ := m[k].(string); s != v {
			return st
		}
	}
	st.State = Current
	return st
}

// mcpMembers are the entry's members as (key, value) in the order they are written: the
// constant fields, then the program. render spells a string or a list in the format.
func mcpMembers(f *agent.MCPFile, want agent.MCPServer, str func(string) string, list func([]string) string) [][2]string {
	var out [][2]string
	keys := make([]string, 0, len(f.Fields))
	for k := range f.Fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		out = append(out, [2]string{k, str(f.Fields[k])})
	}
	args := want.Args
	if args == nil {
		args = []string{}
	}
	if f.Shape == agent.MCPArgv {
		return append(out, [2]string{"command", list(append([]string{want.Command}, args...))})
	}
	return append(out, [2]string{"command", str(want.Command)}, [2]string{"args", list(args)})
}

func jsonList(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = string(jsonQuote(x))
	}
	return "[" + strings.Join(q, ",") + "]"
}

// mcpPut returns the document with the entry for want. whole replaces an entry that is
// there entirely; otherwise only the members hopsesh writes change, and what the user or
// the agent added to the entry (an environment, per-tool settings) stays.
func mcpPut(f *agent.MCPFile, doc []byte, want agent.MCPServer, exists, whole bool) ([]byte, error) {
	path := append(append([]string{}, f.Servers...), want.Name)
	switch f.Format {
	case agent.MCPJSON:
		members := mcpMembers(f, want, func(s string) string { return string(jsonQuote(s)) }, jsonList)
		if exists && !whole {
			var err error
			for _, m := range members {
				if doc, err = jsonSet(doc, append(append([]string{}, path...), m[0]), []byte(m[1])); err != nil {
					return nil, err
				}
			}
			return doc, nil
		}
		parts := make([]string, len(members))
		for i, m := range members {
			parts[i] = string(jsonQuote(m[0])) + ":" + m[1]
		}
		return jsonSet(doc, path, []byte("{"+strings.Join(parts, ",")+"}"))
	case agent.MCPTOML:
		members := mcpMembers(f, want, tomlString, tomlList)
		if exists && !whole {
			return tomlSetMembers(doc, path, members)
		}
		if exists {
			var removed bool
			if doc, removed = tomlRemove(doc, path); !removed {
				return nil, errTOMLLayout
			}
		}
		// A table of servers written inline or with dotted keys cannot take another
		// table header: the agent's own parser would refuse the file.
		if root, err := mcpParse(f, doc); err == nil {
			if _, has := root[f.Servers[0]]; has && !tomlHasTable(doc, f.Servers[:1]) {
				return nil, errTOMLLayout
			}
		}
		return tomlAppend(doc, path, members), nil
	}
	return nil, fmt.Errorf("unknown format %q", f.Format)
}

// mcpDrop returns the document without the entry called name.
func mcpDrop(f *agent.MCPFile, doc []byte, name string) ([]byte, error) {
	path := append(append([]string{}, f.Servers...), name)
	switch f.Format {
	case agent.MCPJSON:
		out, _, err := jsonDelete(doc, path)
		return out, err
	case agent.MCPTOML:
		out, removed := tomlRemove(doc, path)
		if !removed {
			return nil, errTOMLLayout
		}
		return out, nil
	}
	return nil, fmt.Errorf("unknown format %q", f.Format)
}

// without is the document's values with the entry called name taken out, and the tables
// that held only it.
func without(f *agent.MCPFile, root map[string]any, name string) map[string]any {
	chain := []map[string]any{root}
	for _, k := range f.Servers {
		next, ok := chain[len(chain)-1][k].(map[string]any)
		if !ok {
			return root
		}
		chain = append(chain, next)
	}
	delete(chain[len(chain)-1], name)
	for i := len(chain) - 1; i > 0 && len(chain[i]) == 0; i-- {
		delete(chain[i-1], f.Servers[i-1])
	}
	return root
}

// mcpVerify proves an edit before it is written: the new document parses, the entry is
// in the state the edit was for, and everything else in the file has the values it had.
func mcpVerify(f *agent.MCPFile, old, edited []byte, want agent.MCPServer, state string) error {
	if got := mcpState(f, edited, want); got.State != state {
		return fmt.Errorf("the edit of %s did not work out (%s, not %s); nothing was written", f.Path, got.State, state)
	}
	before, err := mcpParse(f, old)
	if err != nil {
		return err
	}
	after, err := mcpParse(f, edited)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(without(f, before, want.Name), without(f, after, want.Name)) {
		return fmt.Errorf("the edit of %s would change other settings; nothing was written", f.Path)
	}
	return nil
}

// mcpTarget is the file the path names, behind any links (a settings file kept in a
// dotfiles folder stays a link).
func mcpTarget(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	return path
}

// mcpRead reads the settings file: nil with exists false when there is none.
func mcpRead(path string) (doc []byte, mode fs.FileMode, exists bool, err error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0o600, false, nil
	}
	if err != nil {
		return nil, 0, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, false, fmt.Errorf("%s is not a file", path)
	}
	if info.Size() > maxMCPFile {
		return nil, 0, false, fmt.Errorf("%s is too large to edit", path)
	}
	doc, err = os.ReadFile(path)
	return doc, info.Mode().Perm(), true, err
}

// errMCPChanged means the agent rewrote its settings while hopsesh was editing them.
var errMCPChanged = errors.New("the settings file changed while it was being edited")

// writeFileAtomic writes b beside path and renames it into place.
func writeFileAtomic(path string, b []byte, mode fs.FileMode, unchanged func() bool) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".hopsesh-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Chmod(mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil && unchanged != nil && !unchanged() {
		err = errMCPChanged
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}

// mcpEdit applies edit to the settings file: a backup of what was there, then an atomic
// write with the file's own mode. An agent that rewrites the file meanwhile is never
// overwritten: the edit starts again from what it wrote.
func mcpEdit(f *agent.MCPFile, edit func(doc []byte, exists bool) ([]byte, error)) (changed bool, err error) {
	path := mcpTarget(f.Path)
	for try := 0; ; try++ {
		old, mode, exists, err := mcpRead(path)
		if err != nil {
			return false, err
		}
		edited, err := edit(old, exists)
		if err != nil {
			return false, err
		}
		if bytes.Equal(old, edited) {
			return false, nil
		}
		if exists {
			if err := writeFileAtomic(path+mcpBackupSuffix, old, 0o600, nil); err != nil {
				return false, err
			}
		} else if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return false, err
		}
		err = writeFileAtomic(path, edited, mode, func() bool {
			now, _, still, err := mcpRead(path)
			return err == nil && still == exists && bytes.Equal(now, old)
		})
		if errors.Is(err, errMCPChanged) && try < 3 {
			continue
		}
		return err == nil, err
	}
}

// CheckMCP reports hopsesh's entry in the agent's settings file against want.
func CheckMCP(f *agent.MCPFile, want agent.MCPServer) MCPStatus {
	if err := f.Valid(); err != nil {
		return MCPStatus{State: Broken, Detail: err.Error()}
	}
	doc, _, _, err := mcpRead(mcpTarget(f.Path))
	if err != nil {
		return MCPStatus{State: Broken, Path: f.Path, Detail: err.Error()}
	}
	return mcpState(f, doc, want)
}

// InstallMCP makes the entry start want. A stale entry is updated in place; one that does
// not start hopsesh is replaced only with force; a file that does not parse is never
// written. It reports whether the file changed.
func InstallMCP(f *agent.MCPFile, want agent.MCPServer, force bool) (MCPStatus, bool, error) {
	if err := f.Valid(); err != nil {
		return MCPStatus{State: Broken, Detail: err.Error()}, false, err
	}
	if want.Name == "" || want.Command == "" {
		return CheckMCP(f, want), false, errors.New("no MCP server to install")
	}
	changed, err := mcpEdit(f, func(doc []byte, _ bool) ([]byte, error) {
		st := mcpState(f, doc, want)
		switch st.State {
		case Current:
			return doc, nil
		case Broken:
			return nil, fmt.Errorf("%w: %s: %s", ErrMCPBroken, f.Path, st.Detail)
		case Foreign:
			if !force {
				return nil, fmt.Errorf("%w: %s (use --force; a backup is kept)", ErrMCPForeign, f.Path)
			}
		}
		edited, err := mcpPut(f, doc, want, st.State != Absent, st.State == Foreign)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		return edited, mcpVerify(f, doc, edited, want, Current)
	})
	return CheckMCP(f, want), changed, err
}

// RemoveMCP takes hopsesh's entry out. One that does not start hopsesh is removed only
// with force; a file that does not parse is never written. It reports whether the file
// changed.
func RemoveMCP(f *agent.MCPFile, want agent.MCPServer, force bool) (MCPStatus, bool, error) {
	if err := f.Valid(); err != nil {
		return MCPStatus{State: Broken, Detail: err.Error()}, false, err
	}
	changed, err := mcpEdit(f, func(doc []byte, exists bool) ([]byte, error) {
		st := mcpState(f, doc, want)
		switch st.State {
		case Absent:
			return doc, nil
		case Broken:
			return nil, fmt.Errorf("%w: %s: %s", ErrMCPBroken, f.Path, st.Detail)
		case Foreign:
			if !force {
				return nil, fmt.Errorf("%w: %s (use --force; a backup is kept)", ErrMCPForeign, f.Path)
			}
		}
		edited, err := mcpDrop(f, doc, want.Name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		return edited, mcpVerify(f, doc, edited, want, Absent)
	})
	return CheckMCP(f, want), changed, err
}
