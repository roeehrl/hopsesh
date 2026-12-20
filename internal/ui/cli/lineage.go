package cli

import (
	"fmt"

	"github.com/roeehrl/hopsesh/internal/app"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/spf13/cobra"
)

func lineageCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "lineage", Short: "Inspect or archive session lineage metadata"}
	archive := &cobra.Command{Use: "archive [machine:][agent/]<id-or-title>", Short: "Archive unsupported lineage; preserve the native conversation (undoable)", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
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
		ctx, cancel := ctxTimeout(1)
		defer cancel()
		j, err := r.app.ArchiveLineage(ctx, inv, e)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Archived unsupported lineage; native session preserved. Undo: hopsesh undo %s\n", j.ID)
		return err
	}}
	var skipConflicts bool
	retry := &cobra.Command{Use: "retry <journal-id>", Short: "Retry pending lineage acknowledgments without writing conversation bytes",
		Long: `Writes the lineage acknowledgements (receipts) a move or continuation could not write beside
its source session at the time, for example because that machine was offline. Conversation
bytes are never written. The journal id is the one the move printed, or see hopsesh undo --list.

A receipt whose session now records a branch that neither leads to nor grows from the
receipt's is a conflict: the retry stops there and says so. --skip-conflicts drops such
receipts (the session keeps the lineage it has; nothing is written for them) and writes
the rest.`,
		Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
			r, err := newRun(cmd)
			if err != nil {
				return err
			}
			defer r.app.Catalog.Close()
			ctx, cancel := ctxTimeout(2)
			defer cancel()
			res, err := r.app.RecoverReceiptsWith(ctx, args[0], journal.RecoverOptions{SkipConflicts: skipConflicts})
			if r.jsonOut && res != nil {
				out := struct {
					*app.ReceiptRecovery
					OK    bool   `json:"ok"`
					Error string `json:"error,omitempty"`
				}{ReceiptRecovery: res, OK: err == nil}
				if err != nil {
					out.Error = err.Error()
				}
				if e := r.emitJSON(out); e != nil {
					return e
				}
				return err
			}
			if err != nil {
				return err
			}
			msg := "Lineage acknowledgments recovered; conversation bytes preserved."
			if res.Skipped > 0 {
				msg = fmt.Sprintf("Lineage acknowledgments recovered (%d conflicting one(s) dropped); conversation bytes preserved.", res.Skipped)
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), msg)
			return err
		}}
	retry.Flags().BoolVar(&skipConflicts, "skip-conflicts", false, "drop receipts whose session's lineage went another way since, instead of stopping at them")
	retry.Flags().Bool("json", false, "output JSON")
	cmd.AddCommand(archive, retry)
	return cmd
}
