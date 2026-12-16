package cli

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/roeehrl/hopsesh/internal/app"
)

func unblockCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "unblock [<agent>/]<id-or-title>",
		Short: "Let a moved session's original take new prompts again (removes its block or advice)",
		Long: `After a move, hopsesh blocks (or advises against) new prompts in the copy left behind, so
the moved copy stays the one source of truth and moving back is a clean return. Moving back
removes the block by itself.

unblock removes it from one original now. If you continue there, the two copies diverge:
moving back later needs a comparison or a separate fork instead of a clean return.
--restore puts the block back. Run it on the machine where the original is.`,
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
			if e.Machine != app.LocalName() {
				return fmt.Errorf("the original is on %s: run hopsesh unblock there", e.Machine)
			}
			restore, _ := cmd.Flags().GetBool("restore")
			tree, _ := cmd.Flags().GetBool("tree")
			if restore {
				if tree {
					keys, err := r.app.RestoreTreeBlock(cmd.Context(), inv, e)
					if err != nil {
						return err
					}
					if r.jsonOut {
						return r.emitJSON(map[string]any{"restored": keys})
					}
					r.printf("The block is back on %q and %d session(s) in its tree until you move back here.\n", e.Session.Title, len(keys))
					return nil
				}
				if err := r.app.RestoreBlock(e.Session.Key); err != nil {
					return err
				}
				if r.jsonOut {
					return r.emitJSON(map[string]any{"restored": []any{e.Session.Key}})
				}
				r.printf("The block is back on %q until you move it back here.\n", e.Session.Title)
				return nil
			}
			if tree {
				if !r.confirm(fmt.Sprintf("Remove movement blocks from %q and all moved sub-sessions/forks in its tree?", e.Session.Title)) {
					return errors.New("not unblocked (use --yes to confirm without asking)")
				}
				keys, err := r.app.ReleaseTree(cmd.Context(), inv, e)
				if err != nil {
					return err
				}
				if r.jsonOut {
					return r.emitJSON(map[string]any{"unblocked": keys})
				}
				r.printf("Unblocked %d session(s) in tree %q. hopsesh unblock --restore --tree %s puts the blocks back.\n", len(keys), e.Session.Title, args[0])
				return nil
			}
			n := e.Departure
			if n == nil {
				n = e.Movement
			}
			if n == nil || n.Operation == "" {
				return errors.New("this session was not moved away: nothing to unblock")
			}
			if r.app.Released(e.Session.Key, n.Operation) {
				if r.jsonOut {
					return r.emitJSON(map[string]any{"unblocked": []any{e.Session.Key}, "alreadyUnblocked": true})
				}
				r.printf("%q is already unblocked.\n", e.Session.Title)
				return nil
			}
			where := n.AgentName + " on " + n.Machine
			r.printf("%q was moved to %s; that copy stays the active one.\n", e.Session.Title, where)
			r.printf("If you continue here, the two copies diverge, and moving back will need a comparison, or keeping both as separate conversations, instead of a clean return.\n")
			if !r.confirm("Remove the block from this original?") {
				return errors.New("not unblocked (use --yes to confirm without asking)")
			}
			if err := r.app.ReleaseOriginal(e.Session.Key, n.Operation); err != nil {
				return err
			}
			if r.jsonOut {
				return r.emitJSON(map[string]any{"unblocked": []any{e.Session.Key}})
			}
			r.printf("Unblocked. hopsesh unblock --restore %s puts the block back.\n", args[0])
			return nil
		},
	}
	cmd.Flags().Bool("restore", false, "put the block back")
	cmd.Flags().Bool("tree", false, "apply across the root and all moved child sub-sessions and forks")
	cmd.Flags().Bool("yes", false, "do not ask for confirmation")
	cmd.Flags().Bool("json", false, "output JSON")
	return cmd
}
