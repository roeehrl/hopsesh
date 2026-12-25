package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/BurntSushi/toml"

	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/peer"
	"github.com/roeehrl/hopsesh/internal/core/profiles"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Account folders hopsesh makes live in ~/.hopsesh/accounts/<agent>/<name> on their
// machine: in plain sight, and apart from hopsesh's state (resetting hopsesh keeps them).

// AccountsDir is where hopsesh makes account folders under a home folder.
func AccountsDir(home string) string { return filepath.Join(home, ".hopsesh", "accounts") }

// folderName is a folder (and command) name for an account name: lower case letters,
// digits and dashes.
func folderName(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
			b.WriteRune(r)
			dash = false
		case !dash && b.Len() > 0:
			b.WriteByte('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// AddAccountOptions are the choices of a new account folder.
type AddAccountOptions struct {
	// Command adds <agent>-<name> (claude-work) to the shell on that machine.
	Command bool `json:"command"`
}

// AddAccount makes a new account folder for an agent on a machine (this one, or one with
// hopsesh running in its login session), ready to sign in. Its sign-in is not touched
// here: AccountSignIn runs it.
func (a *App) AddAccount(ctx context.Context, machine string, id agent.ID, name string, tags []string, o AddAccountOptions) (agent.RuntimeProfile, error) {
	if machine == "" || machine == LocalName() {
		return a.addLocalAccount(ctx, id, name, tags, o)
	}
	c, _, done, err := a.loginPeer(ctx, machine)
	if err != nil {
		return agent.RuntimeProfile{}, err
	}
	defer done()
	var p agent.RuntimeProfile
	if err := c.Call(ctx, peer.MethodAccountAdd, peer.AccountAdd{Agent: id, Name: name, Command: o.Command}, &p); err != nil {
		return p, err
	}
	p.Machine, p.Tags = machine, tags
	return a.accountStore().Register(p)
}

func (a *App) addLocalAccount(ctx context.Context, id agent.ID, name string, tags []string, o AddAccountOptions) (agent.RuntimeProfile, error) {
	name = strings.TrimSpace(name)
	slug := folderName(name)
	if slug == "" || len(name) > 120 || strings.ContainsFunc(name, unicode.IsControl) {
		return agent.RuntimeProfile{}, errors.New("use an account name of 1–120 bytes with a letter or digit")
	}
	tags, err := profiles.Tags(tags)
	if err != nil {
		return agent.RuntimeProfile{}, err
	}
	mod, ok := a.Module(id)
	if !ok || mod.Spec().Accounts == nil {
		return agent.RuntimeProfile{}, errors.New("account folders are for " + a.accountAgents())
	}
	m, err := a.accountMachine(ctx, "")
	if err != nil {
		return agent.RuntimeProfile{}, err
	}
	defer m.Close()
	endpoint, err := m.PrepareIdentity(ctx)
	if err == nil {
		err = m.CommitIdentity(ctx)
	}
	if err != nil {
		return agent.RuntimeProfile{}, err
	}
	root := filepath.Join(AccountsDir(m.Facts.Home), string(id), slug)
	if entries, err := os.ReadDir(root); err == nil && len(entries) > 0 {
		return agent.RuntimeProfile{}, fmt.Errorf("%s exists already; pick another name", root)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return agent.RuntimeProfile{}, err
	}
	spec := mod.Spec().Accounts
	for file, contents := range spec.InitialFiles {
		if err := os.WriteFile(filepath.Join(root, file), []byte(contents), 0o600); err != nil {
			return agent.RuntimeProfile{}, err
		}
	}
	if h, err := m.For(ctx, mod.Spec(), agent.Install{}, nil); err == nil {
		if base, err := mod.Detect(ctx, h); err == nil {
			if err := inherit(base, mod.Spec(), root); err != nil {
				return agent.RuntimeProfile{}, err
			}
		}
	}
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	p := agent.RuntimeProfile{Machine: m.Name, ID: profiles.ID(), Endpoint: endpoint, Agent: id, Name: name, Tags: tags, Root: root, Managed: true}
	prepared := false
	if prep, ok := mod.(agent.AccountPreparer); ok {
		if err := a.prepareAccount(ctx, m, mod, prep, &p); err != nil {
			// The folder is hopsesh's, made just now: nothing of the person's is in it.
			_ = os.RemoveAll(root)
			return agent.RuntimeProfile{}, fmt.Errorf("setting up the %s folder: %w", mod.Spec().Name, err)
		}
		prepared = true
	}
	if o.Command {
		cmd, err := addShellCommand(m.Facts.Home, string(id)+"-"+slug, mod, root)
		if err != nil {
			if prepared {
				// Not registered, so its port would be given again: nobody signed in to it yet.
				_ = os.RemoveAll(root)
			}
			return p, err
		}
		p.Command = cmd
	}
	out, err := a.accountStore().Register(p)
	if err != nil && prepared {
		// Another folder took its port meanwhile (the store checks again), or it could not
		// be registered: it goes, as a folder the module could not set up does.
		if p.Command != "" {
			removeShellCommand(m.Facts.Home, p.Command)
		}
		_ = os.RemoveAll(root)
	}
	return out, err
}

// prepareAccount has the module ready a folder it just made (agent.AccountPreparer), with
// the folder's variables, and records what it set up (OpenCode: its service's port).
func (a *App) prepareAccount(ctx context.Context, m *host.Machine, mod agent.Module, prep agent.AccountPreparer, p *agent.RuntimeProfile) error {
	spec := mod.Spec()
	scoped := spec.PinMain(agent.Install{Agent: spec.ID, Accounts: spec.Accounts, Profile: p}, p.Root)
	h, err := m.For(ctx, spec, scoped, nil)
	if err != nil {
		return err
	}
	in, err := mod.Detect(ctx, h)
	if err != nil {
		return err
	}
	in.Profile = p
	if in.Binary == "" {
		return fmt.Errorf("%w: install %s first", agent.ErrNotInstalled, spec.Name)
	}
	if h, err = m.For(ctx, spec, in, nil); err != nil {
		return err
	}
	var taken []int
	if ps, err := a.Accounts(); err == nil {
		for _, q := range ps {
			if q.Endpoint == p.Endpoint && q.Port != 0 {
				taken = append(taken, q.Port)
			}
		}
	}
	done, err := prep.PrepareAccount(ctx, h, in, agent.AccountPrep{Taken: taken, Free: portFree})
	if err != nil {
		return err
	}
	p.Port = done.Port
	return nil
}

// portFree reports whether nothing listens on a port of this machine: nothing answers on
// its loopback, and the port can be bound there and on every IPv4 address (a test bind
// alone misses a wildcard listener on macOS and Windows, where it may share the port).
func portFree(port int) bool {
	p := strconv.Itoa(port)
	if c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", p), 300*time.Millisecond); err == nil {
		_ = c.Close()
		return false
	}
	for _, host := range []string{"127.0.0.1", "0.0.0.0"} {
		l, err := net.Listen("tcp", net.JoinHostPort(host, p))
		if err != nil {
			return false
		}
		_ = l.Close()
	}
	return true
}

// inherit copies settings (by file) from the default folders (base) to the new account
// folder root: top-level keys of a TOML file, or dot paths into a JSON or JSONC file
// (never a credential, agent.InheritJSON). A file named "{root}/rel" is in that root;
// others are in the main root. Each lands in the same root of the new folder, which must
// be inside it.
func inherit(base agent.Install, spec agent.Spec, root string) error {
	if spec.Accounts == nil {
		return nil
	}
	for file, names := range spec.Accounts.Inherit {
		name, rel := spec.MainRoot().Name, file
		if strings.HasPrefix(file, "{") {
			n, r, ok := strings.Cut(strings.TrimPrefix(file, "{"), "}/")
			if !ok || n == "" || r == "" {
				continue
			}
			name, rel = n, r
		}
		from, to := base.Root(name), spec.ProfileLocate(name, root, runtime.GOOS, func(string) string { return "" })
		if name == spec.MainRoot().Name && from == "" {
			from = base.Main()
		}
		if inside, err := filepath.Rel(root, to); from == "" || !filepath.IsAbs(to) || err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
			continue // the new folder does not hold that root
		}
		src, dst := filepath.Join(from, filepath.FromSlash(rel)), filepath.Join(to, filepath.FromSlash(rel))
		if ext := strings.ToLower(filepath.Ext(rel)); ext == ".json" || ext == ".jsonc" {
			b, err := os.ReadFile(src)
			if err != nil {
				continue // no such file there: the agent's own default
			}
			out, err := agent.InheritJSON(b, names)
			clear(b)
			if err != nil || out == nil {
				continue // not one hopsesh reads, or nothing to copy
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(dst, out, 0o600); err != nil {
				return err
			}
			continue
		}
		var have map[string]any
		if _, err := toml.DecodeFile(src, &have); err != nil {
			continue // no such file there, or not one hopsesh reads: the agent's own default
		}
		pick := map[string]any{}
		for _, n := range names {
			if v, ok := have[n]; ok {
				pick[n] = v
			}
		}
		if len(pick) == 0 {
			continue
		}
		var b bytes.Buffer
		if err := toml.NewEncoder(&b).Encode(pick); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b.Bytes(), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// commandMark is in every shell command hopsesh adds, so it only ever replaces or removes
// its own.
const commandMark = "# Added by hopsesh for an account folder"

// addShellCommand writes a command that runs the agent in root (~/.local/bin/<name>),
// unless a command of that name hopsesh did not add is there.
func addShellCommand(home, name string, mod agent.Module, root string) (string, error) {
	if runtime.GOOS == "windows" {
		return "", errors.New("hopsesh adds account commands on macOS and Linux; on Windows set " + strings.Join(mod.Spec().Accounts.Vars(), " and ") + " yourself")
	}
	path := filepath.Join(home, ".local", "bin", name)
	if b, err := os.ReadFile(path); err == nil && !bytes.Contains(b, []byte(commandMark)) {
		return "", fmt.Errorf("%s exists and is not hopsesh's; rename or remove it first", path)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	spec := mod.Spec()
	var b strings.Builder
	fmt.Fprintf(&b, "#!/bin/sh\n%s (%s). Remove it with hopsesh accounts forget.\n", commandMark, root)
	for _, v := range spec.Accounts.Unset {
		fmt.Fprintf(&b, "unset %s\n", v)
	}
	for _, e := range spec.Accounts.EnvFor(root, agent.PathFor(runtime.GOOS)) {
		k, v, _ := strings.Cut(e, "=")
		fmt.Fprintf(&b, "export %s=%s\n", k, shQuote(v))
	}
	fmt.Fprintf(&b, "exec %s \"$@\"\n", spec.Binaries[0].Name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o755); err != nil {
		return "", err
	}
	return name, nil
}

// removeShellCommand removes a command hopsesh added (and only such a one).
func removeShellCommand(home, name string) {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return
	}
	path := filepath.Join(home, ".local", "bin", name)
	if b, err := os.ReadFile(path); err == nil && bytes.Contains(b, []byte(commandMark)) {
		_ = os.Remove(path)
	}
}

// commandNames are the names hopsesh gives account commands (<agent>-<folder name>).
var commandNames = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,127}$`)

// accountCommandName is the shell command of an account folder: the one it has, else
// <agent>-<its name>.
func accountCommandName(p agent.RuntimeProfile) (string, error) {
	if p.Command != "" {
		return p.Command, nil
	}
	if slug := folderName(p.Name); slug != "" {
		return string(p.Agent) + "-" + slug, nil
	}
	return "", fmt.Errorf("%q has no letters or digits for a command name; rename it first", p.Name)
}

// SetAccountCommand adds, adds again, or (remove) removes the shell command that runs a
// registered account folder's agent in that folder, on the folder's machine: this one, or
// one with hopsesh running in its login session.
func (a *App) SetAccountCommand(ctx context.Context, id string, generation int, remove bool) (agent.RuntimeProfile, error) {
	ps, err := a.Accounts()
	if err != nil {
		return agent.RuntimeProfile{}, err
	}
	i := slices.IndexFunc(ps, func(p agent.RuntimeProfile) bool { return p.ID == id })
	if i < 0 {
		return agent.RuntimeProfile{}, errors.New("account not found")
	}
	p := ps[i]
	if p.Generation != generation {
		return p, errors.New("account changed; refresh and try again")
	}
	if p.Default {
		return p, fmt.Errorf("the default %s folder runs with %s itself; commands are for added folders", p.Agent, p.Agent)
	}
	name, err := accountCommandName(p)
	if err != nil {
		return p, err
	}
	var cmd string
	if endpoint, _ := a.LocalAccountEndpoint(ctx); p.Endpoint == endpoint {
		cmd, err = a.localAccountCommand(p.Agent, p.Root, name, remove)
	} else {
		cmd, err = a.machineAccountCommand(ctx, p, name, remove)
	}
	if err != nil {
		return p, err
	}
	return a.accountStore().SetCommand(id, cmd, generation)
}

func (a *App) machineAccountCommand(ctx context.Context, p agent.RuntimeProfile, name string, remove bool) (string, error) {
	c, hr, done, err := a.loginPeer(ctx, p.Machine)
	if err != nil {
		return "", err
	}
	defer done()
	if !slices.Contains(hr.Features, peer.FeatureAccountCommand) {
		return "", fmt.Errorf("update hopsesh on %s first (Machines › Update hopsesh): %s there can't add or remove account commands", p.Machine, hr.Version)
	}
	var r peer.AccountCommandReply
	err = c.Call(ctx, peer.MethodAccountCommand, peer.AccountCommand{Agent: p.Agent, Root: p.Root, Name: name, Remove: remove}, &r)
	return r.Command, err
}

// localAccountCommand adds (or removes) the shell command name on this machine, which
// runs agent id in the account folder root. It returns the command there afterwards.
func (a *App) localAccountCommand(id agent.ID, root, name string, remove bool) (string, error) {
	mod, ok := a.Module(id)
	if !ok || mod.Spec().Accounts == nil {
		return "", errors.New("account folders are for " + a.accountAgents())
	}
	if !commandNames.MatchString(name) || !strings.HasPrefix(name, string(id)+"-") {
		return "", fmt.Errorf("%q is not an account command name", name)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if remove {
		path := filepath.Join(home, ".local", "bin", name)
		if b, err := os.ReadFile(path); err == nil && !bytes.Contains(b, []byte(commandMark)) {
			return "", fmt.Errorf("%s is not hopsesh's; left it", path)
		}
		removeShellCommand(home, name)
		return "", nil
	}
	if !filepath.IsAbs(root) {
		return "", errors.New("the account folder must be an absolute path")
	}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return "", fmt.Errorf("the account folder %s is not there", root)
	}
	return addShellCommand(home, name, mod, root)
}

// CommandMissing reports whether an account folder on this machine records a shell
// command that is not there, or is no longer hopsesh's (a restore without ~/.local/bin).
func (a *App) CommandMissing(ctx context.Context, p agent.RuntimeProfile) bool {
	if p.Command == "" || runtime.GOOS == "windows" {
		return false
	}
	if endpoint, _ := a.LocalAccountEndpoint(ctx); p.Endpoint != endpoint {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	b, err := os.ReadFile(filepath.Join(home, ".local", "bin", p.Command))
	return err != nil || !bytes.Contains(b, []byte(commandMark))
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// FolderMove is one account folder hopsesh keeps in its state folder, and where it goes.
type FolderMove struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Agent agent.ID `json:"agent"`
	From  string   `json:"from"`
	To    string   `json:"to"`
}

// FoldersToMove are the account folders on this machine still in hopsesh's state folder,
// where resetting hopsesh would delete them.
func (a *App) FoldersToMove() ([]FolderMove, error) {
	ps, err := a.Accounts()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	endpoint, _ := a.LocalAccountEndpoint(context.Background())
	state := filepath.Clean(a.StateDir) + string(filepath.Separator)
	var out []FolderMove
	taken := map[string]bool{}
	for _, p := range ps {
		if !p.Managed || p.Endpoint != endpoint || !strings.HasPrefix(filepath.Clean(p.Root)+string(filepath.Separator), state) {
			continue
		}
		base := folderName(p.Name)
		if base == "" {
			base = "account"
		}
		to := filepath.Join(AccountsDir(home), string(p.Agent), base)
		for i := 2; taken[to] || exists(to); i++ {
			to = filepath.Join(AccountsDir(home), string(p.Agent), fmt.Sprintf("%s-%d", base, i))
		}
		taken[to] = true
		out = append(out, FolderMove{ID: p.ID, Name: p.Name, Agent: p.Agent, From: p.Root, To: to})
	}
	return out, nil
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

// MoveFolders moves the account folders FoldersToMove names, after the user confirmed.
// Their sessions and sign-ins move with them; their ids stay.
func (a *App) MoveFolders() ([]FolderMove, error) {
	moves, err := a.FoldersToMove()
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	commands := map[string]agent.RuntimeProfile{}
	if ps, err := a.Accounts(); err == nil {
		for _, p := range ps {
			if p.Command != "" {
				commands[p.ID] = p
			}
		}
	}
	var done []FolderMove
	for _, mv := range moves {
		if err := os.MkdirAll(filepath.Dir(mv.To), 0o700); err != nil {
			return done, err
		}
		if err := os.Rename(mv.From, mv.To); err != nil {
			return done, fmt.Errorf("moving %s: %w", mv.Name, err)
		}
		to := mv.To
		if real, err := filepath.EvalSymlinks(to); err == nil {
			to = real
		}
		if err := a.accountStore().Relocate(mv.ID, mv.From, to); err != nil {
			_ = os.Rename(mv.To, mv.From)
			return done, err
		}
		mv.To = to
		// Its command ran the agent in the old folder: it now runs it in the new one.
		if p, ok := commands[mv.ID]; ok {
			if mod, ok := a.Module(p.Agent); ok && mod.Spec().Accounts != nil {
				if _, err := addShellCommand(home, p.Command, mod, to); err != nil {
					return append(done, mv), fmt.Errorf("moved %s, but its %s command still runs the old folder: %w", mv.Name, p.Command, err)
				}
			}
		}
		done = append(done, mv)
	}
	return done, nil
}

// discoverManagedAccountFolders auto-registers existing directories under
// ~/.hopsesh/accounts/<agent>/<name> for the current endpoint unless explicitly forgotten.
func (a *App) discoverManagedAccountFolders(ctx context.Context, m *host.Machine, fsys host.FS, endpoint string, mod agent.Module, base agent.Install, ps []agent.RuntimeProfile) (bool, error) {
	if m.Facts.Home == "" || mod.Spec().Accounts == nil {
		return false, nil
	}
	dir := m.Path().Join(m.Facts.Home, ".hopsesh", "accounts", string(base.Agent))
	entries, err := fsys.ReadDir(dir)
	if err != nil {
		return false, nil
	}
	forgotten, _ := a.accountStore().Forgotten()
	takenNames := map[string]bool{}
	takenPorts := map[int]bool{}
	for _, p := range ps {
		if p.Endpoint != endpoint {
			continue
		}
		if p.Port != 0 {
			takenPorts[p.Port] = true
		}
		if p.Agent == base.Agent {
			takenNames[p.Name] = true
		}
	}
	added := false
	for _, ent := range entries {
		// "<folder>.lock" is a lock taken on an account folder, not an account.
		if !ent.IsDir() || strings.HasPrefix(ent.Name(), ".") || strings.HasSuffix(ent.Name(), ".lock") {
			continue
		}
		cand, err := fsys.RealPath(m.Path().Join(dir, ent.Name()))
		if err != nil {
			continue
		}
		cand = m.Path().Clean(cand)
		if base.Main() != "" && rootsEqual(m, fsys, base.Main(), cand) {
			continue
		}
		already := false
		for _, p := range ps {
			if p.Endpoint == endpoint && p.Agent == base.Agent && rootsEqual(m, fsys, p.Root, cand) {
				already = true
				break
			}
		}
		if already {
			continue
		}
		rid := profiles.RootID(endpoint, base.Agent, cand)
		if forgotten[rid] {
			continue
		}
		name := ent.Name()
		var tags []string
		var port int
		for _, p := range ps {
			if p.Endpoint != endpoint && p.Agent == base.Agent && p.Root == cand {
				name = p.Name
				tags = slices.Clone(p.Tags)
				if p.Port != 0 && !takenPorts[p.Port] {
					port = p.Port
				}
				break
			}
		}
		if takenNames[name] {
			baseName := name
			for n := 2; ; n++ {
				if alt := fmt.Sprintf("%s %d", baseName, n); !takenNames[alt] {
					name = alt
					break
				}
			}
		}
		takenNames[name] = true
		if port != 0 {
			takenPorts[port] = true
		}
		cmd := ""
		if m.Facts.OS != "windows" {
			if slug := folderName(ent.Name()); slug != "" {
				cmdName := string(base.Agent) + "-" + slug
				if b, err := fsys.ReadFile(m.Path().Join(m.Facts.Home, ".local", "bin", cmdName), 16<<10); err == nil && bytes.Contains(b, []byte(commandMark)) {
					cmd = cmdName
				}
			}
		}
		if _, err := a.accountStore().Register(agent.RuntimeProfile{
			Machine:  m.Name,
			ID:       rid,
			Endpoint: endpoint,
			Agent:    base.Agent,
			Name:     name,
			Tags:     tags,
			Root:     cand,
			Managed:  true,
			Command:  cmd,
			Port:     port,
		}); err == nil {
			added = true
		}
	}
	return added, nil
}
