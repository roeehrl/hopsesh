package cli

import (
	"github.com/roeehrl/hopsesh/internal/app"
)

// lineageFlagUsage is the --lineage flag of the commands whose JSON carries sessions.
const lineageFlagUsage = "with --json: include each session's full lineage (every revision and state); without it, lineage has counts and the latest revision only"

// entryJSON is an entry as JSON output shows it: its lineage is a summary unless the full
// manifest was asked for (the outer lineage field hides app.Entry's).
type entryJSON struct {
	app.Entry
	Lineage any `json:"lineage,omitempty"`
}

type itemJSON struct {
	app.Item
	Entry entryJSON `json:"entry"`
}

type groupJSON struct {
	app.Group
	Items []itemJSON `json:"items"`
}

func toEntryJSON(e app.Entry, full bool) entryJSON {
	out := entryJSON{Entry: e}
	switch {
	case e.Lineage == nil:
	case full:
		out.Lineage = e.Lineage
	default:
		out.Lineage = e.Lineage.Summary()
	}
	return out
}

func toGroupsJSON(groups []app.Group, full bool) []groupJSON {
	if groups == nil {
		return nil
	}
	out := make([]groupJSON, len(groups))
	for i, g := range groups {
		out[i] = groupJSON{Group: g, Items: make([]itemJSON, len(g.Items))}
		for j, it := range g.Items {
			out[i].Items[j] = itemJSON{Item: it, Entry: toEntryJSON(it.Entry, full)}
		}
	}
	return out
}
