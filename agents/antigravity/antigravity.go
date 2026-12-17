// Package antigravity is the module for Google Antigravity: its CLI, agy, and its desktop
// app. Both keep conversations in stores side by side in ~/.gemini (antigravity-cli/,
// antigravity/, and antigravity-ide/ for the IDE), one SQLite database per conversation
// whose steps are protobuf messages. hopsesh reads them through the Host's SQL, from an
// allowlist of tables, and decodes the steps with a partial schema of its own (package
// pb). It never runs agy to read: every agy start writes to ~/.gemini.
//
// Conversations are listed, previewed, renamed (the annotation agy reads titles from),
// probed for live use and sized, and moved between machines with their subagents' and
// their brain/ files (move.go, install.go): hopsesh carries a conversation's rows in a
// file of its own, rewritten for the target, and makes the target's database from it,
// never writing one agy has. A conversation's anchor, for the lineage hopsesh keeps, is
// that file's place, {gemini}/hopsesh/antigravity/sessions/<id>.jsonl. Subagents'
// conversations belong to the conversation that started them: they are counted, not
// listed, and move with it.
package antigravity

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Module is the Antigravity module.
type Module struct {
	mu sync.Mutex
	// trajectories are, for each copy kept beside the original being rewritten (by its
	// new id), the old trajectory ids of its family and their new ones: learnt from the
	// root's conversation file, which PlanMove places first, for the files after it.
	trajectories map[agent.SessionID]map[string]string
	// stores records the source store folder name learnt from each copy's root
	// conversation file during RewriteFile, so shared notes and other store-neutral files
	// can still map store paths when switching between CLI and app stores.
	stores map[agent.SessionID]string
}

// New returns the module.
func New() *Module { return &Module{} }

var (
	_ agent.Module               = (*Module)(nil)
	_ agent.StoreSelector        = (*Module)(nil)
	_ agent.VirtualSessions      = (*Module)(nil)
	_ agent.SessionStamper       = (*Module)(nil)
	_ agent.Previewer            = (*Module)(nil)
	_ agent.Renamer              = (*Module)(nil)
	_ agent.LiveDetector         = (*Module)(nil)
	_ agent.ContextSizer         = (*Module)(nil)
	_ agent.SessionWatchProvider = (*Module)(nil)
	_ agent.HostResumer          = (*Module)(nil)
	_ agent.Reader               = (*Module)(nil)
	_ agent.GraphDiscoverer      = (*Module)(nil)
	_ agent.GraphReader          = (*Module)(nil)
	_ agent.GraphWriter          = (*Module)(nil)
	_ agent.PostTransferAdvisor  = (*Module)(nil)
)

// VirtualSessions marks Antigravity's conversations as databases, each one's size a count
// of messages (prompts and replies).
func (*Module) VirtualSessions() {}

// Detect resolves the gemini folder and, on a Mac, the desktop app. Antigravity is
// present when one of its stores is there: ~/.gemini alone is Gemini CLI's too.
func (m *Module) Detect(_ context.Context, h agent.Host) (agent.Install, error) {
	in := agent.DefaultInstall(m.Spec(), h)
	in.Present = false
	for _, s := range stores(h, in) {
		if fi, err := h.FS().Stat(s.Dir); err == nil && fi.IsDir() {
			in.Present = true
			break
		}
	}
	if root, home := in.Root(rootGemini), h.Facts().Home; root != "" && home != "" && h.Facts().Env[envGeminiDir] == "" &&
		root == h.Path().Join(home, ".gemini") {
		in.NativeDefaultRoot = root
	}
	detectDesktop(h, &in)
	return in, nil
}

// bundleID is the desktop app's bundle identifier.
const bundleID = "com.google.antigravity"

var (
	plistVersion = regexp.MustCompile(`<key>CFBundleShortVersionString</key>\s*<string>([^<]+)</string>`)
	plistID      = regexp.MustCompile(`<key>CFBundleIdentifier</key>\s*<string>` + regexp.QuoteMeta(bundleID) + `</string>`)
)

// detectDesktop finds the desktop app on a Mac by its bundle's public metadata. Its
// conversations are in its own store, beside agy's.
func detectDesktop(h agent.Host, in *agent.Install) {
	in.OS = h.Facts().OS
	if in.OS != "darwin" {
		return
	}
	for _, app := range desktopApps {
		if !strings.HasPrefix(app, "~/") && !agent.SystemPrograms() {
			continue // a test: never this machine's real desktop app
		}
		app = agent.Expand(app, h.Facts().Home, nil, h.Path())
		plist, err := h.FS().ReadFile(h.Path().Join(app, "Contents", "Info.plist"), 1<<20)
		if err != nil || !plistID.Match(plist) {
			continue
		}
		in.Desktop = app
		if v := plistVersion.FindSubmatch(plist); len(v) == 2 {
			in.DesktopVersion = strings.TrimSpace(string(v[1]))
		}
		return
	}
}

// versionGate refuses an agy older than 1.5 and an app older than 2.40 (decision D9),
// unless the other one is new enough: they share nothing but the gemini folder, and each
// conversation's format is checked on its own. A version that cannot be told is not
// refused.
func versionGate(in agent.Install) error {
	switch {
	case in.Version != "" && agent.VersionAtLeast(in.Version, minVersion),
		in.DesktopVersion != "" && agent.VersionAtLeast(in.DesktopVersion, minAppVersion):
		return nil
	case in.Version != "":
		return &agent.VersionError{Agent: id, Have: in.Version, Blocking: true}
	case in.DesktopVersion != "":
		return &agent.VersionError{Agent: id, Have: "app " + in.DesktopVersion, Blocking: true}
	}
	return nil
}

// Resume is `agy -r <id>`, run in the conversation's folder; a gemini folder other than
// ~/.gemini is passed with --gemini_dir. agy takes no first message with -r, so a prompt
// is not passed. The desktop app cannot be asked to open a conversation yet: an app
// resume is no command.
func (m *Module) Resume(in agent.Install, key agent.SessionKey, p agent.Placement, o agent.ResumeOptions) agent.Command {
	if o.App || o.Fork || p.TargetStore == storeApp {
		return agent.Command{}
	}
	argv := []string{binName}
	if root := in.Root(rootGemini); root != "" && root != in.NativeDefaultRoot {
		argv = append(argv, "--gemini_dir="+root)
	}
	argv = append(argv, "-r", string(key.Session))
	return in.ScopeCommand(agent.Command{Argv: argv, Dir: p.CWD})
}

// ResumeOn is Resume for a conversation agy can open: one in its own store. The app's and
// the IDE's are opened there. The app registers the scheme antigravity (CFBundleURLSchemes),
// but its links (2.40) open its home with a prompt (antigravity://open?prompt=…), a plugin
// page or a sign-in's return, never a given conversation (V9): there is no link to resume
// one with.
func (m *Module) ResumeOn(_ context.Context, h agent.Host, in agent.Install, key agent.SessionKey, p agent.Placement, o agent.ResumeOptions) (agent.Command, error) {
	if o.App {
		return agent.Command{}, fmt.Errorf("%w: hopsesh cannot open a conversation in the Antigravity app: the app has no link that opens one", agent.ErrUnsupported)
	}
	if o.Fork {
		return agent.Command{}, fmt.Errorf("%w: agy cannot fork a conversation", agent.ErrUnsupported)
	}
	s, err := locate(h, in, key.Session)
	if err != nil {
		return agent.Command{}, err
	}
	if s.Kind != "" {
		return agent.Command{}, fmt.Errorf("%w: this conversation is the Antigravity %s's: open it there (the app has no link that opens a conversation)", agent.ErrUnsupported, s.Kind)
	}
	return m.Resume(in, key, p, o), nil
}

// SessionStamp is a conversation's step count, last step, payload bytes and statuses: a
// step added, or one that changes (a reply streaming in), changes it.
func (m *Module) SessionStamp(ctx context.Context, h agent.Host, in agent.Install, sid agent.SessionID) (agent.SessionStamp, error) {
	s, err := locate(h, in, sid)
	if err != nil {
		return "", err
	}
	c, err := readConv(ctx, h, s.db(h, string(sid)))
	if err != nil {
		return "", err
	}
	return c.stamp(), nil
}

// SessionWatchPaths are each store's conversations, annotations, presence locks and
// summaries cache, and hopsesh's own folder: not agy's logs or caches.
func (m *Module) SessionWatchPaths(in agent.Install, pa agent.Path) []string {
	root := in.Root(rootGemini)
	if root == "" {
		return nil
	}
	var out []string
	for _, s := range storeDirs {
		dir := pa.Join(root, s.name)
		out = append(out, pa.Join(dir, "conversations"), pa.Join(dir, "annotations"), pa.Join(dir, "presence"),
			pa.Join(dir, "conversation_summaries.db"), pa.Join(dir, "conversation_summaries.db-wal"))
	}
	return append(out, pa.Join(root, "hopsesh", string(id)))
}

// anchorOf is a conversation's anchor: where its lineage sits.
func anchorOf(h agent.Host, in agent.Install, sid agent.SessionID) string {
	return h.Path().Join(in.Root(rootGemini), agent.AnchorRel(id, sid))
}
