package cli

import (
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/core/launch"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/core/registry"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

func lsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ls [<cloud>:]",
		Short: "List sessions of every agent on this and the allowed machines and clouds, grouped by repository",
		Long: `Lists the sessions of every agent on this machine, the machines you allowed and the clouds you
allowed, grouped by repository. --cloud (or a cloud's name with a colon, claude-cloud:)
shows the cloud sessions only, with the local sessions their vendor mirrors.

With --json each session's lineage has its branches, copies and hops, and counts its
revisions and states (revisionCount, stateCount, latestRevision); add --lineage for every
revision and state, which can run to megabytes for a long session.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := newRun(cmd)
			if err != nil {
				return err
			}
			defer r.app.Catalog.Close()
			host, _ := cmd.Flags().GetString("host")
			agentID, _ := cmd.Flags().GetString("agent")
			agentID = agentArg(agentID)
			repo, _ := cmd.Flags().GetString("repo")
			liveOnly, _ := cmd.Flags().GetBool("live")
			noLocal, _ := cmd.Flags().GetBool("no-local")
			noGit, _ := cmd.Flags().GetBool("no-git")
			limit, _ := cmd.Flags().GetInt("limit")
			cloudOnly, _ := cmd.Flags().GetBool("cloud")
			env, _ := cmd.Flags().GetString("env")
			treeView, _ := cmd.Flags().GetBool("tree")
			withForks, _ := cmd.Flags().GetBool("with-forks")
			groupBy, _ := cmd.Flags().GetString("group-by")
			if groupBy != "repository" && groupBy != "family" && groupBy != "account" {
				return fmt.Errorf("group-by must be repository, family or account")
			}
			sinceArg, _ := cmd.Flags().GetString("since")
			var since time.Time
			if sinceArg != "" {
				window, err := parseSince(sinceArg)
				if err != nil {
					return err
				}
				since = time.Now().Add(-window)
			}
			if len(args) == 1 {
				name := strings.TrimSuffix(args[0], ":")
				if !r.app.IsCloud(name) {
					return fmt.Errorf("unknown cloud %q (see hopsesh clouds)", name)
				}
				cloudOnly, host = true, name
			}
			cached, _ := cmd.Flags().GetBool("cached")
			inv := r.app.CachedInventory()
			if !cached {
				inv = r.scan(cmd, host, noGit)
			} else if !r.jsonOut {
				r.printf("Saved sessions; presence and availability have not been checked.\n")
			}

			defer inv.Close()
			kept := inv.Entries[:0]
			for _, e := range inv.Entries {
				mirrored := e.Session.Mirror != nil && (host == "" || r.app.IsCloud(host) && e.Session.Mirror.Cloud == host)
				switch {
				case noLocal && e.Machine == app.LocalName():
				case cloudOnly && !e.Location.IsCloud() && !mirrored:
				case (host == "local" || host == ".") && e.Machine != app.LocalName():
				case host != "" && host != "local" && host != "." && e.Machine != host && !(cloudOnly && mirrored):
				case agentID != "" && string(e.Agent) != agentID:
				case liveOnly && e.Live.State != agent.Live:
				case !treeView && repo != "" && !strings.Contains(strings.ToLower(identity(e)+" "+e.Session.CWD), strings.ToLower(repo)):
				case env != "" && (e.Cloud == nil || e.Cloud.Env != env && !strings.EqualFold(e.Cloud.EnvLabel, env)):
				case !sinceKeeps(e.Session.LastActivity, since):
				default:
					kept = append(kept, e)
				}
			}
			var trees map[string]agent.GraphSummary
			if treeView {
				ctx, cancel := ctxTimeout(1)
				trees = r.app.DiscoverTrees(ctx, inv, kept, agent.GraphOptions{IncludeChildren: true, IncludeForks: withForks})
				cancel()
				if repo != "" {
					filtered := kept[:0]
					for _, e := range kept {
						tr := trees[app.EntryIdentity(e.Machine, e.Session.Key.String())]
						if treeMatchesRepo(e, tr, repo) {
							filtered = append(filtered, e)
						}
					}
					kept = filtered
				}
				childOfKept := map[string]bool{}
				for _, e := range kept {
					tr := trees[app.EntryIdentity(e.Machine, e.Session.Key.String())]
					for _, n := range tr.Nodes {
						if n.Key == e.Session.Key {
							continue
						}
						childOfKept[app.EntryIdentity(e.Machine, n.Key.String())] = true
					}
				}
				if len(childOfKept) > 0 {
					rootsOnly := kept[:0]
					for _, e := range kept {
						if !childOfKept[app.EntryIdentity(e.Machine, e.Session.Key.String())] {
							rootsOnly = append(rootsOnly, e)
						}
					}
					kept = rootsOnly
				}
			}
			inv.Entries = kept
			var roots []string
			if !cached {
				roots = r.app.LocalRoots()
			}
			groups := inv.Groups(roots)
			if groupBy == "family" {
				groups = inv.FamilyGroups()
				for i := range groups {
					if name := r.app.Cfg.FamilyNames[groups[i].Identity]; name != "" {
						groups[i].Name = name
					}
				}
			}
			if groupBy == "account" {
				groups = inv.AccountGroups()
			}
			logins := inv.Logins()
			if r.jsonOut {
				fullLineage, _ := cmd.Flags().GetBool("lineage")
				out := map[string]any{"machines": inv.Machines, "clouds": inv.Clouds, "groups": toGroupsJSON(groups, fullLineage), "relationships": inv.Relationships()}
				// The account that ran each session (its profile is only its folder's sign-in now).
				owners := map[string]app.SessionOwner{}
				for _, e := range inv.Entries {
					owners[app.EntryIdentity(e.Machine, e.Session.Key.String())] = logins.OwnerOf(e)
				}
				out["owners"] = owners
				var adopted, waiting []app.Brought
				for _, f := range inv.Adopted {
					adopted = append(adopted, r.app.Brought(f))
				}
				for _, f := range inv.Waiting {
					waiting = append(waiting, r.app.Brought(f))
				}
				if adopted != nil {
					out["adopted"] = adopted
				}
				if waiting != nil {
					out["waiting"] = waiting
				}
				if treeView {
					selectedTrees := map[string]agent.GraphSummary{}
					for _, e := range kept {
						id := app.EntryIdentity(e.Machine, e.Session.Key.String())
						if tr, ok := trees[id]; ok {
							selectedTrees[id] = tr
						}
					}
					out["trees"] = selectedTrees
				}
				return r.emitJSON(out)
			}
			for _, m := range inv.Machines {
				if !cloudOnly {
					r.printf("%s\n", machineLine(m, inv))
				}
			}
			for _, c := range inv.Clouds {
				if c.Listable || c.Fetchable {
					line := fmt.Sprintf("%s: %s", c.Name, cloudWords(c))
					if n := cloudCount(c); n != "–" {
						line += " · " + n + " session(s)"
					}
					if h := cloudHint(c); h != "" && (cloudOnly || c.Status != app.CloudReady) {
						line += " — " + h
					}
					r.printf("%s\n", line)
				}
			}
			for _, f := range inv.Adopted {
				b := r.app.Brought(f)
				r.printf("\nBrought “%s” from %s: %s. %s\n", b.Title, b.CloudTitle, b.Outcome, b.Message)
				if b.Outcome != move.FetchEmpty {
					r.printf("  Continue it: %s\n", b.Command)
				}
			}
			for _, f := range inv.Waiting {
				b := r.app.Brought(f)
				r.printf("\nWaiting for %s to copy “%s” here: %s\n", b.Agent, b.Title, b.Command)
			}
			r.printf("\n")
			for _, g := range groups {
				head := g.Name
				if g.Remote != "" {
					head += "  " + g.Remote
				}
				switch {
				case groupBy == "family":
					head += fmt.Sprintf("  [%d branches]", len(g.Items))
				case groupBy == "account":
				case g.Local != "":
					head += "  [here: " + g.Local + "]"
				case g.Identity != "" && !strings.HasPrefix(g.Identity, "local:"):
					head += "  [not cloned here]"
				}
				var size int64
				for _, it := range g.Items {
					if it.Entry.SizeUnit == "" {
						size += it.Entry.Session.Size
					}
				}
				if size > 0 {
					head += "  " + app.HumanBytes(size)
				}
				r.printf("▾ %s\n", head)
				tw := tabwriter.NewWriter(r.out, 0, 2, 2, ' ', 0)
				for n, it := range g.Items {
					if limit > 0 && n >= limit {
						fmt.Fprintf(tw, "  …\t%d more\t\t\t\t\t\n", len(g.Items)-limit)
						break
					}
					e := it.Entry
					s := e.Session
					fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", e.Machine, e.AgentName, truncate(s.Title, 40), r.movementStatus(e), ago(s.LastActivity), app.EntrySize(e), shortID(s.Key.Session), truncate(s.CWD, 44))
					if e.Profile != nil {
						fmt.Fprintf(tw, "  \t\t  %s\t\t\t\t\n", app.OwnerLine(logins.OwnerOf(e), e.Profile))
					}
					if ro := r.app.Role(e); ro != nil && e.Departure == nil {
						fmt.Fprintf(tw, "  \t\t  %s %s · %s\t\t\t\t\n", ro.Glyph, ro.Word, ro.Line)
					}
					if len(e.Returns) > 0 {
						fmt.Fprintf(tw, "  \t\t  %d move back destination(s); inspect with hopsesh show %s\t\t\t\t\n", len(e.Returns), launch.ShQuote(e.Machine+":"+s.Key.String()))
					}
					if len(it.Copies) > 1 {
						fmt.Fprintf(tw, "  \t\t  %s\t\t\t\t\n", copiesLine(it))
					}
					if e.Cloud != nil {
						fmt.Fprintf(tw, "  \t\t  %s\t\t\t\t\t%s\n", e.Cloud.URL, cloudBranchInfo(e))
					} else if bi := branchInfo(e.Git); bi != "" || s.LastPrompt != "" {
						fmt.Fprintf(tw, "  \t\t  %s\t\t\t\t\t%s\n", truncate("“"+s.LastPrompt+"”", 60), bi)
					}
					if mr := s.Mirror; mr != nil {
						fmt.Fprintf(tw, "  \t\t  mirrored on %s\t\t\t\t\t%s\n", mr.Cloud, mr.URL)
					}
					if treeView {
						if tr, ok := trees[app.EntryIdentity(e.Machine, s.Key.String())]; ok && (len(tr.Nodes) > 1 || len(tr.NotePaths) > 0) {
							renderTreeRows(tw, tr)
						}
					}
				}
				tw.Flush()
				r.printf("\n")
			}
			r.printUsage(inv)
			r.printf("Move one here: hopsesh pull [<machine>:]<id-or-title>   Continue in another agent: add --in <%s>\n", strings.Join(writerIDs(), "|"))
			if cloudOnly {
				r.printf("Bring one from a cloud: hopsesh pull <cloud>:<id> (or its link)\n")
			}
			r.offerSkill()
			return nil
		},
	}
	cmd.Flags().String("group-by", "repository", "group sessions by repository, verified conversation family or account profile")
	cmd.Flags().String("host", "", "only this machine (\"local\" for this one)")
	cmd.Flags().String("agent", "", "only this agent ("+strings.Join(agentIDs(), ", ")+")")
	cmd.Flags().String("repo", "", "only sessions whose repository or path contains this")
	cmd.Flags().Bool("live", false, "only open sessions")
	cmd.Flags().Bool("cached", false, "show saved session metadata immediately, without contacting machines; presence is unknown")
	cmd.Flags().Bool("no-git", false, "skip the git probe (faster)")
	cmd.Flags().Bool("no-local", false, "skip this machine")
	cmd.Flags().Bool("cloud", false, "only cloud sessions (and the local sessions their vendor mirrors)")
	cmd.Flags().String("env", "", "only cloud sessions run in this environment (its id or name)")
	cmd.Flags().Int("limit", 8, "sessions shown per group (0 = all)")
	cmd.Flags().Bool("tree", false, "show child sub-sessions, subagents, and forks beneath each session")
	cmd.Flags().Bool("with-forks", false, "include native and desktop user forks in --tree output")
	cmd.Flags().String("since", "", "only sessions active within this window: a Go duration (48h) or whole days (7d)")
	cmd.Flags().Bool("json", false, "output JSON")
	cmd.Flags().Bool("lineage", false, lineageFlagUsage)
	return cmd
}

func treeMatchesRepo(e app.Entry, tr agent.GraphSummary, repo string) bool {
	q := strings.ToLower(repo)
	if strings.Contains(strings.ToLower(identity(e)+" "+e.Session.CWD), q) {
		return true
	}
	for _, n := range tr.Nodes {
		if strings.Contains(strings.ToLower(n.Workspace.CWD), q) ||
			strings.Contains(strings.ToLower(n.Workspace.OriginCWD), q) ||
			strings.Contains(strings.ToLower(n.Workspace.WorktreeRoot), q) {
			return true
		}
		for _, ad := range n.Workspace.AddedDirs {
			if strings.Contains(strings.ToLower(ad), q) {
				return true
			}
		}
	}
	return false
}

func edgeBadge(edge ir.EdgeKind) string {
	switch edge {
	case ir.EdgeSpawned:
		return "side-session"
	case ir.EdgeSubagent:
		return "subagent"
	case ir.EdgeFork:
		return "fork"
	case ir.EdgeTeammate:
		return "teammate"
	default:
		return "child"
	}
}

func renderTreeRows(tw io.Writer, tr agent.GraphSummary) {
	if len(tr.Nodes) == 0 {
		return
	}
	rootWS := tr.Nodes[0].Workspace.CWD
	byParent := map[agent.SessionID][]agent.GraphNodeSummary{}
	for _, n := range tr.Nodes[1:] {
		byParent[n.ParentID] = append(byParent[n.ParentID], n)
	}
	hasNotes := len(tr.NotePaths) > 0
	var walk func(parent agent.SessionID, prefix string, isRoot bool)
	walk = func(parent agent.SessionID, prefix string, isRoot bool) {
		kids := byParent[parent]
		for i, k := range kids {
			last := i == len(kids)-1 && !(isRoot && hasNotes)
			branch := "├─ "
			childPrefix := prefix + "│  "
			if last {
				branch = "└─ "
				childPrefix = prefix + "   "
			}
			label := truncate(nonEmpty(k.Title, nonEmpty(k.Name, string(k.Key.Session))), 36)
			state := k.Status
			if k.Live.State == agent.Live {
				state = "live"
			}
			age := ""
			if !k.Summary.LastActivity.IsZero() {
				age = ago(k.Summary.LastActivity)
			}
			loc := k.Workspace.GitBranch
			if k.Workspace.CWD != "" && k.Workspace.CWD != rootWS {
				if loc != "" {
					loc = k.Workspace.CWD + " (" + loc + ")"
				} else {
					loc = k.Workspace.CWD
				}
			}
			fmt.Fprintf(tw, "  \t\t  %s[%s] %s\t%s\t%s\t\t%s\t%s\n",
				prefix+branch, edgeBadge(k.Edge), label, state, age, shortID(k.Key.Session), truncate(loc, 44))
			walk(k.Key.Session, childPrefix, false)
		}
	}
	walk(tr.Root.Session, "", true)
	if hasNotes {
		fmt.Fprintf(tw, "  \t\t  └─ [notes] %d shared note(s)\t\t\t\t\t\n", len(tr.NotePaths))
	}
}

// sinceKeeps reports whether a session last active at last passes --since.
// A zero since means no window; a zero last (no known activity) never passes a window.
func sinceKeeps(last, since time.Time) bool {
	return since.IsZero() || !last.Before(since)
}

// maxSinceDays is the most whole days that still fit in a time.Duration.
const maxSinceDays = int(math.MaxInt64 / int64(24*time.Hour))

// parseSince reads --since: a Go duration (48h, 90m) or a whole number of days (7d).
func parseSince(s string) (time.Duration, error) {
	var window time.Duration
	if days, ok := strings.CutSuffix(s, "d"); ok {
		n, err := strconv.Atoi(days)
		if err != nil || n <= 0 || n > maxSinceDays {
			return 0, fmt.Errorf("--since %q: days must be a positive whole number, such as 7d", s)
		}
		window = time.Duration(n) * 24 * time.Hour
	} else {
		d, err := time.ParseDuration(s)
		if err != nil || d <= 0 {
			return 0, fmt.Errorf("--since %q: use a positive Go duration such as 48h, or whole days such as 7d", s)
		}
		window = d
	}
	return window, nil
}

func agentIDs() []string {
	var out []string
	if modules == nil {
		return out
	}
	for _, id := range modules.IDs() {
		out = append(out, string(id))
	}
	return out
}

// writerIDs are the agents a session can continue in (--in): those that write sessions
// here, which leaves out the cloud-only modules.
func writerIDs() []string {
	var out []string
	if modules == nil {
		return out
	}
	for _, id := range modules.IDs() {
		if m, ok := modules.Get(id); ok && agent.Has(m, agent.CapWrite) {
			out = append(out, string(id))
		}
	}
	return out
}

// cloudBranchInfo is a cloud session's branch and state.
func cloudBranchInfo(e app.Entry) string {
	var parts []string
	if b := e.Cloud.Branch; b != "" {
		parts = append(parts, b)
	}
	if e.Cloud.PR != "" {
		parts = append(parts, "PR "+e.Cloud.PR)
	}
	if env := nonEmpty(e.Cloud.EnvLabel, e.Cloud.Env); env != "" {
		parts = append(parts, "env "+env)
	}
	if e.Cloud.Changes != "" {
		parts = append(parts, e.Cloud.Changes)
	}
	return strings.Join(parts, " · ")
}

func identity(e app.Entry) string {
	if e.Git != nil {
		return e.Git.Identity
	}
	return ""
}

func machineLine(m *app.Machine, inv *app.Inventory) string {
	if m.Status != app.StatusOK {
		line := fmt.Sprintf("%s: %s", m.Name, m.Status)
		if m.Hint != "" {
			line += " — " + m.Hint
		} else if m.Error != "" {
			line += " — " + m.Error
		}
		return line
	}
	n := 0
	for _, e := range inv.Entries {
		if e.Machine == m.Name {
			n++
		}
	}
	line := fmt.Sprintf("%s: %d session(s)", m.Name, n)
	if m.Local {
		line += " (this machine)"
	}
	var agents []string
	for _, a := range m.Agents {
		switch {
		case len(a.Install.Roots) == 0:
			// a cloud-only module: its cloud's line says whether its driver is here
		case a.Install.Present:
			agents = append(agents, strings.TrimSpace(a.Name+" "+a.Install.Version))
		case a.Install.Binary != "":
			agents = append(agents, a.Name+" (no sessions yet)")
		}
	}
	if len(agents) > 0 {
		line += " · " + strings.Join(agents, ", ")
	}
	return line
}

// copiesLine describes where else a session is.
func copiesLine(it app.Item) string {
	var parts []string
	behindHere := false
	for _, c := range it.Copies {
		p := c.Machine
		if c.Local {
			p += " (this machine)"
		}
		p += " " + c.AgentName
		switch {
		case c.Newest:
			p += ": newest"
		case c.LeftBehind:
			p += ": moved on"
		default:
			p += ": older copy"
		}
		if !c.Newest && c.Local {
			behindHere = true
		}
		parts = append(parts, p)
	}
	line := "copies: " + strings.Join(parts, ", ")
	if behindHere {
		line += "  → bring it back: hopsesh pull " + shortID(it.Entry.Session.Key.Session)
	}
	return line
}

func showCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "show [<machine>:][<agent>/]<id-or-title>",
		Short: "Show one session: where it is, its repository, branch, worktree and lineage",
		Long: `Shows one session: where it is, its repository, branch, worktree and lineage.

With --json the lineage has its branches, copies and hops, and counts its revisions and
states; add --lineage for every revision and state (large for a long session).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := newRun(cmd)
			if err != nil {
				return err
			}
			defer r.app.Catalog.Close()
			ref := app.ParseRef(args[0])
			inv := r.scanFor(cmd, ref.Machine, ref)
			defer inv.Close()
			e, err := inv.Find(ref)
			if err != nil {
				return err
			}
			if r.jsonOut {
				fullLineage, _ := cmd.Flags().GetBool("lineage")
				return r.emitJSON(toEntryJSON(e, fullLineage))
			}
			s := e.Session
			r.printf("%s\n", s.Title)
			r.printf("  machine      %s\n", e.Machine)
			r.printf("  agent        %s %s\n", e.AgentName, s.AgentVersion)
			r.printf("  session      %s\n", s.Key)
			r.printf("  status       %s, last active %s\n", r.movementStatus(e), ago(s.LastActivity))
			if e.Live.State == agent.Live && e.Live.RemoteControl == agent.RemoteOn {
				r.printf("  remote       Remote Control on%s\n", prefixed(" · ", e.Live.RemoteURL))
			} else if e.Live.State == agent.Live && e.Live.RemoteControl == agent.RemoteOff {
				r.printf("  remote       Remote Control off\n")
			}
			r.printf("  directory    %s\n", s.CWD)
			r.printf("  last prompt  “%s”\n", s.LastPrompt)
			r.printf("  size         %s", app.EntrySize(e))
			if s.Subagents > 0 {
				r.printf(", %d subagent(s)", s.Subagents)
			}
			r.printf("\n")
			if g := e.Git; g != nil && g.IsRepo {
				r.printf("  repository   %s\n", nonEmpty(g.Remote, "(no remote)"))
				r.printf("  branch       %s\n", branchInfo(g))
				if g.LinkedWorktree {
					r.printf("  worktree of  %s (main folder on %s)\n", g.MainWorktree, nonEmpty(g.MainBranch, "detached"))
				}
			} else if e.GitError != "" {
				r.printf("  repository   unknown: %s\n", e.GitError)
			}
			r.renderMovement(e)
			if l := e.Lineage; l != nil {
				j := l.Journey()
				r.printf("  lineage      branch %s · family %s\n", l.Branch, l.Family)
				r.printf("  journey      %d transfers · %d round trips to origin · %d returns to visited locations\n", j.Transfers, j.RoundTrips, j.Returns)
				if j.Fork {
					r.printf("  ancestry     separate conversation\n")
				}
				hops := l.OrderedHops()
				for _, h := range hops {
					if h.Line != l.Branch {
						continue
					}
					from, to := l.Replica(h.From), l.Replica(h.To)
					r.printf("    %s  %s %s → %s %s (%s)\n", h.Time.Local().Format("2 Jan 15:04"), from.Location, from.Key, to.Location, to.Key, h.Kind)
				}
			}
			return nil
		},
	}
	cmd.Flags().Bool("json", false, "output JSON")
	cmd.Flags().Bool("lineage", false, lineageFlagUsage)
	return cmd
}

func agentsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agents",
		Short: "List the agents hopsesh supports and what is installed on this machine",
		Long: `Lists the agent modules this hopsesh carries, what each can do, its clouds, and what is
installed on this machine. With --json each row also has the module's spec: its programs,
data folders, the secrets it never opens, instruction files, features, desktop apps, and
its clouds with their fidelity, needs and the upstream changes the drift check watches.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			r, err := newRun(cmd)
			if err != nil {
				return err
			}
			defer r.app.Catalog.Close()
			ctx, cancel := ctxTimeout(1)
			defer cancel()
			inv := r.app.Scan(ctx, app.ScanOptions{Hosts: []string{app.LocalName()}, SkipGit: true})
			defer inv.Close()
			type row struct {
				ID           agent.ID           `json:"id"`
				Name         string             `json:"name"`
				Vendor       string             `json:"vendor"`
				Stability    agent.Stability    `json:"stability"`
				Tested       []string           `json:"tested"`
				Capabilities []agent.Capability `json:"capabilities"`
				Enabled      bool               `json:"enabled"`
				Install      *agent.Install     `json:"install,omitempty"`
				// Spec is everything the module declares, its clouds and their drift
				// watch lists included (registry.SpecData).
				Spec registry.SpecData `json:"spec"`
			}
			var rows []row
			here := inv.Local()
			for _, m := range r.app.Reg.All() {
				s := m.Spec()
				rw := row{ID: s.ID, Name: s.Name, Vendor: s.Vendor, Stability: s.Stability, Tested: s.Tested,
					Capabilities: agent.Capabilities(m), Enabled: r.app.Cfg.AgentEnabled(string(s.ID)), Spec: registry.Data(s)}
				if here != nil {
					for _, a := range here.Agents {
						if a.Agent == s.ID {
							in := a.Install
							rw.Install = &in
						}
					}
				}
				rows = append(rows, rw)
			}
			if r.jsonOut {
				return r.emitJSON(rows)
			}
			tw := tabwriter.NewWriter(r.out, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "AGENT\tNAME\tHERE\tDATA FOLDER\tCAN")
			for i, rw := range rows {
				here, folder := "not installed", ""
				s := r.app.Reg.All()[i].Spec()
				if rw.Install != nil {
					switch {
					case len(s.Roots) == 0 && rw.Install.Binary != "":
						here = "cloud only, through " + s.Binaries[0].Name + " " + rw.Install.Version
					case len(s.Roots) == 0:
						here = "cloud only; " + s.Binaries[0].Name + " not installed"
					case rw.Install.Binary != "":
						here = rw.Install.Version
					case rw.Install.Present:
						here = "data only"
					}
					folder = rw.Install.Main() // an agent with several folders shows its main one
				}
				if !rw.Enabled {
					here += " (disabled)"
				}
				caps := make([]string, len(rw.Capabilities))
				for i, c := range rw.Capabilities {
					caps[i] = string(c)
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", rw.ID, rw.Name, here, folder, strings.Join(caps, " "))
			}
			return tw.Flush()
		},
	}
	cmd.Flags().Bool("json", false, "output JSON")
	return cmd
}

// renderMovement keeps last-seen facts separate from permission to write. Every
// suggested transfer is a dry run with the exact account and native session key.
func (r *run) renderMovement(e app.Entry) {
	if ro := r.app.Role(e); ro != nil {
		r.printf("  journey      %s %s · %s\n", ro.Glyph, ro.Word, ro.Line)
		if ro.Kind == "blocked" && e.Machine == app.LocalName() {
			r.printf("               continue here anyway: hopsesh unblock %s\n", e.Session.Key.Session)
		}
	}
	if n := e.Departure; n != nil {
		r.printf("  moved to     %s %s on %s · profile %s [%s]\n", n.AgentName, n.Key, n.Machine, nonEmpty(n.ProfileLabel, n.Profile), n.Status)
		if !n.CheckedAt.IsZero() {
			r.printf("  checked      %s\n", n.CheckedAt.Format("2006-01-02 15:04:05Z07:00"))
		}
	}
	for _, c := range e.Returns {
		r.printf("  move back    %s · %s on %s [%s]\n", c.AgentName, nonEmpty(c.ProfileLabel, nonEmpty(c.Profile, "Default account")), c.Machine, c.Status)
		r.printf("               %s · %s\n", c.Key, c.Reason)
		r.printf("  review       %s\n", returnReviewCommand(e, c))
	}
}

func returnReviewCommand(e app.Entry, c app.ReturnCandidate) string {
	q := launch.ShQuote
	if launch.DefaultShell() == "powershell" {
		q = launch.PSQuote
	}
	switch c.Status {
	case "same", "behind", "live":
		return "hopsesh show " + q(c.Machine+":"+c.Key)
	}
	// A remote-to-remote return must be reviewed from an endpoint, never from an
	// unrelated local copy with a coincidentally matching key.
	prefix := ""
	if !c.Local {
		prefix = "On " + c.Machine + ": "
	}
	destination := " --target-session " + q(c.Key)
	if c.Status == "missing" {
		destination = " --new-session"
		prefix += "New session (original missing): "
	}
	cmd := prefix + "hopsesh plan " + q(e.Machine+":"+e.Session.Key.String()) + " --in " + q(string(c.Agent)) + " --target-profile " + q(c.Profile) + destination
	if c.Status == "diverged" {
		cmd += " --keep-both"
	}
	return cmd
}

func (r *run) movementStatus(e app.Entry) string {
	if ro := r.app.Role(e); ro != nil && e.Departure != nil {
		return ro.Glyph + " " + strings.ToLower(ro.Word[:1]) + ro.Word[1:] + " · " + ro.Line
	}
	s := e.Status()
	if strings.HasPrefix(s, "continued ") {
		return "previously " + s
	}
	return s
}

// printUsage says how much each agent's sessions take on each machine the listing read.
func (r *run) printUsage(inv *app.Inventory) {
	var lines []string
	for _, m := range inv.Machines {
		var parts []string
		var total int64
		for _, u := range inv.Usage(m.Name) {
			if u.Bytes > 0 {
				parts = append(parts, fmt.Sprintf("%s %s", u.Name, app.HumanBytes(u.Bytes)))
				total += u.Bytes
			}
		}
		if len(parts) > 0 {
			name := m.Name
			if m.Local {
				name += " (here)"
			}
			lines = append(lines, fmt.Sprintf("  %s  %s: %s", name, app.HumanBytes(total), strings.Join(parts, ", ")))
		}
	}
	if len(lines) > 0 {
		r.printf("Sessions take:\n%s\n\n", strings.Join(lines, "\n"))
	}
}

// prefixed is s after p, or "" when s is.
func prefixed(p, s string) string {
	if s == "" {
		return ""
	}
	return p + s
}
