package cli

import (
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

func cleanupCmd() *cobra.Command {
	var dryRun, del, force bool
	cmd := &cobra.Command{
		Use:   "cleanup [machine:][agent/]<id-or-title>",
		Short: "Archive (or delete) the old copies of a session you continue elsewhere (undoable)",
		Long: `Name the copy of a session you continue (or any copy of it: one that moved on is followed to
where it went). hopsesh finds the other copies of that conversation on this machine and the
machines you allowed, in every agent (older Claude Code, Codex, OpenCode and Grok Build
copies, Antigravity originals in the app and agy), with their sub-sessions, subagents and
forks, plus the leftovers of pulls of it that did not finish, and shows a plan first.

Only copies the one you continue grows from are offered. A copy newer than it is never
touched, nor is the copy you continue. A copy open in its agent or its desktop app is
refused, even with --force: close it there first. A copy with work the one you continue
does not have, on a separate branch, or unblocked after it moved on is skipped unless
--force.

By default the copies are archived: on this machine into hopsesh's journal, on another
machine beside themselves (<file>.hopsesh-archived-<id>); hopsesh undo <journal> brings
them back. --delete removes them for good instead. Either way the copy you continue stops
offering to return to them. A failed pull's leftovers are removed by undoing its journal.

A copy whose transcript was deleted (Claude Desktop deletes it and leaves hopsesh's lineage
files) is offered with the others: its lineage files are archived. Naming such a copy works
too: nothing continues its conversation any more, so its other copies are taken only with
--force, and its own lineage files go only together with every copy they name.

Antigravity and Grok Build copies on another machine are cleaned up by running hopsesh
cleanup there. Copies whose lineage acknowledgement is still pending are named: run
hopsesh lineage retry <journal> first.`,
		Example: `  hopsesh cleanup cf37ca3d --dry-run          # the plan, nothing changed
  hopsesh cleanup cf37ca3d --dry-run --json   # the plan as JSON
  hopsesh cleanup cf37ca3d --yes              # archive without asking
  hopsesh cleanup cf37ca3d --delete           # delete for good, after confirming
  hopsesh undo <journal>                      # bring archived copies back`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := newRun(cmd)
			if err != nil {
				return err
			}
			defer r.app.Catalog.Close()
			ref := app.ParseRef(args[0])
			// Every allowed machine: copies may be anywhere.
			inv := r.scanWith(cmd, "", app.ScanOptions{NoCache: true, SkipGit: true})
			defer inv.Close()
			opts := app.CopyCleanupOptions{Delete: del, Force: force}
			ctx, cancel := ctxTimeout(5)
			defer cancel()
			var plan *app.CopyCleanupPlan
			named, err := inv.Find(ref)
			switch {
			case errors.Is(err, agent.ErrNotFound):
				// A copy whose transcript was deleted is found from the lineage left of it.
				if p, gerr := r.app.PlanGoneCopyCleanup(ctx, inv, ref, opts); gerr == nil {
					plan, err = p, nil
				} else if !errors.Is(gerr, agent.ErrNotFound) {
					err = gerr
				}
			case err == nil:
				plan, err = r.app.PlanCopyCleanup(ctx, inv, named, opts)
			}
			if err != nil {
				return err
			}
			if dryRun || plan.Actionable() == 0 {
				if r.jsonOut {
					return r.emitJSON(map[string]any{"plan": plan, "dryRun": dryRun})
				}
				printCleanupPlan(r, plan)
				if !dryRun {
					r.printf("Nothing to clean up.\n")
				}
				return nil
			}
			if !r.jsonOut {
				printCleanupPlan(r, plan)
			}
			verb := "Archive"
			if del {
				verb = "Permanently delete"
			}
			if !r.confirm(fmt.Sprintf("%s %d item(s)?", verb, plan.Actionable())) {
				if r.jsonOut {
					_ = r.emitJSON(map[string]any{"plan": plan, "confirmed": false})
				}
				return errors.New("not confirmed: run interactively or pass --yes")
			}
			res, err := r.app.CleanupCopies(ctx, inv, plan, opts)
			if r.jsonOut {
				if e := r.emitJSON(map[string]any{"plan": plan, "result": res}); e != nil {
					return e
				}
			} else if res != nil {
				printCleanupResult(r, res)
			}
			if err != nil {
				return err
			}
			if res != nil && len(res.Failed) > 0 {
				return fmt.Errorf("%d item(s) were not cleaned up", len(res.Failed))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "show the plan only; change nothing")
	cmd.Flags().BoolVar(&del, "delete", false, "delete the copies for good instead of archiving them (not undoable)")
	cmd.Flags().BoolVar(&force, "force", false, "also take copies hopsesh cannot prove are covered (never open or newer ones)")
	cmd.Flags().Bool("yes", false, "go ahead without asking")
	cmd.Flags().Bool("json", false, "output JSON")
	return cmd
}

func printCleanupPlan(r *run, p *app.CopyCleanupPlan) {
	if p.Active.Gone {
		r.printf("%s on %s (%s) was deleted; cleaning up after it.\n", p.Active.Key, p.Active.Machine, p.Active.AgentName)
	} else {
		r.printf("Keeping %s on %s (%s, %q).\n", p.Active.Key, p.Active.Machine, p.Active.AgentName, p.Active.Title)
	}
	for _, n := range p.Notes {
		r.printf("note: %s\n", n)
	}
	if len(p.Unreached) > 0 {
		r.printf("note: not reached, so copies there are not listed: %s\n", strings.Join(p.Unreached, ", "))
	}
	if len(p.Items) == 0 {
		return
	}
	tw := tabwriter.NewWriter(r.out, 0, 2, 2, ' ', 0)
	fmt.Fprintln(tw, "ACTION\tWHAT\tMACHINE\tRELATION\tDETAIL")
	for _, it := range p.Items {
		what := it.Key
		switch it.Kind {
		case "leftover":
			what = "journal " + it.Journal
		case "gone":
			what += " (lineage files)"
		}
		detail := it.Title
		if len(it.Children) > 0 {
			detail += fmt.Sprintf(" (+%d sub-session(s))", len(it.Children))
		}
		if it.Action == app.CleanupSkip || it.Kind == "leftover" || it.Kind == "gone" {
			detail = it.Reason
			if it.NeedsForce {
				detail += " (--force takes it)"
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", it.Action, what, nonEmpty(it.Machine, "-"), it.Relation, detail)
	}
	_ = tw.Flush()
}

func printCleanupResult(r *run, res *app.CopyCleanupResult) {
	for _, d := range res.Done {
		switch {
		case d.Kind == "leftover":
			r.printf("Undid the unfinished pull %s.\n", d.Journal)
		case d.Kind == "gone" && res.Mode == app.CleanupDelete:
			r.printf("Deleted the lineage files left of %s on %s.\n", d.Key, d.Machine)
		case d.Kind == "gone":
			r.printf("Archived the lineage files left of %s on %s.\n", d.Key, d.Machine)
		case res.Mode == app.CleanupDelete:
			r.printf("Deleted %s on %s.\n", d.Key, d.Machine)
		default:
			r.printf("Archived %s on %s.\n", d.Key, d.Machine)
		}
	}
	for _, f := range res.Failed {
		r.printf("Not cleaned up: %s: %s\n", nonEmpty(f.Key, f.Journal), f.Error)
	}
	for _, w := range res.Warnings {
		r.printf("warning: %s\n", w)
	}
	if res.Journal != "" {
		if res.Mode == app.CleanupDelete {
			r.printf("Deleted for good; hopsesh undo %s restores only the lineage records.\n", res.Journal)
		} else {
			r.printf("Undo: hopsesh undo %s\n", res.Journal)
		}
	}
}
