package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/profiles"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func (a *App) Accounts() ([]agent.RuntimeProfile, error) {
	ps, err := a.accountStore().List()
	return matchByEmail(ps), err
}

// matchByEmail gives a login known only by its email (Codex keeping its sign-in in the
// keyring, where hopsesh reads no IDs) the account of a verified login with the same
// email, on any machine: the key its sessions record as their creator.
func matchByEmail(ps []agent.RuntimeProfile) []agent.RuntimeProfile {
	verified := map[string]*agent.Account{}
	for _, p := range ps {
		if acct := p.Account; acct != nil && acct.Confidence == "verified" && acct.Email != "" && acct.Key != "" {
			verified[string(p.Agent)+"\x00"+strings.ToLower(acct.Email)] = acct
		}
	}
	for i := range ps {
		acct := ps[i].Account
		if acct == nil || acct.Confidence != "limited" || acct.Email == "" || !strings.HasPrefix(acct.Key, "chatgpt:") {
			continue
		}
		if v := verified[string(ps[i].Agent)+"\x00"+strings.ToLower(acct.Email)]; v != nil {
			c := *acct
			c.Key, c.Person, c.Confidence = v.Key, v.Person, "email"
			ps[i].Account = &c
		}
	}
	return ps
}
func (a *App) accountStore() profiles.Store { return profiles.Store{Dir: a.StateDir} }
func (a *App) EditAccount(id, name string, tags []string, generation int) error {
	return a.accountStore().Edit(id, name, tags, generation)
}
func (a *App) ForgetAccount(id string, generation int) error {
	ps, _ := a.Accounts()
	if err := a.accountStore().Forget(id, generation); err != nil {
		return err
	}
	// Its shell command goes with it (its folder and sign-in stay): here, or through
	// hopsesh on its machine when that one is reached (otherwise it stays there).
	endpoint, _ := a.LocalAccountEndpoint(context.Background())
	home, _ := os.UserHomeDir()
	for _, p := range ps {
		if p.ID != id || p.Command == "" {
			continue
		}
		if p.Endpoint == endpoint {
			if home != "" {
				removeShellCommand(home, p.Command)
			}
		} else if p.Machine != "" {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_, _ = a.machineAccountCommand(ctx, p, p.Command, true)
			cancel()
		}
	}
	return nil
}

// RegisterAccount adopts a known root, or creates an empty private root on this machine.
// Authentication is a separate explicit vendor CLI action. No credentials are copied.
func (a *App) RegisterAccount(ctx context.Context, machine string, id agent.ID, name, root string, tags []string) (agent.RuntimeProfile, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 120 || strings.ContainsFunc(name, unicode.IsControl) {
		return agent.RuntimeProfile{}, errors.New("use an account name of 1–120 bytes without control characters")
	}
	var err error
	tags, err = profiles.Tags(tags)
	if err != nil {
		return agent.RuntimeProfile{}, err
	}
	m, err := a.accountMachine(ctx, machine)
	if err != nil {
		return agent.RuntimeProfile{}, err
	}
	defer m.Close()
	mod, ok := a.Module(id)
	if !ok || mod.Spec().Accounts == nil {
		return agent.RuntimeProfile{}, errors.New("account profiles support " + a.accountAgents())
	}
	endpoint, err := m.PrepareIdentity(ctx)
	if err != nil {
		return agent.RuntimeProfile{}, err
	}
	if err = m.CommitIdentity(ctx); err != nil {
		return agent.RuntimeProfile{}, err
	}
	p := agent.RuntimeProfile{Machine: m.Name, ID: profiles.ID(), Endpoint: endpoint, Agent: id, Name: name, Tags: tags}
	if root == "" {
		m.Close()
		return a.AddAccount(ctx, machine, id, name, tags, AddAccountOptions{})
	}
	if !m.Path().IsAbs(root) {
		return p, errors.New("account root must be an absolute path on the selected machine")
	}
	fsys, err := m.FS(ctx)
	if err != nil {
		return p, err
	}
	root, err = fsys.RealPath(root)
	if err != nil {
		return p, fmt.Errorf("account root: %w", err)
	}
	st, err := fsys.Stat(root)
	if err != nil {
		return p, err
	}
	if !st.IsDir() {
		return p, errors.New("account root must be a directory")
	}
	p.Root = m.Path().Clean(root)
	existing, err := a.Accounts()
	if err != nil {
		return p, err
	}
	if !m.Local {
		if err = a.discoverRemoteProfiles(ctx, m, endpoint, id, existing); err != nil {
			return p, err
		}
		existing, err = a.Accounts()
		if err != nil {
			return p, err
		}
		for _, old := range existing {
			if old.Endpoint == endpoint && old.Agent == id && rootsEqual(m, fsys, old.Root, p.Root) {
				if err = a.EditAccount(old.ID, name, tags, old.Generation); err != nil {
					return p, err
				}
				updated, e := a.Accounts()
				if e != nil {
					return p, e
				}
				for _, v := range updated {
					if v.ID == old.ID {
						return v, nil
					}
				}
			}
		}
		h, e := m.For(ctx, mod.Spec(), agent.Install{}, nil)
		if e != nil {
			return p, e
		}
		base, e := mod.Detect(ctx, h)
		if e != nil {
			return p, e
		}
		if !rootsEqual(m, fsys, base.Main(), p.Root) {
			return p, errors.New("register this custom root with hopsesh accounts add --root on its machine first, then scan accounts here")
		}
		p.ID = profiles.RootID(endpoint, id, p.Root)
		p.Default = true
	}
	for _, old := range existing {
		if old.Endpoint == endpoint && old.Agent == id && rootsEqual(m, fsys, old.Root, p.Root) {
			return p, fmt.Errorf("this root is already registered as %q", old.Name)
		}
	}
	return a.accountStore().Register(p)
}
func (a *App) accountMachine(ctx context.Context, name string) (*host.Machine, error) {
	if name == "" || name == "local" || name == LocalName() {
		return &host.Machine{Name: LocalName(), Local: true, Facts: host.ProbeLocalFast(ctx, a.Specs()), Log: a.Log}, nil
	}
	h := a.Cfg.FindHost(name)
	if h == nil || !h.Allowed {
		return nil, errors.New("machine is not allowed")
	}
	return a.Connect(ctx, *h)
}

// profileInstalls discovers only the module's known default and registered roots.
// Remote discovery never initializes an endpoint or creates a root.
func (a *App) profileInstalls(ctx context.Context, m *host.Machine, mod agent.Module, base agent.Install, force bool, deferIdentity ...bool) ([]agent.Install, error) {
	if mod.Spec().Accounts == nil {
		return []agent.Install{base}, nil
	}
	endpoint, err := m.ReadIdentity(ctx)
	if err != nil {
		return nil, err
	}
	if endpoint == "" && m.Local {
		endpoint, err = m.PrepareIdentity(ctx)
		if err == nil {
			err = m.CommitIdentity(ctx)
		}
		if err != nil {
			return nil, err
		}
	}
	if endpoint == "" {
		return []agent.Install{base}, nil
	}
	fsys, err := m.FS(ctx)
	if err != nil {
		return nil, err
	}
	ps, err := a.Accounts()
	if err != nil {
		return nil, err
	}
	if !m.Local {
		if err = a.discoverRemoteProfiles(ctx, m, endpoint, base.Agent, ps); err != nil {
			return nil, err
		}
		ps, err = a.Accounts()
		if err != nil {
			return nil, err
		}
	}
	root := base.Main()
	if base.Present && root != "" {
		root, err = fsys.RealPath(root)
		if err != nil {
			return nil, err
		}
		root = m.Path().Clean(root)
		found := false
		for _, p := range ps {
			if p.Endpoint == endpoint && p.Agent == base.Agent && rootsEqual(m, fsys, p.Root, root) {
				found = true
			}
		}
		if !found {
			p := agent.RuntimeProfile{Machine: m.Name, ID: profiles.RootID(endpoint, base.Agent, root), Endpoint: endpoint, Agent: base.Agent, Name: mod.Spec().Name + " default", Root: root, Default: true}
			// Another front end can discover the same root concurrently. Re-read after registration.
			_, regErr := a.accountStore().Register(p)
			ps, err = a.Accounts()
			if err != nil {
				return nil, err
			}
			found = false
			for _, q := range ps {
				if q.ID == p.ID {
					found = true
				}
			}
			if !found && regErr != nil {
				return nil, regErr
			}
		}
	}
	if added, err := a.discoverManagedAccountFolders(ctx, m, fsys, endpoint, mod, base, ps); err != nil {
		return nil, err
	} else if added {
		ps, err = a.Accounts()
		if err != nil {
			return nil, err
		}
	}

	defaultID := ""
	if base.Present {
		for _, p := range ps {
			if p.Endpoint == endpoint && p.Agent == base.Agent && rootsEqual(m, fsys, p.Root, root) {
				defaultID = p.ID
				break
			}
		}
	}
	autoName := mod.Spec().Name + " default"
	// A hopsesh run inside a session of an added folder has that folder in its environment
	// (CLAUDE_CONFIG_DIR). It is the default for this process only: saved, it and the app
	// would keep overwriting each other's.
	ownDefault := m.Local && a.sessionDefault(m, mod.Spec(), endpoint, defaultID, ps)
	needsDefaultUpdate := false
	for _, p := range ps {
		if ownDefault {
			break
		}
		if p.Endpoint == endpoint && p.Agent == base.Agent && (p.Default != (p.ID == defaultID) || p.ID != defaultID && p.Name == autoName) {
			needsDefaultUpdate = true
		}
	}
	if needsDefaultUpdate {
		if err = a.accountStore().SetDefault(endpoint, base.Agent, defaultID, autoName); err != nil {
			return nil, err
		}
		ps, err = a.Accounts()
		if err != nil {
			return nil, err
		}
	}
	out := []agent.Install{}
	for _, p := range ps {
		if p.Endpoint != endpoint || p.Agent != base.Agent {
			continue
		}
		if ownDefault {
			p.Default = p.ID == defaultID
		}
		scoped := base
		scoped.Accounts = mod.Spec().Accounts
		scoped.Profile = &p
		scoped = mod.Spec().PinMain(scoped, p.Root)
		// Detect recomputes derived roots against the pinned environment.
		h, e := m.For(ctx, mod.Spec(), scoped, nil)
		if e != nil {
			return nil, e
		}
		in, e := mod.Detect(ctx, h)
		if e != nil {
			return nil, e
		}
		in.Profile = &p
		canonical, e := fsys.RealPath(p.Root)
		if e != nil || m.Path().Clean(canonical) != p.Root {
			in.Present = false
			p.Error = "Account root is missing or its symbolic link changed; re-register it"
			if fresh, e := a.accountStore().Observe(p.ID, nil, p.Error); e == nil {
				fresh.Default = p.Default
				p = fresh
				in.Profile = &p
			}
			out = append(out, in)
			continue
		}
		ownerRecent := !m.Local && p.IdentitySource == "owner" && p.Account != nil && !p.CheckedAt.IsZero() && recentAccountObservation(p.CheckedAt)
		if ap, ok := mod.(agent.AccountProber); ok && !ownerRecent && !(len(deferIdentity) > 0 && deferIdentity[0]) && (force || p.CheckedAt.IsZero() || time.Since(p.CheckedAt) > 5*time.Minute) {
			ch, e := m.For(ctx, mod.Spec(), in, nil)
			var acct agent.Account
			if e == nil && in.Binary == "" {
				e = fmt.Errorf("%w: %s is not installed here (neither its CLI nor a desktop app that bundles it); install it to check sign-in", agent.ErrNotInstalled, mod.Spec().Name)
			}
			if e == nil {
				acct, e = ap.Account(ctx, ch, in)
			}
			e = accountProbeVisibility(m, acct, e)
			problem := ""
			var observed *agent.Account
			if e != nil {
				problem = e.Error()
			} else {
				observed = &acct
			}
			source := "ssh"
			if m.Local {
				source = "local"
			}
			fresh, e := a.accountStore().ObserveFrom(p.ID, observed, problem, source)
			if e != nil {
				return nil, e
			}
			fresh.Default = p.Default
			in.Profile = &fresh
		}
		out = append(out, in)
	}
	if len(out) == 0 {
		return []agent.Install{base}, nil
	}
	return out, nil
}

// sessionDefault reports that this process's environment names selected, an account folder
// added beside the machine's own default, as an agent's session (or its folder's command)
// passes on to what it runs.
func (a *App) sessionDefault(m *host.Machine, spec agent.Spec, endpoint, selected string, ps []agent.RuntimeProfile) bool {
	if selected == "" || !slices.ContainsFunc(spec.Accounts.Vars(), func(k string) bool { return m.Facts.Env[k] != "" }) {
		return false
	}
	added, other := false, false
	for _, p := range ps {
		if p.Endpoint != endpoint || p.Agent != spec.ID {
			continue
		}
		if p.ID == selected {
			added = p.Managed || !p.Default
		} else if p.Default {
			other = true
		}
	}
	return added && other
}

// AccountLogin returns a vendor-owned login command; callers explicitly run it in a
// terminal. Desktop deep links are not used because they cannot select this profile.
// AccountLogin is the sign-in command of an account folder on this machine. elsewhere:
// the person signs in from another machine's browser (a link and a code are printed).
func (a *App) AccountLogin(ctx context.Context, id string, elsewhere ...bool) (agent.Command, error) {
	ps, err := a.Accounts()
	if err != nil {
		return agent.Command{}, err
	}
	m, err := a.accountMachine(ctx, "")
	if err != nil {
		return agent.Command{}, err
	}
	defer m.Close()
	endpoint, err := m.ReadIdentity(ctx)
	if err != nil {
		return agent.Command{}, err
	}
	for _, p := range ps {
		if p.ID != id {
			continue
		}
		if p.Endpoint != endpoint {
			return agent.Command{}, errors.New("sign in on the account's machine using hopsesh accounts login " + id)
		}
		mod, ok := a.Module(p.Agent)
		if !ok {
			return agent.Command{}, errors.New("agent is disabled")
		}
		// Detect against the original machine environment before pinning the root,
		// so login shares the module's verified native-default launch policy.
		h, e := m.For(ctx, mod.Spec(), agent.Install{}, nil)
		if e != nil {
			return agent.Command{}, e
		}
		in, e := mod.Detect(ctx, h)
		if e != nil {
			return agent.Command{}, e
		}
		in.Accounts = mod.Spec().Accounts
		in.Profile = &p
		in = mod.Spec().PinMain(in, p.Root)
		if in.Binary == "" {
			return agent.Command{}, fmt.Errorf("install %s first", mod.Spec().Name)
		}
		fsys, e := m.FS(ctx)
		if e != nil {
			return agent.Command{}, e
		}
		canonical, e := fsys.RealPath(p.Root)
		if e != nil || m.Path().Clean(canonical) != p.Root {
			return agent.Command{}, errors.New("account root changed; register it again")
		}
		if in.Accounts == nil {
			return agent.Command{}, errors.New("agent does not support isolated accounts")
		}
		login := in.Accounts.Login
		if len(elsewhere) > 0 && elsewhere[0] && len(in.Accounts.LoginElsewhere) > 0 {
			login = in.Accounts.LoginElsewhere
		}
		args := append([]string{in.Binary}, login...)
		return in.ScopeCommand(agent.Command{Argv: args, Dir: m.Facts.Home}), nil
	}
	return agent.Command{}, errors.New("account not found")
}

// checkAccountRegistration prevents a cached GUI/TUI plan from using an edited or
// removed root. Public auth metadata is checked again by the move engine before writes.
func (a *App) checkAccountRegistration(in agent.Install) error {
	if in.Profile == nil {
		return nil
	}
	ps, err := a.Accounts()
	if err != nil {
		return err
	}
	for _, p := range ps {
		if p.ID != in.Profile.ID {
			continue
		}
		// Not Generation: new tags, a command, or another folder becoming the default
		// change nothing a plan relies on. Its name does: the plan was approved by it.
		if p.Name != in.Profile.Name || p.Root != in.Profile.Root || p.Binding != in.Profile.Binding {
			return fmt.Errorf("account %q changed; scan and plan again", p.Name)
		}
		return nil
	}
	return errors.New("account was removed; scan and plan again")
}

func (a *App) discoverRemoteProfiles(ctx context.Context, m *host.Machine, endpoint string, id agent.ID, known []agent.RuntimeProfile) error {
	pa := m.Path()
	dir := m.Facts.Env["HOPSESH_STATE_DIR"]
	if dir == "" {
		if m.Facts.OS == "windows" && m.Facts.Env["LOCALAPPDATA"] != "" {
			dir = pa.Join(m.Facts.Env["LOCALAPPDATA"], "hopsesh")
		} else if m.Facts.Env["XDG_STATE_HOME"] != "" {
			dir = pa.Join(m.Facts.Env["XDG_STATE_HOME"], "hopsesh")
		} else {
			dir = pa.Join(m.Facts.Home, ".local", "state", "hopsesh")
		}
	}
	fsys, err := m.FS(ctx)
	if err != nil {
		return err
	}
	b, err := fsys.ReadFile(pa.Join(dir, "accounts.json"), 1<<20)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("remote account registry: %w", err)
	}
	ps, err := profiles.DecodeRegistrations(b)
	if err != nil {
		return err
	}
	return a.importRemoteProfiles(ctx, m, endpoint, id, known, ps)
}

// importRemoteProfiles takes the account folders a machine's own hopsesh registered, and
// what it last observed of their sign-ins, into this machine's registry.
func (a *App) importRemoteProfiles(ctx context.Context, m *host.Machine, endpoint string, id agent.ID, known, ps []agent.RuntimeProfile) error {
	pa := m.Path()
	fsys, err := m.FS(ctx)
	if err != nil {
		return err
	}
	for _, p := range ps {
		if p.Endpoint != endpoint || p.Agent != id || !pa.IsAbs(p.Root) {
			continue
		}
		root, err := fsys.RealPath(p.Root)
		if err != nil {
			continue
		}
		p.Root = pa.Clean(root)
		p.Machine = m.Name
		found := false
		for _, k := range known {
			if k.Endpoint == endpoint && k.Agent == id && rootsEqual(m, fsys, k.Root, p.Root) {
				p.Root = k.Root
				if err := a.accountStore().ImportObservation(k.ID, p); err != nil {
					return err
				}
				found = true
				break
			}
		}
		if found {
			continue
		}
		if _, err = a.accountStore().Register(p); err != nil {
			return err
		}
	}
	return nil
}

func rootsEqual(m *host.Machine, fsys host.FS, a, b string) bool {
	if a == b {
		return true
	}
	if m.Facts.OS == "windows" || m.Facts.OS == "darwin" {
		if strings.EqualFold(a, b) {
			return true
		}
	}
	if m.Local {
		ai, ae := fsys.Stat(a)
		bi, be := fsys.Stat(b)
		return ae == nil && be == nil && os.SameFile(ai, bi)
	}
	return false
}

// LocalAccountEndpoint reads identity without launching an agent or contacting peers.
func (a *App) LocalAccountEndpoint(ctx context.Context) (string, error) {
	home, _ := os.UserHomeDir()
	m := &host.Machine{Local: true, Name: LocalName(), Facts: host.Facts{Home: home, OS: runtime.GOOS, Env: map[string]string{"HOPSESH_CONFIG_DIR": os.Getenv("HOPSESH_CONFIG_DIR")}}}
	return m.ReadIdentity(ctx)
}

// RefreshAccount probes exactly one registered profile and preserves the last known
// account when the check fails. It never reads credential files or copies logins.
func (a *App) RefreshAccount(ctx context.Context, id string) (agent.RuntimeProfile, error) {
	ps, err := a.Accounts()
	if err != nil {
		return agent.RuntimeProfile{}, err
	}
	for _, p := range ps {
		if p.ID != id {
			continue
		}
		source := "ssh"
		if p.Machine == "" || p.Machine == "local" || p.Machine == LocalName() {
			source = "local"
		}
		failed := func(problem error) (agent.RuntimeProfile, error) {
			fresh, saveErr := a.accountStore().ObserveFrom(p.ID, nil, problem.Error(), source)
			if saveErr != nil {
				return p, errors.Join(problem, saveErr)
			}
			return fresh, problem
		}
		machine := p.Machine
		// Local endpoint identity survives a hostname change; the display name does not.
		if local, e := a.LocalAccountEndpoint(ctx); e == nil && local != "" && p.Endpoint == local {
			machine, source = "local", "local"
		}
		m, err := a.accountMachine(ctx, machine)
		if err != nil {
			return failed(err)
		}
		defer m.Close()
		endpoint, err := m.ReadIdentity(ctx)
		if err != nil {
			return failed(err)
		}
		if endpoint != p.Endpoint {
			return failed(errors.New("machine identity changed; scan accounts again"))
		}
		mod, ok := a.Module(p.Agent)
		if !ok {
			return failed(errors.New("agent is disabled"))
		}
		if !m.Local {
			if err := a.discoverRemoteProfiles(ctx, m, endpoint, p.Agent, ps); err != nil {
				return failed(err)
			}
			fresh, err := a.Accounts()
			if err != nil {
				return failed(err)
			}
			for _, v := range fresh {
				if v.ID == id {
					p = v
					break
				}
			}
			if p.IdentitySource == "owner" && p.Account != nil && recentAccountObservation(p.CheckedAt) {
				return p, nil
			}
		}
		scoped := mod.Spec().PinMain(agent.Install{Agent: p.Agent, Accounts: mod.Spec().Accounts, Profile: &p}, p.Root)
		fsys, err := m.FS(ctx)
		if err != nil {
			return failed(err)
		}
		root, err := fsys.RealPath(p.Root)
		if err != nil || m.Path().Clean(root) != p.Root {
			return failed(errors.New("account root changed; re-register it"))
		}
		h, err := m.For(ctx, mod.Spec(), scoped, nil)
		if err != nil {
			return failed(err)
		}
		in, err := mod.Detect(ctx, h)
		if err != nil {
			return failed(err)
		}
		in.Profile = &p
		ch, err := m.For(ctx, mod.Spec(), in, nil)
		if err != nil {
			return failed(err)
		}
		prober, ok := mod.(agent.AccountProber)
		if !ok {
			return p, agent.ErrUnsupported
		}
		if in.Binary == "" {
			return failed(fmt.Errorf("%w: %s is not installed here (neither its CLI nor a desktop app that bundles it); install it to check sign-in", agent.ErrNotInstalled, mod.Spec().Name))
		}
		account, probeErr := prober.Account(ctx, ch, in)
		probeErr = accountProbeVisibility(m, account, probeErr)
		var observed *agent.Account
		problem := ""
		if probeErr == nil {
			observed = &account
		} else {
			problem = probeErr.Error()
		}
		source = "ssh"
		if m.Local {
			source = "local"
		}
		fresh, saveErr := a.accountStore().ObserveFrom(p.ID, observed, problem, source)
		return fresh, errors.Join(probeErr, saveErr)
	}
	return agent.RuntimeProfile{}, errors.New("account not found")
}

// Reject implausibly future-dated observations rather than trusting them indefinitely.
func recentAccountObservation(at time.Time) bool {
	age := time.Since(at)
	return !at.IsZero() && age >= -time.Minute && age < 5*time.Minute
}

// An SSH process on macOS may lack the owner's unlocked Keychain. Absence of a
// visible login there is not proof that the desktop account signed out.
func accountProbeVisibility(m *host.Machine, account agent.Account, err error) error {
	if err == nil && m.SignInsHidden() && !account.LoggedIn {
		return fmt.Errorf("no sign-in is visible over SSH on %s. The macOS Keychain may be unavailable; check sign-in in Hopsesh on that machine. Last known account is retained", m.Name)
	}
	return err
}

// accountAgents names the agents that have account folders ("Claude Code and Codex").
func (a *App) accountAgents() string {
	var names []string
	for _, m := range a.Reg.All() {
		if m.Spec().Accounts != nil {
			names = append(names, m.Spec().Name)
		}
	}
	return joinAnd(names)
}

// joinAnd joins names as a sentence does: "a", "a and b", "a, b and c".
func joinAnd(names []string) string {
	if len(names) == 0 {
		return "no agent"
	}
	return joinWith(names, " and ")
}

// joinOr joins names as a sentence does: "a", "a or b", "a, b or c" ("" for none).
func joinOr(names []string) string { return joinWith(names, " or ") }

func joinWith(names []string, last string) string {
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + last + names[len(names)-1]
}
