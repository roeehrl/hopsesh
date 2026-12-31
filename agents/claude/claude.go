// Package claude is the Claude Code module: sessions are JSON-lines transcripts under
// <config>/projects/<slug of the working directory>/<id>.jsonl, with side folders for
// subagents and spilled tool output, and file backups under <config>/file-history/<id>.
package claude

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

const id agent.ID = "claude"

const (
	home         = "home"              // the config folder root
	worktreesDir = ".claude/worktrees" // where Claude Code creates worktrees in a repo
)

// Module is the Claude Code module.
type Module struct {
	desk *desktopFileCache
}

// New returns the module.
func New() *Module { return &Module{desk: newDesktopFileCache()} }

var (
	_ agent.Module                    = (*Module)(nil)
	_ agent.LiveDetector              = (*Module)(nil)
	_ agent.Stopper                   = (*Module)(nil)
	_ agent.AccountProber             = (*Module)(nil)
	_ agent.Sanitizer                 = (*Module)(nil)
	_ agent.Integrator                = (*Module)(nil)
	_ agent.AppChecker                = (*Module)(nil)
	_ agent.AppFocusVerifier          = (*Module)(nil)
	_ agent.NativeForkVerifier        = (*Module)(nil)
	_ agent.NativeForkSegmentVerifier = (*Module)(nil)
	_ agent.NativeForkOrphans         = (*Module)(nil)
	_ agent.GraphDiscoverer           = (*Module)(nil)
	_ agent.GraphReader               = (*Module)(nil)
	_ agent.GraphWriter               = (*Module)(nil)
)

// iconSVG is the module's own mark for the window (drawn for hopsesh, not the vendor's
// logo); the installed desktop app's icon is preferred.
//
//go:embed icon.svg
var iconSVG string

// Spec declares Claude Code.
func (*Module) Spec() agent.Spec {
	return agent.Spec{
		Accounts:      &agent.ProfileSpec{RootEnv: []string{"CLAUDE_CONFIG_DIR"}, Unset: []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_BASE_URL", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_USE_BEDROCK", "CLAUDE_CODE_USE_VERTEX", "CLAUDE_CODE_USE_FOUNDRY"}, Login: []string{"auth", "login"}},
		ID:            id,
		DesktopScheme: "claude",
		// The API ignores thinking signed for another organisation and the request succeeds.
		ResumeAcrossAccounts: true,
		Name:                 "Claude Code",
		Vendor:               "Anthropic",
		Stability:            agent.Stable,
		Tested:               []string{"2.1"},
		Binaries: []agent.Binary{{
			Name: "claude",
			Candidates: map[string][]string{
				"*":       {"~/.local/bin/claude", "~/.claude/local/claude", "/opt/homebrew/bin/claude", "/usr/local/bin/claude"},
				"windows": {"~/.local/bin/claude.exe", "~/AppData/Roaming/npm/claude.cmd"},
			},
			VersionArgs: []string{"--version"},
		}},
		Roots:              []agent.Root{{Name: home, Env: []string{"CLAUDE_CONFIG_DIR"}, Default: map[string]string{"*": "~/.claude"}}},
		LoginEnv:           []string{"CLAUDE_CONFIG_DIR", "ANTHROPIC_MODEL", "CLAUDE_CODE_DISABLE_1M_CONTEXT", "CLAUDE_CODE_AUTO_COMPACT_WINDOW"},
		Secrets:            []string{"{home}/.credentials.json", "{home}/sessions/*.key"},
		Worktrees:          []string{worktreesDir},
		Instructions:       []string{"CLAUDE.md", "AGENTS.md"},
		GlobalInstructions: []string{"{home}/CLAUDE.md"},
		Tools:              "Bash, Read, Edit, Write, Grep, Glob, TodoWrite",
		Features:           []agent.Capability{agent.CapFork, agent.CapRemoteControl, agent.CapApp},
		Icon: agent.Icon{SVG: iconSVG, Apps: map[string][]string{
			"darwin":  {"/Applications/Claude.app", "~/Applications/Claude.app"},
			"windows": {"~/AppData/Local/AnthropicClaude/claude.exe"},
		}},
		Desktop: &agent.Desktop{Tool: "Claude desktop", Product: "Claude desktop", OwnSignIn: true},
		Plans:   "Claude",
		Clouds:  []agent.Cloud{cloud()},
		// In hopsesh's tabs Claude Code draws with synchronized output (DEC 2026), which
		// xterm.js supports, so a redraw never shows half a frame.
		TerminalEnv: []string{"CLAUDE_CODE_FORCE_SYNC_OUTPUT=1"},
	}
}

// Detect resolves the config folder and the claude binary.
func (m *Module) Detect(_ context.Context, h agent.Host) (agent.Install, error) {
	in := agent.DefaultInstall(m.Spec(), h)
	if h.Facts().Home != "" {
		// Commands without a Host need this machine's verified native lookup.
		// An explicit override at ~/.claude may use alternate credentials. One that names
		// another folder (a session of an added account) says nothing about ~/.claude,
		// whose sign-in is still the one Claude Code finds without the variable.
		native := h.Path().Join(h.Facts().Home, ".claude")
		if set := userConfigDir(h); set == "" || !sameFolder(h, set, native) {
			in.NativeDefaultRoot = native
		}
	}
	detectDesktop(h, &in)
	return in, nil
}

// userConfigDir is CLAUDE_CONFIG_DIR as the machine itself has it, before hopsesh pinned an
// account folder.
func userConfigDir(h agent.Host) string {
	if env := h.Facts().UserEnv; env != nil {
		return env["CLAUDE_CONFIG_DIR"]
	}
	return h.Facts().Env["CLAUDE_CONFIG_DIR"]
}

func sameFolder(h agent.Host, a, b string) bool {
	real := func(p string) string {
		if r, err := h.FS().RealPath(p); err == nil {
			p = r
		}
		return h.Path().Clean(p)
	}
	return real(a) == real(b)
}

// List summarises every transcript under <config>/projects, newest first. Subagent-only
// and bookkeeping-only transcripts are left out, as Claude Code's own picker does.
func (m *Module) List(ctx context.Context, h agent.Host, in agent.Install) (agent.Listing, error) {
	pa, fsys := h.Path(), h.FS()
	projects := pa.Join(in.Root(home), "projects")
	dirs, err := fsys.ReadDir(projects)
	if err != nil {
		if isNotExist(err) {
			return agent.Listing{}, nil
		}
		return agent.Listing{}, err
	}
	type job struct {
		file    string
		info    fs.FileInfo
		sidecar bool
	}
	const workers = 16 // a remote filesystem answers in parallel
	var (
		mu         sync.Mutex
		jobs       []job
		unreadable []agent.SessionError // project folders that could not be read
		wg         sync.WaitGroup
		sem        = make(chan struct{}, workers)
		folders    = map[string][]string{} // transcript file name -> the project folders that have it
		sides      []string                // hopsesh files whose transcript is not beside them
		hasSide    = map[string]bool{}     // every hopsesh file's path
	)
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		dir := pa.Join(projects, d.Name())
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			entries, err := fsys.ReadDir(dir)
			if err != nil {
				mu.Lock()
				unreadable = append(unreadable, agent.SessionError{Path: dir, Err: err})
				mu.Unlock()
				return
			}
			subdirs := map[string]bool{}
			for _, e := range entries {
				if e.IsDir() {
					subdirs[e.Name()] = true
				}
			}
			var local []job
			names := map[string]bool{}
			for _, e := range entries {
				names[e.Name()] = true
			}
			var mains, lost, own []string
			for _, e := range entries {
				n := e.Name()
				if t, ok := sideOf(n); ok && !e.IsDir() {
					own = append(own, pa.Join(dir, n))
					if !names[t] {
						lost = append(lost, pa.Join(dir, n))
					}
					continue
				}
				if e.IsDir() || !strings.HasSuffix(n, ".jsonl") || strings.Contains(n, ".orphaned-") {
					continue
				}
				mains = append(mains, n)
				local = append(local, job{file: pa.Join(dir, n), info: e, sidecar: subdirs[strings.TrimSuffix(n, ".jsonl")]})
			}
			mu.Lock()
			jobs = append(jobs, local...)
			for _, n := range mains {
				folders[n] = append(folders[n], dir)
			}
			sides = append(sides, lost...)
			for _, p := range own {
				hasSide[p] = true
			}
			mu.Unlock()
		}()
	}
	wg.Wait()

	sort.Slice(jobs, func(i, j int) bool { return jobs[i].info.ModTime().After(jobs[j].info.ModTime()) })
	infos := make([]*agent.Summary, len(jobs))
	errs := make([]error, len(jobs))
	next := make(chan int)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				j := jobs[i]
				side := j.sidecar
				sid := strings.TrimSuffix(pa.Base(j.file), ".jsonl")
				deps := []string{pa.Join(pa.Dir(j.file), sid, "custom-title.json"), pa.Join(pa.Dir(j.file), sid, "subagents")}
				infos[i], errs[i] = agent.ListingSummary(ctx, h, j.file, j.info, "claude-summary-1", deps, func() (*agent.Summary, error) {
					s, err := summarize(fsys, pa, j.file, j.info, &side)
					if err != nil || s.IsSidechain || !s.HasMessages {
						return nil, err
					}
					sum := s.summary()
					sum.Key.Profile = in.ProfileID()
					return &sum, nil
				})
			}
		}()
	}
	for i := range jobs {
		next <- i
	}
	close(next)
	wg.Wait()

	out := agent.Listing{Errors: unreadable, Strays: strays(pa, sides, folders, hasSide)}
	for i, s := range infos {
		if errs[i] != nil {
			out.Errors = append(out.Errors, agent.SessionError{Path: jobs[i].file, Err: errs[i]})
			continue
		}
		if s == nil {
			continue
		}
		out.Sessions = append(out.Sessions, *s)
	}
	sort.Slice(out.Sessions, func(i, j int) bool { return out.Sessions[i].LastActivity.After(out.Sessions[j].LastActivity) })
	desk := m.loadDesktopIndex(ctx, h, in)
	if len(desk.byCLIID) > 0 {
		sideKids := map[agent.SessionID]map[agent.SessionID]bool{}
		for i := range out.Sessions {
			s := &out.Sessions[i]
			dm, ok := desk.byCLIID[string(s.Key.Session)]
			if !ok || dm.SpawnedFrom == nil || dm.SpawnedFrom.SessionID == "" {
				continue
			}
			var parentCLI agent.SessionID
			if pm, pok := desk.byDesktopID[dm.SpawnedFrom.SessionID]; pok && pm.CLISessionID != "" {
				parentCLI = agent.SessionID(pm.CLISessionID)
			} else if pm, pok := desk.byCLIID[dm.SpawnedFrom.SessionID]; pok && pm.CLISessionID != "" {
				parentCLI = agent.SessionID(pm.CLISessionID)
			}
			if parentCLI == "" || parentCLI == s.Key.Session {
				continue
			}
			if s.NativeParent == "" {
				s.ParentSession = parentCLI
			}
			if !dm.SpawnedFrom.UserFork {
				if sideKids[parentCLI] == nil {
					sideKids[parentCLI] = map[agent.SessionID]bool{}
				}
				sideKids[parentCLI][s.Key.Session] = true
			}
		}
		for i := range out.Sessions {
			if kids := sideKids[out.Sessions[i].Key.Session]; len(kids) > 0 {
				out.Sessions[i].Subagents += len(kids)
			}
		}
	}
	for i := range out.Sessions {
		out.Sessions[i].Key.Profile = in.ProfileID()
	}
	return out, nil
}

// hopsesh's own files beside a transcript: its lineage and, for a root session, its tree.
var sideSuffixes = []string{".hopsesh.json", ".hopsesh-tree.json"}

// sideOf is the transcript a hopsesh file belongs beside ("<id>.jsonl"), if it is one.
func sideOf(name string) (string, bool) {
	for _, suf := range sideSuffixes {
		if t, ok := strings.CutSuffix(name, suf); ok && strings.HasSuffix(t, ".jsonl") && t != ".jsonl" {
			return t, true
		}
	}
	return "", false
}

// strays places each hopsesh file whose transcript is gone from its project folder. When a
// session changes its working folder, Claude Code moves the transcript (and its side
// folder) to the new folder's project and leaves hopsesh's files behind; the file belongs
// beside the one transcript of that name elsewhere. Two such transcripts, none, or one that
// has its own file already, and where it belongs is not clear: Want stays empty.
func strays(pa agent.Path, sides []string, folders map[string][]string, hasSide map[string]bool) []agent.StrayFile {
	sort.Strings(sides)
	var out []agent.StrayFile
	for _, p := range sides {
		name := pa.Base(p)
		t, _ := sideOf(name)
		st := agent.StrayFile{Session: agent.SessionID(strings.TrimSuffix(t, ".jsonl")), Path: p}
		switch dirs := folders[t]; {
		case len(dirs) == 0:
			st.Why, st.Gone = "its transcript is in no project folder", true
		case len(dirs) > 1:
			st.Why = fmt.Sprintf("its transcript is in %d project folders", len(dirs))
		case hasSide[pa.Join(dirs[0], name)]:
			st.Why = "the transcript in " + dirs[0] + " has its own"
		default:
			st.Want = pa.Join(dirs[0], name)
		}
		out = append(out, st)
	}
	return out
}

func (s *info) summary() agent.Summary {
	return agent.Summary{
		Key:          agent.SessionKey{Agent: id, Session: agent.SessionID(s.ID)},
		Title:        s.Title,
		TitleSource:  titleSource(s.TitleSource),
		CWD:          s.CWD,
		LastPrompt:   s.LastPrompt,
		LastActivity: s.LastActivity,
		Size:         s.Size,
		GitBranch:    s.GitBranch,
		AgentVersion: s.Version,
		WorktreeRoot: s.WorktreeRoot,
		Subagents:    s.Subagents,
		NativeParent: s.NativeParent,
		LegacyLabel:  s.LegacyLabel,
		Path:         s.File,
		Mirror:       s.Mirror,
		Owners:       s.Owners,
	}
}

func titleSource(s string) string {
	switch s {
	case "custom":
		return "custom"
	case "ai", "summary":
		return "generated"
	case "prompt":
		return "prompt"
	case "reply":
		return "reply"
	}
	return ""
}

// Bundle is the transcript, its side folder and its file-history backups.
func (m *Module) Bundle(_ context.Context, h agent.Host, in agent.Install, s agent.Summary) (agent.Bundle, error) {
	pa, fsys := h.Path(), h.FS()
	root := in.Root(home)
	rel, ok := pa.Rel(root, s.Path)
	if !ok {
		return agent.Bundle{}, fmt.Errorf("%s is outside %s", s.Path, root)
	}
	fi, err := fsys.Stat(s.Path)
	if err != nil {
		return agent.Bundle{}, err
	}
	rel = toSlash(rel)
	b := agent.Bundle{Files: []agent.BundleFile{{Root: home, Rel: rel, Size: fi.Size(), Role: agent.RoleMain, Rewrite: agent.RewriteJSONL, Growable: true}}}
	if !strings.ContainsAny(string(s.Key.Session), "/\\") && s.Key.Session != ".." && s.Key.Session != "." && s.Key.Session != "" {
		archiveRel := "hopsesh/archives/" + string(s.Key.Session) + ".jsonl"
		if archive, err := h.FS().Stat(pa.Join(root, archiveRel)); err == nil {
			b.Files = append(b.Files, agent.BundleFile{Root: home, Rel: archiveRel, Size: archive.Size(), Role: agent.RoleSide, Rewrite: agent.RewriteJSONL})
		} else if !errors.Is(err, fs.ErrNotExist) {
			return agent.Bundle{}, fmt.Errorf("preserved history: %w", err)
		}
	}

	sid := string(s.Key.Session)
	walk(fsys, pa, pa.Join(pa.Dir(s.Path), sid), path.Join(path.Dir(rel), sid), func(r string, size int64) {
		if strings.HasSuffix(r, ".hopsesh.json") || strings.HasSuffix(r, ".hopsesh-tree.json") || strings.HasSuffix(r, ".receipt-lock") {
			return
		}
		f := agent.BundleFile{Root: home, Rel: r, Size: size, Role: agent.RoleSide}
		switch {
		case strings.Contains(r, "/subagents/") && strings.HasSuffix(r, ".jsonl"):
			f.Rewrite = agent.RewriteJSONL
		case strings.Contains(r, "/tool-results/"):
			f.Rewrite = agent.RewriteText
		case strings.HasSuffix(r, ".json"):
			f.Rewrite = agent.RewriteJSONL
		default:
			f.Rewrite = agent.RewriteNone
		}
		b.Files = append(b.Files, f)
	})
	walk(fsys, pa, pa.Join(root, "file-history", sid), "file-history/"+sid, func(r string, size int64) {
		// backups of file contents: never altered
		b.Files = append(b.Files, agent.BundleFile{Root: home, Rel: r, Size: size, Role: agent.RoleSide, Rewrite: agent.RewriteNone})
	})
	walk(fsys, pa, pa.Join(root, "hopsesh", "trees", sid, "notes"), "hopsesh/trees/"+sid+"/notes", func(r string, size int64) {
		b.Files = append(b.Files, agent.BundleFile{Root: home, Rel: r, Size: size, Role: agent.RoleSide, Rewrite: agent.RewriteText})
	})
	return b, nil
}

// walk lists regular files under dir, giving each a slash path rooted at relRoot.
func walk(fsys agent.FS, pa agent.Path, dir, relRoot string, emit func(rel string, size int64)) {
	entries, err := fsys.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		rel := path.Join(relRoot, e.Name())
		if e.IsDir() {
			walk(fsys, pa, pa.Join(dir, e.Name()), rel, emit)
			continue
		}
		if e.Mode().IsRegular() {
			emit(rel, e.Size())
		}
	}
}

// PlanMove puts the transcript in the target working directory's project folder, renames
// the session for keep-both copies, and appends the records Claude Code itself writes when
// a session changes folder (relocated) or is renamed (custom-title).
func (m *Module) PlanMove(src, dst agent.Install, s agent.Summary, b agent.Bundle, p agent.Placement) (agent.MovePlan, error) {
	oldID, newID := string(p.SourceID), string(p.Key.Session)
	main, ok := b.Main()
	if !ok {
		return agent.MovePlan{}, fmt.Errorf("%s has no transcript", s.Key)
	}
	srcProject := path.Dir(main.Rel) // projects/<slug>
	dstProject := "projects/" + Slug(p.CWD)
	if p.CWD == s.CWD && sameRoots(src, dst) {
		dstProject = srcProject // an identity move keeps the folder (it may be a worktree's repo root)
	}
	mp := agent.MovePlan{Policy: policy()}
	if oldID != newID {
		mp.Policy.Rename = [2]string{oldID, newID}
		mp.Policy.RenameKeys = []string{"sessionId"}
	}
	for _, f := range b.Files {
		to := f.Rel
		if f.Rel == "hopsesh/archives/"+oldID+".jsonl" {
			to = "hopsesh/archives/" + newID + ".jsonl"
		}
		switch {
		case f.Role == agent.RoleMain:
			to = dstProject + "/" + newID + ".jsonl"
		case strings.HasPrefix(f.Rel, srcProject+"/"+oldID+"/"):
			to = dstProject + "/" + newID + "/" + strings.TrimPrefix(f.Rel, srcProject+"/"+oldID+"/")
		case strings.HasPrefix(f.Rel, "file-history/"+oldID+"/"):
			to = "file-history/" + newID + "/" + strings.TrimPrefix(f.Rel, "file-history/"+oldID+"/")
		case strings.HasPrefix(f.Rel, "hopsesh/trees/"+oldID+"/notes/"):
			to = "hopsesh/trees/" + newID + "/notes/" + strings.TrimPrefix(f.Rel, "hopsesh/trees/"+oldID+"/notes/")
		}
		pf := agent.PlacedFile{From: f, ToRoot: home, ToRel: to}
		if f.Role == agent.RoleMain {
			if p.CWD != s.CWD {
				pf.Append = append(pf.Append, encodeRecord(map[string]any{"type": "relocated", "sessionId": newID, "relocatedCwd": p.CWD}))
			}
			if p.Title != "" {
				pf.Append = append(pf.Append, encodeRecord(map[string]any{"type": "custom-title", "customTitle": p.Title, "sessionId": newID}))
			}
		}
		mp.Files = append(mp.Files, pf)
	}
	return mp, nil
}

func sameRoots(a, b agent.Install) bool { return a.Root(home) == b.Root(home) }

// policy protects signed thinking, opaque data and record identifiers, drops Remote
// Control bridge records (a copy must not reattach to the source's link) and any
// "moved"/"continued" title labels an older hopsesh wrote on the copy.
func policy() agent.RewritePolicy {
	return agent.RewritePolicy{
		Protect: []string{"thinking", "signature", "data", "uuid", "parentUuid", "sessionId", "leafUuid",
			"messageId", "promptId", "requestId", "logicalParentUuid"},
		DropRecords: []agent.FieldMatch{
			{Field: "type", Values: []string{"bridge-session"}},
			{Field: "customTitle", Prefixes: agent.LegacyLabelPrefixes()},
		},
	}
}

// Sanitize removes thinking blocks for a machine signed in to another account: their
// signatures are bound to the original account, and removing only the signature fails.
func (m *Module) Sanitize() agent.RewritePolicy {
	return agent.RewritePolicy{DropElems: []agent.ElemMatch{{Array: "message.content", Field: "type", Values: []string{"thinking", "redacted_thinking"}}}}
}

// Verify reads the staged transcript back: it must open in the target folder.
func (m *Module) Verify(_ context.Context, h agent.Host, mp agent.MovePlan, staged map[string]string, p agent.Placement) error {
	for _, f := range mp.Files {
		if f.From.Role != agent.RoleMain {
			continue
		}
		local := staged[agent.StagedKey(f)]
		s, err := summarize(h.FS(), h.Path(), local, nil, new(bool))
		if err != nil {
			return err
		}
		if s.CWD != p.CWD {
			return fmt.Errorf("the staged session points at %q, expected %q", s.CWD, p.CWD)
		}
		return nil
	}
	return fmt.Errorf("no transcript was staged")
}

// RemoteControlInSession is Claude Code's own command that turns remote control on.
func (m *Module) RemoteControlInSession() string { return "/remote-control" }

// Resume is `claude [--desktop] --resume <id> [--fork-session] [--remote-control [name]]`.
// It is always interactive (a terminal or Claude desktop), never `claude -p`: from 2.1.341
// a print-mode resume stops with "This session was started with" before continuing
// another account's or API key's session unless given --allow-account-switch (or
// CLAUDE_CODE_DISABLE_ACCOUNT_DIALOG=1), while an interactive one asks the person in
// Claude Code's own "This session belongs to another account" dialog. hopsesh passes
// neither: the person decides there.
func (m *Module) Resume(in agent.Install, key agent.SessionKey, p agent.Placement, o agent.ResumeOptions) agent.Command {
	in.Accounts = m.Spec().Accounts
	argv := []string{"claude"}
	if o.App {
		if err := m.CheckApp(in, key, o); err != nil {
			return agent.Command{}
		}
		if o.AppRunning {
			return agent.Command{Argv: []string{"/usr/bin/open", "-a", in.Desktop, "claude://resume?session=" + string(key.Session)}, Wait: true}
		}
		argv[0] = in.Binary
		argv = append(argv, "--desktop")
	}
	argv = append(argv, "--resume", string(key.Session))
	if o.Fork {
		argv = append(argv, "--fork-session")
	}
	if o.RemoteControl {
		argv = append(argv, "--remote-control")
		if o.Name != "" {
			argv = append(argv, o.Name)
		}
	}
	if o.Prompt != "" {
		argv = append(argv, o.Prompt)
	}
	c := in.ScopeCommand(agent.Command{Argv: argv, Dir: p.CWD, Unset: sessionMarkers, Wait: o.App, TTY: o.App})
	// Unregistered installs have no profile to scope. Preserve native lookup for
	// them too; registered profiles share ProfileEnv with probes and login.
	if in.Profile == nil && in.NativeDefaultRoot != "" && in.Root(home) == in.NativeDefaultRoot {
		c.Unset = append(c.Unset, "CLAUDE_CONFIG_DIR")
	}
	return c
}

// sessionMarkers are variables a Claude Code session sets for the programs it starts. A
// terminal opened from inside one (or a terminal app started from one) passes them on, and
// a resumed session then believes it is a child: with CLAUDE_CODE_CHILD_SESSION it saves
// no transcript at all. A session hopsesh resumes is never anyone's child.
var sessionMarkers = []string{"CLAUDE_CODE_CHILD_SESSION", "CLAUDECODE", "CLAUDE_CODE_SESSION_ID", "CLAUDE_CODE_ENTRYPOINT"}

// record encodes a transcript record with its keys in a fixed order (type first), like
// Claude Code writes them.
func encodeRecord(fields map[string]any) []byte {
	keys := make([]string, 0, len(fields))
	for k := range fields {
		if k != "type" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	keys = append([]string{"type"}, keys...)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		kb, _ := json.Marshal(k)
		vb, _ := marshalNoEscape(fields[k])
		b.Write(kb)
		b.WriteByte(':')
		b.Write(vb)
	}
	b.WriteByte('}')
	return []byte(b.String())
}

func toSlash(p string) string { return strings.ReplaceAll(p, `\`, "/") }

func isNotExist(err error) bool { return errors.Is(err, fs.ErrNotExist) }

// SessionWatchPaths excludes logs, credentials and unrelated caches. Sessions lie directly
// in each project's folder; what is deeper (a session's tool results, a folder someone
// saved there) can be tens of thousands of files.
func (m *Module) SessionWatchPaths(in agent.Install, pa agent.Path) []string {
	root := in.Root(home)
	if root == "" {
		return nil
	}
	return []string{pa.Join(root, "projects", agent.WatchChildren), pa.Join(root, "hopsesh")}
}
