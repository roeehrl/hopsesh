package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/roeehrl/hopsesh/internal/core/move"
)

// unfinishedLine says what an unfinished transfer left and how to remove it.
func unfinishedLine(u move.Unfinished) string {
	why := "it was stopped part way"
	if u.Failure != "" {
		why = "it failed and left what it wrote"
	}
	return fmt.Sprintf("%s (%s): %s, leaving %d change(s); run %s", u.Title, u.Time.Local().Format("2 Jan 15:04"), why, u.Changes, u.UndoCommand())
}

// warnUnfinished tells, on stderr, about transfers an earlier run left part way, before
// another one starts.
func (r *run) warnUnfinished(cmd *cobra.Command) {
	us, err := r.app.Unfinished()
	if err != nil {
		return
	}
	for _, u := range us {
		fmt.Fprintf(cmd.ErrOrStderr(), "note: an earlier transfer is unfinished: %s\n", unfinishedLine(u))
	}
}
