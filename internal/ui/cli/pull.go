package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/core/convert"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/move"
	"github.com/roeehrl/hopsesh/internal/core/proc"
	"github.com/roeehrl/hopsesh/internal/core/repos"
	"github.com/roeehrl/hopsesh/internal/core/termapp"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func addPullFlags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.String("in", "", "continue in this agent ("+strings.Join(writerIDs(), ", ")+"; default: the session's own; from copilot-cloud or amp, whose text is written into an agent here: the one it was handed off from, else "+firstWriterID()+")")
	f.String("fidelity", "history", "for another agent: history (the conversation as text) or note (a briefing only)")
	f.Bool("bounded", false, "create a bounded continuation on the same branch; preserve the original session and portable archive")
	f.Bool("new-session", false, "create a new native session without selecting or modifying an existing destination copy")
	f.Bool("native", false, "for another agent that can: replay exact tool calls as its own (experimental)")
	f.String("note-file", "", "a handoff note for the other agent's briefing")
	f.Bool("go", false, "start the continued session with \"Continue.\"")
	f.String("via", "", "for another agent: import (its own importer converts the session, where it has one; hopsesh adds its briefing) or hopsesh (hopsesh converts it; the default unless that agent is set to import)")
	f.Bool("carry-rules", false, "for another agent: add your instructions for every project of the session's agent to the briefing")
	f.String("to", "", "continue in this local directory instead of matching the repository (from a cloud: the repository's checkout here; plan only: a cloud, to plan a hand-off)")
	f.Bool("code-only", false, "from a cloud: the session's branch only, in a worktree, without the conversation")
	f.Bool("append", false, "from a cloud: add its work to the session it was handed off from, when that is as it was left")
	f.Bool("clone", false, "clone the repository if it is not on this machine")
	f.String("repos", "", "folder for clones (default from config, ~/git)")
	f.Bool("ghq", false, "clone into <repos>/<host>/<owner>/<repo>")
	f.String("worktree", "auto", "auto: recreate the worktree if the session used one; create: always use a worktree on the session's branch; main: use the main checkout")
	f.Bool("rc", false, "turn the agent's remote control on, where it has one")
	f.Bool("notify", false, "protect the original until you move back: blocked or warned as set by hopsesh's original setting (default on unless set to off; --notify=false leaves it alone)")
	f.Bool("redact", false, "redact likely secrets in the copy")
	f.Bool("stop-local", false, "if this session, or one of its sub-sessions, is open on this machine (in a terminal hopsesh can stop), quit it first")
	f.Bool("restart-app", false, "if an agent's desktop app here has the session or a sub-session open (Antigravity, on a Mac), quit the app, transfer, and open it again (also when the transfer fails)")
	f.Bool("no-sync", false, "do not fetch or fast-forward the checkout here to the session's commit")
	f.Bool("push", false, "first push the session branch's unpushed commits on the other machine")
	f.Bool("replace", false, "when the copy here changed too, replace it anyway (hopsesh undo brings it back)")
	f.Int("context-budget", 0, "for another agent: lower the destination context budget for this transfer (upper-estimate units; 0: the setting, see hopsesh history)")
	f.String("older", "", "for another agent: extract (labeled extract plus recent turns) or recent (recent turns only); default from hopsesh history")
	f.String("operation-id", "", "idempotency key for retrying the same transfer")
	f.String("target-profile", "", "destination account profile ID (hopsesh accounts list)")
	f.String("target-session", "", "explicit destination session when a branch has several replicas here")
	f.Bool("keep-both", false, "preserve different conversation histories by creating a separate session")
	f.Bool("app", false, "open it in the agent's desktop app instead of the terminal (agents that can)")
	f.Bool("run", false, "start the agent in the new location when done")
	f.String("terminal", "", "with --run: start it in a new tab of this terminal app instead of here (see hopsesh terminals)")
	f.Bool("dry-run", false, "show the plan and stop")
	f.Bool("yes", false, "do not ask for confirmation")
	f.Bool("json", false, "output JSON")
	addTreeTransferFlags(f)
}

func addTreeTransferFlags(f interface {
	Bool(string, bool, string) *bool
	StringSlice(string, []string, string) *[]string
}) {
	f.Bool("with-children", true, "include child sub-sessions, subagents, and teammates when moving or continuing")
	f.Bool("root-only", false, "transfer only the root session without child sub-sessions or subagents")
	f.Bool("with-forks", false, "include linked native and desktop user forks in a session tree transfer")
	f.Bool("skip-live", false, "skip currently open child sub-sessions instead of blocking the transfer")
	f.StringSlice("children", nil, "only include these child sub-sessions or forks (id, prefix, name, or title)")
	f.Bool("include-missing-cwd", false, "also bring finished subagents and sub-sessions whose working directory no longer exists (a removed worktree, say), working in the root session's folder; by default such subagents are skipped and other sub-sessions block the transfer")
}

func (r *run) pullOptions(cmd *cobra.Command) (move.Options, error) {
	f := cmd.Flags()
	o := r.app.DefaultOptions()
	o.TargetDir, _ = f.GetString("to")
	o.OperationID, _ = f.GetString("operation-id")
	o.TargetSession, _ = f.GetString("target-session")
	o.NewReplica, _ = f.GetBool("new-session")
	o.TargetProfile, _ = f.GetString("target-profile")
	if v, _ := f.GetString("repos"); v != "" {
		o.ReposDir = expandHome(v)
	}
	if v, _ := f.GetBool("ghq"); v {
		o.GHQLayout = true
	}
	w, _ := f.GetString("worktree")
	o.Worktree = move.WorktreeMode(w)
	o.Clone, _ = f.GetBool("clone")
	o.RemoteControl, _ = f.GetBool("rc")
	if f.Changed("notify") {
		o.Notify, _ = f.GetBool("notify")
	}
	o.Redact, _ = f.GetBool("redact")
	o.StopLocal, _ = f.GetBool("stop-local")
	if f.Lookup("restart-app") != nil {
		o.RestartApp, _ = f.GetBool("restart-app")
	}
	o.App, _ = f.GetBool("app")
	o.Native, _ = f.GetBool("native")
	o.Bounded, _ = f.GetBool("bounded")
	o.Go, _ = f.GetBool("go")
	o.CarryRules, _ = f.GetBool("carry-rules")
	switch via, _ := f.GetString("via"); via {
	case "":
	case move.ViaImport, move.ViaHopsesh:
		o.Via = via
	default:
		return o, fmt.Errorf("--via is import or hopsesh, not %q", via)
	}
	if v, _ := f.GetBool("no-sync"); v {
		o.SyncCode = false
	}
	if v, _ := f.GetBool("push"); v {
		o.Push = true
	}
	switch {
	case flagSet(f.GetBool("replace")):
		o.Conflict = move.ConflictReplace
	case flagSet(f.GetBool("keep-both")):
		o.Conflict = move.ConflictKeepBoth
	}
	if v, _ := f.GetInt("context-budget"); v != 0 {
		o.Limits.ContextBudget = v
	}
	if v, _ := f.GetString("older"); v != "" {
		o.Limits.Older = v
	}
	if err := o.Limits.Check(); err != nil {
		return o, fmt.Errorf("--context-budget/--older: %w", err)
	}
	o.Limits = o.Limits.Normalize()
	fid, _ := f.GetString("fidelity")
	switch convert.Fidelity(fid) {
	case convert.History, convert.Note:
		o.Fidelity = convert.Fidelity(fid)
	default:
		return o, fmt.Errorf("--fidelity is history or note, not %q", fid)
	}
	if p, _ := f.GetString("note-file"); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			return o, err
		}
		o.Note = strings.TrimSpace(string(b))
	}
	withChildren := true
	if f.Lookup("with-children") != nil {
		withChildren, _ = f.GetBool("with-children")
	}
	if f.Lookup("root-only") != nil {
		if rootOnly, _ := f.GetBool("root-only"); rootOnly {
			withChildren = false
		}
	}
	o.WithChildren = &withChildren
	if f.Lookup("with-forks") != nil {
		o.WithForks, _ = f.GetBool("with-forks")
	}
	if f.Lookup("skip-live") != nil {
		o.SkipLive, _ = f.GetBool("skip-live")
	}
	if f.Lookup("children") != nil {
		o.OnlyChildren, _ = f.GetStringSlice("children")
	}
	if f.Lookup("include-missing-cwd") != nil {
		o.IncludeMissingCWD, _ = f.GetBool("include-missing-cwd")
	}
	return o, nil
}

func flagSet(v bool, _ error) bool { return v }

func pullCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pull [<machine>:][<agent>/]<id-or-title> | <cloud>:<id> | <cloud link>",
		Short: "Bring a session here, in its own agent or (--in) another, and print the command to continue",
		Long: `Moves a session from another machine (or folder) to this machine, or continues it in another
agent (--in). hopsesh finds or clones the repository, recreates a worktree if the session
used one, copies or converts the session, rewrites its paths, and prints the command to
continue it.

Without a machine name, hopsesh takes the newest copy of the session, which is how a
session comes back after working on it elsewhere. A session that went to another agent
and back gets only the new work added to its original, which stays byte for byte.

The copy left behind keeps its title; hopsesh ls shows where it went. The checkout here is
fetched and, when clean, fast-forwarded to the session's commit (--no-sync to skip). Nothing changes until
you confirm (or pass --yes).

An open session or sub-session on this machine stops the transfer, except a sub-session a
desktop app only has loaded and idle, which moves as it is now. --stop-local quits one hopsesh
can stop (in a terminal tab). --restart-app quits the agent's desktop app when it has one open
(Antigravity on a Mac; also an agy remote-control serve that holds it), waits for it to go,
transfers, and opens the app again, also when the transfer fails.

From a cloud (<cloud>:<id>, or the session's link; hopsesh clouds lists them): hopsesh
brings the cloud's code into a new worktree of the repository (your checkout stays as it
is) and its conversation as far as the cloud gives it back. Claude Code cloud's comes whole
through claude --teleport, which hopsesh prints for your terminal (--run runs it here):
Claude Code saves its copy only after you send a message in it, so send one. Once the copy appears, hopsesh checks it (that it begins with the briefing hopsesh
sent, for a session hopsesh handed off), keeps the cloud's branch under
hopsesh/from/<cloud>/, and records it for undo. Codex cloud, Copilot and Amp come back as
text written into an agent here (--in), Jules and Devin as code only (--code-only). Allow
the cloud first: hopsesh clouds allow <cloud>.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return pull(cmd, args[0]) },
	}
	addPullFlags(cmd)
	return cmd
}

// planCmd is pull that only plans: it never writes, so agents may run it without asking.
func planCmd() *cobra.Command {
	cmd := pullCmd()
	cmd.Use = "plan [<machine>:][<agent>/]<id-or-title> | <cloud>:<id> | <cloud link>"
	cmd.Short = "Show what pulling a session would do, without changing anything"
	cmd.Long = "Same as pull --dry-run: finds the session, plans the move or continuation and prints the plan (or JSON with --json). It never writes."
	cmd.Long += "\n\nWith --to <cloud> (claude-cloud, codex-cloud, copilot-cloud, jules, devin, amp) it plans a hand-off to that cloud instead, as hopsesh handoff --dry-run does."
	addHandoffFlags(cmd)
	cmd.RunE = func(c *cobra.Command, args []string) error {
		_ = c.Flags().Set("dry-run", "true")
		_ = c.Flags().Set("yes", "false")
		_ = c.Flags().Set("run", "false")
		return pull(c, args[0])
	}
	return cmd
}

func pull(cmd *cobra.Command, refArg string) error {
	r, err := newRun(cmd)
	if err != nil {
		return err
	}
	defer r.app.Catalog.Close()
	if to, _ := cmd.Flags().GetString("to"); r.app.IsCloud(to) {
		if dry, _ := cmd.Flags().GetBool("dry-run"); !dry {
			return fmt.Errorf("to hand a session off to %s, use: hopsesh handoff %s --to %s", to, refArg, to)
		}
		return handoff(cmd, refArg, to)
	}
	opt, err := r.pullOptions(cmd)
	if err != nil {
		return err
	}
	if cloud, id, ok := r.cloudRef(refArg); ok {
		return r.pullCloud(cmd, cloud, id, opt)
	}
	in, _ := cmd.Flags().GetString("in")
	in = agentArg(in)
	ref := app.ParseRef(refArg)
	inv := r.scanFor(cmd, ref.Machine, ref)
	defer inv.Close()
	e, err := inv.Find(ref)
	if err != nil {
		return explainMissing(err, inv)
	}
	ctx, cancel := ctxTimeout(30)
	defer cancel()
	if r.folderChange(inv, e, agent.ID(in), opt) {
		// The session is here, in the same agent and account folder: --to only changes
		// its folder, so it stays the same session (hopsesh cd) instead of a copy.
		c, err := r.app.PlanChangeDir(ctx, inv, e, expandHome(opt.TargetDir), app.DirOptions{OtherRepo: true, StopLocal: opt.StopLocal})
		if err != nil {
			return err
		}
		if !r.jsonOut {
			r.printf("%q is on this machine already: hopsesh continues it in %s as the same session (as hopsesh cd does).\n", e.Session.Title, c.Plan.To)
		}
		return r.finishDir(ctx, cmd, inv, c, 10*time.Minute, false)
	}
	p, input, err := r.app.Plan(ctx, inv, e, agent.ID(in), opt)
	if err != nil {
		return err
	}
	dry, _ := cmd.Flags().GetBool("dry-run")
	if r.jsonOut && dry {
		return r.emitJSON(p)
	}
	if !r.jsonOut {
		r.renderPlan(p)
	}
	if q := cloneQuestion(p.Repo); len(p.Blockers) > 0 && q != "" && !dry && r.interactive() && !r.yes {
		if r.confirm(q) {
			opt.Clone = true
			if p, input, err = r.app.Plan(ctx, inv, e, agent.ID(in), opt); err != nil {
				return err
			}
		}
	}
	if len(p.Blockers) > 0 {
		return fmt.Errorf("cannot continue: %s", strings.Join(p.Blockers, "; "))
	}
	if dry {
		return nil
	}
	if !r.confirm("Proceed?") {
		if !r.interactive() && !r.yes {
			return errors.New("not confirmed: run interactively or pass --yes (plan shows the plan only)")
		}
		return errors.New("cancelled")
	}
	r.warnUnfinished(cmd)
	progress := func(s string) { r.printf("  • %s\n", s) }
	if r.jsonOut {
		progress = nil
	}
	res, err := r.app.Apply(ctx, p, input, progress)
	if err != nil {
		var ge *repos.GitError
		if errors.As(err, &ge) && p.Repo.Action == move.RepoClone {
			return fmt.Errorf("%w\nClone it yourself, then run again with --to <path> (or put it under %s)", err, opt.ReposDir)
		}
		return err
	}
	if r.jsonOut {
		return r.emitJSON(map[string]any{"plan": p, "result": res, "command": res.Command})
	}
	r.renderResult(p, res)
	if run, _ := cmd.Flags().GetBool("run"); run {
		if p.Options.App && len(p.Resume.Argv) > 0 {
			c := p.Resume
			command := proc.CommandContext(ctx, c.Argv[0], c.Argv[1:]...)
			command.Dir = c.Dir
			command.Env = append(host.Without(os.Environ(), c.Unset), c.Env...)
			return command.Run()
		}
		if len(p.Resume.Argv) == 0 {
			// The target refused its resume command (see the warning above).
			return errors.New("hopsesh moved the session but does not open it here: see the warning above")
		}
		l := app.Launch{Kind: termapp.KindSession, Run: p.Resume, Key: p.Placement.Key,
			Labels: termapp.Labels{Title: p.Title, Agent: p.Agent, Machine: app.LocalName()}}
		if res.PromptFile != "" && len(l.Run.Argv) > 1 {
			if b, err := os.ReadFile(res.PromptFile); err == nil {
				l.Run.Argv = append(l.Run.Argv[:len(l.Run.Argv)-1:len(l.Run.Argv)-1], string(b))
			}
		}
		if name, _ := cmd.Flags().GetString("terminal"); name != "" {
			return r.openElsewhere(ctx, name, l)
		}
		return r.runInThisTerminal(l)
	}
	return nil
}

// openElsewhere opens a launch in a new tab of the named terminal app.
func (r *run) openElsewhere(ctx context.Context, name string, l app.Launch) error {
	t, err := r.app.TerminalByID(name)
	if err != nil {
		return err
	}
	prog, err := os.Executable()
	if err != nil {
		return err
	}
	o, err := r.app.OpenInTerminal(ctx, prog, t, l)
	if err != nil {
		return err
	}
	if !r.jsonOut {
		if o.FellBack {
			r.printf("Opened in %s instead (%s).\n", o.Terminal, o.Reason)
		} else {
			r.printf("Opened in %s.\n", o.Terminal)
		}
	}
	return nil
}

// explainMissing adds unreachable machines to a "no session" error.
func explainMissing(err error, inv *app.Inventory) error {
	if !errors.Is(err, agent.ErrNotFound) {
		return err
	}
	var problems []string
	for _, m := range inv.Machines {
		if m.Status != app.StatusOK {
			problems = append(problems, m.Name+": "+m.Status)
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w (not reached: %s)", err, strings.Join(problems, ", "))
	}
	return err
}

func (r *run) renderPlan(p *move.Plan) {
	there := "here"
	if p.Target.Location != app.LocalName() {
		there = "on " + p.Target.Location
	}
	if p.Kind == move.KindContinue {
		r.printf("Continue %q from %s on %s in %s %s\n", p.Title, p.Continue.From, p.Source.Location, p.Agent, there)
	} else {
		r.printf("Move %q (%s) from %s to %s\n", p.Title, p.Agent, p.Source.Location, strings.TrimPrefix(there, "on "))
	}
	r.printf("  from      %s (%s)\n", p.Source.CWD, p.Key)
	r.printf("  to        %s\n", p.Target.CWD)
	if p.Placement.TargetStore != "" {
		r.printf("  store     %s\n", p.Placement.TargetStore)
	}
	if p.Options.TargetSession != "" {
		r.printf("  returning %s · account %s\n", p.Options.TargetSession, p.Options.TargetProfile)
	}
	guard := "protected until you move back"
	if r.app != nil {
		guard += " (" + r.app.Cfg.OriginalGuard() + ")"
	}
	if p.Unprotected {
		guard = "not protected: " + move.UnprotectedReason(p)
	}
	r.printf("  original  %s\n", map[bool]string{true: guard, false: "left alone"}[p.Options.Notify])
	switch p.Repo.Action {
	case move.RepoUse:
		r.printf("  repo      use %s", p.Repo.LocalPath)
	case move.RepoClone:
		r.printf("  repo      clone %s into %s", p.Repo.Remote, p.Repo.LocalPath)
	case move.RepoNeedsClone:
		r.printf("  repo      not here (%s)", p.Repo.Identity)
	case move.RepoDir:
		r.printf("  repo      the folder you chose")
	case move.RepoWorkspace:
		r.printf("  repos     a folder of %d, in %s", len(p.Repo.Members), p.Repo.LocalPath)
	default:
		if p.Repo.NoRemote {
			r.printf("  repo      none (a git repository without a remote)")
		} else {
			r.printf("  repo      none (not a git repository)")
		}
	}
	if p.Repo.Worktree != "" {
		r.printf(", worktree %s", p.Repo.Worktree)
	}
	r.printf("\n")
	for _, m := range p.Repo.Members {
		switch m.Action {
		case move.RepoUse:
			r.printf("            %s: use %s\n", m.Name(), m.LocalPath)
		case move.RepoClone:
			r.printf("            %s: clone %s into %s\n", m.Name(), m.Remote, m.LocalPath)
		default:
			r.printf("            %s: not here (%s)\n", m.Name(), m.Identity)
		}
	}
	if p.Sync != "" {
		r.printf("  code      %s\n", p.Sync)
	}
	if c := p.Continue; c != nil {
		r.renderComparison(c.Comparison)
		switch c.Relation {
		case move.RelationAppend:
			r.printf("  session   add the new work to %s here (%s)\n", c.AppendTo.Key, c.AppendTo.Title)
		default:
			r.printf("  session   a new %s session (%s)\n", p.Agent, c.Fidelity)
		}
		r.printf("  carries   %s\n", c.Report.Summary)
		r.printf("  capacity  %s\n", c.Report.ContextSummary())
		if c.Report.Archive != "" {
			r.printf("  archive   %s\n", c.Report.Archive)
		}
		if n := p.NativeCopy; n != nil {
			r.printf("  also      keeps the %s session there byte for byte, so going back to %s adds only the new work\n", n.Agent, n.Agent)
		}
	} else {
		r.printf("  files     %d (%s)\n", len(p.Files.Files), move.Human(p.Bytes))
	}
	if g := p.Graph; g != nil {
		r.printf("  tree      %d session(s) in graph", len(g.Nodes))
		if len(g.SharedNotes) > 0 {
			r.printf(" · %d shared note(s)", len(g.SharedNotes))
		}
		r.printf("\n")
		for _, np := range g.Nodes {
			if np.SourceID == g.RootID {
				continue
			}
			state := np.Action
			if np.Skipped {
				state = "skipped: " + np.SkipReason
			}
			r.printf("            [%s] %s (%s → %s · %s · %s)\n", nonEmpty(string(np.Edge), "child"), nonEmpty(np.Title, nonEmpty(np.Name, string(np.SourceID))), shortID(np.SourceID), shortID(np.TargetID), np.TargetCWD, state)
		}
	}
	for _, w := range p.Warnings {
		r.printf("  ! %s\n", w)
	}
	for _, b := range p.Blockers {
		r.printf("  ✗ %s\n", b)
	}
	if p.ReviewNewSession {
		r.printf("  This does not mean you changed accounts. To review a fresh session on the same lineage branch, remove --target-session and add --new-session. Keep the selected destination account. Both original sessions are preserved; independent destination work still requires --keep-both.\n")
	}
	if p.Continue != nil && (p.Conflict != "" || p.Options.Conflict == move.ConflictKeepBoth) {
		if p.Options.Conflict == move.ConflictKeepBoth {
			r.printf("  outcome   create a separate %s session; both originals preserved. Destination-only work is not combined.\n", p.Agent)
		} else {
			r.printf("  review    add --keep-both to review a separate %s session; both originals preserved.\n", p.Agent)
		}
		r.printf("  cancel    declining confirmation changes neither original.\n")
	}
}

func (r *run) renderComparison(c *move.Comparison) {
	if c == nil {
		return
	}
	if c.Verified {
		r.printf("  comparison %s · %d shared revisions · up to 2 sample messages per side\n", comparisonLine(c.Reason, 240), c.SharedRevisions)
	} else {
		r.printf("  comparison unavailable · %s\n", comparisonLine(c.Reason, 240))
	}
	for _, side := range []struct {
		label string
		data  move.ComparisonSide
	}{{"source", c.Source}, {"destination", c.Destination}} {
		s, id := side.data, side.data.Identity
		agentName := id.AgentName
		if agentName == "" {
			agentName = string(id.Agent)
		}
		profile := id.ProfileName
		if profile == "" {
			profile = id.Profile
		}
		if profile == "" {
			profile = "Default account"
		}
		machine := id.Machine
		if machine == "" {
			machine = id.MachineID
		}
		r.printf("  %s %s · %s on %s · %q\n", side.label, comparisonLine(agentName, 120), comparisonLine(profile, 120), comparisonLine(machine, 120), comparisonLine(id.Title, 160))
		r.printf("    session %s\n", comparisonLine(id.Key.String(), 0))
		if id.MachineID != "" && id.MachineID != machine {
			r.printf("    endpoint %s\n", comparisonLine(id.MachineID, 0))
		}
		if !c.Verified || !s.ExclusiveKnown {
			r.printf("    unique work unknown · %s\n", comparisonLine(s.Reason, 240))
			if s.PreviewBasis != "saved-history" {
				continue
			}
		} else {
			r.printf("    unique: %d revisions · %d records · %d messages (%d user, %d assistant) · %d tools · %d other\n", s.Revisions, s.Counts.Nodes, s.Counts.Messages, s.Counts.UserMessages, s.Counts.AssistantMessages, s.Counts.Tools, s.Counts.Other)
		}
		if s.PreviewBasis == "saved-history" {
			r.printf("    Recent saved messages; relationship unverified, not proof of unique work\n")
		}
		shown, shortened := 0, s.Truncated || s.PreviewOmitted > 0
		for _, sample := range s.Preview {
			if sample.Role != "user" && sample.Role != "assistant" || sample.Text == "" {
				continue
			}
			if shown == 2 {
				shortened = true
				break
			}
			text := comparisonLine(sample.Text, 240)
			shortened = shortened || sample.Truncated || text != comparisonLine(sample.Text, 0)
			r.printf("    %s: %s\n", sample.Role, text)
			shown++
		}
		if shortened || s.Counts.Messages > shown {
			if s.PreviewBasis == "saved-history" {
				r.printf("    saved history excerpts shortened or omitted; unique work remains unknown\n")
			} else {
				r.printf("    excerpts shortened or omitted; counts above are exact\n")
			}
		}
	}
}

// Core previews are allowlisted; terminal presentation also keeps identity and
// excerpts on one line and excludes control/format characters.
func comparisonLine(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if limit > 0 {
		runes := []rune(s)
		if len(runes) > limit {
			s = string(runes[:limit-1]) + "…"
		}
	}
	return s
}

func (r *run) renderResult(p *move.Plan, res *move.Result) {
	if p.NoWork {
		r.printf("\n✓ Conversation already synchronized; lineage receipts updated. 0 new messages, 0 transfers.\n")
	} else if p.Kind == move.KindContinue {
		r.printf("\n✓ %q is prepared for %s.\n", p.Title, p.Agent)
		r.printf("  %s\n", p.ContinuationHint())
	} else {
		r.printf("\n✓ %q is on this machine: %d file(s), %s.\n", p.Title, res.Files, move.Human(res.Bytes))
	}
	if res.Secrets.Total > 0 {
		verb := "found (not redacted)"
		if p.Options.Redact {
			verb = "redacted"
		}
		r.printf("  %d likely secret(s) %s.\n", res.Secrets.Total, verb)
	}
	switch {
	case res.PushError != "":
		r.printf("  ! Could not push on %s: %s\n", p.Source.Location, res.PushError)
	case res.Pushed != "":
		r.printf("  Pushed %s on %s.\n", p.Repo.SourceBranch, p.Source.Location)
	}
	if res.SyncNote != "" {
		r.printf("  Code: %s.\n", res.SyncNote)
	}
	if res.Graph != nil {
		r.printf("  Tree: %d session(s) written", len(res.Graph.Nodes))
		if len(res.Graph.NotePaths) > 0 {
			r.printf(", %d shared note(s)", len(res.Graph.NotePaths))
		}
		r.printf(".\n")
	}
	for _, w := range res.Warnings {
		r.printf("  ! %s\n", w)
	}
	r.printf("  Undo with: hopsesh undo %s\n\n", res.Journal)
	if res.Command != "" {
		r.printf("Continue it:\n\n  %s\n", res.Command)
	} else if p.Placement.Key.Agent == "grok" {
		r.printf("Open it in the Grok Build desktop app.\n")
	} else if p.Placement.TargetStore == "antigravity" {
		r.printf("Open it in the Antigravity desktop app.\n")
	} else if p.Placement.TargetStore != "" {
		r.printf("Open it in %s.\n", p.Placement.TargetStore)
	} else {
		r.printf("Continue it:\n\n  %s\n", res.Command)
	}
	if res.Notice != "" {
		r.printf("\nThe original:\n  %s\n", res.Notice)
	}
	r.offerSkill()
}

// folderChange reports whether a pull only changes a session's folder: it is on this
// machine, continues in its own agent and account folder, --to names a folder, and no
// separate copy is asked for.
func (r *run) folderChange(inv *app.Inventory, e app.Entry, in agent.ID, o move.Options) bool {
	m := inv.Machine(e.Machine)
	if o.TargetStore != "" || m == nil || !m.Local || (in != "" && in != e.Agent) {
		return false
	}
	if mod, ok := r.app.Module(e.Agent); ok {
		if sel, ok := mod.(agent.StoreSelector); ok {
			if st, ok := m.InstallProfile(e.Agent, e.Session.Key.Profile); ok {
				if sel.TargetStoreFor(st, o.App, o.TargetStore) != sel.SessionStoreOf(e.Session) {
					return false
				}
			}
		}
	}
	return o.TargetDir != "" &&
		(o.TargetProfile == "" || o.TargetProfile == e.Session.Key.Profile) &&
		!o.Fork && !o.NewReplica && o.TargetSession == "" && r.app.CanChangeDir(inv, e)
}

// cloneQuestion asks to clone what the plan cannot go ahead without ("" when nothing).
func cloneQuestion(r move.RepoPlan) string {
	if r.Action == move.RepoNeedsClone {
		return fmt.Sprintf("Clone %s into %s now?", r.Identity, r.LocalPath)
	}
	var names []string
	for _, m := range r.Members {
		if m.Action == move.RepoNeedsClone {
			names = append(names, m.Name())
		}
	}
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("Clone %s into %s now?", strings.Join(names, " and "), r.LocalPath)
}
