package antigravity

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// listingSalt versions the summaries the listing cache keeps.
const listingSalt = "antigravity-summary-1"

// List lists every store's conversations but subagents', which are counted on the
// conversation that started them. A store's summaries cache says which conversations are
// subagents' and gives titles and folders; each listed conversation's own database is
// read too (and kept in the listing cache until its files change), for its prompts and to
// check its format. A conversation in a format hopsesh does not read is listed from the
// cache, with a note in Listing.Errors, and is read only.
func (m *Module) List(ctx context.Context, h agent.Host, in agent.Install) (agent.Listing, error) {
	if err := versionGate(in); err != nil {
		return agent.Listing{}, err
	}
	if _, err := sqlOf(h); err != nil {
		// Nothing to read with. A peer's package has no databases, so nothing is missing;
		// where there are some, say why none is listed.
		for _, s := range stores(h, in) {
			if convs, cerr := conversations(h, s); cerr == nil && len(convs) > 0 {
				return agent.Listing{}, err
			}
		}
		return agent.Listing{}, nil
	}
	var l agent.Listing
	for _, s := range stores(h, in) {
		if err := m.listStore(ctx, h, in, s, &l); err != nil {
			return l, err
		}
	}
	sort.SliceStable(l.Sessions, func(i, j int) bool { return l.Sessions[i].LastActivity.After(l.Sessions[j].LastActivity) })
	return l, nil
}

func (m *Module) listStore(ctx context.Context, h agent.Host, in agent.Install, s store, l *agent.Listing) error {
	convs, err := conversations(h, s)
	if err != nil || len(convs) == 0 {
		return err
	}
	rows := summaries(ctx, h, s)
	notes := annotationInfos(h, s)
	parent := map[string]string{}
	read := map[string]conv{} // conversations the cache lacks, read now
	for sid := range convs {
		if r, ok := rows[sid]; ok {
			if r.child() {
				parent[sid] = r.Parent
			}
			continue
		}
		c, err := readConv(ctx, h, s.db(h, sid))
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, errFormat) {
				l.Sessions = append(l.Sessions, bareSummary(h, in, convs[sid]))
			}
			l.Errors = append(l.Errors, agent.SessionError{Path: s.db(h, sid), Err: err})
			continue
		}
		read[sid] = c
		if c.child() {
			parent[sid] = c.Trajectory.ParentID
		}
	}
	subagents := countSubagents(parent)
	for _, sid := range sortedIDs(convs) {
		if _, child := parent[sid]; child {
			continue
		}
		f := convs[sid]
		if c, ok := read[sid]; ok {
			sum := summaryOf(h, in, f, summaryRow{}, c, readAnnotation(h, s, sid, notes), subagents[sid])
			l.Sessions = append(l.Sessions, sum)
			continue
		}
		row := rows[sid]
		if row.ID == "" {
			continue // unread above, and noted
		}
		note := notes[sid]
		sig := fmt.Sprintf("%s|%s|%s|%s|%d|%s", fileSig(f.DB), fileSig(f.WAL), fileSig(note), row.raw, subagents[sid], in.ProfileID())
		sum, err := agent.ListingSummaryKey(ctx, h, s.db(h, sid), sig, listingSalt, func() (*agent.Summary, error) {
			c, err := readConv(ctx, h, s.db(h, sid))
			if err != nil {
				return nil, err
			}
			sum := summaryOf(h, in, f, row, c, readAnnotation(h, s, sid, notes), subagents[sid])
			return &sum, nil
		})
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Listed from the cache alone, and noted: a format hopsesh does not read, or a
			// database it cannot open now.
			l.Sessions = append(l.Sessions, summaryOf(h, in, f, row, conv{}, readAnnotation(h, s, sid, notes), subagents[sid]))
			l.Errors = append(l.Errors, agent.SessionError{Path: s.db(h, sid), Err: err})
			continue
		}
		l.Sessions = append(l.Sessions, *sum)
	}
	return nil
}

// summaryOf is a conversation as hopsesh lists it, from its summaries row and its own
// database (either may be empty).
func summaryOf(h agent.Host, in agent.Install, f *dbFile, row summaryRow, c conv, note string, subagents int) agent.Summary {
	sid := agent.SessionID(f.ID)
	sum := agent.Summary{
		Key:          agent.SessionKey{Agent: id, Profile: in.ProfileID(), Session: sid},
		Path:         anchorOf(h, in, sid),
		Size:         c.Messages,
		Subagents:    subagents,
		LastPrompt:   clip(agent.PreviewText(c.Last)),
		LastActivity: latest(row.Modified, c.LastActivity),
		Kinds:        f.Store.kinds(),
	}
	if sum.LastActivity.IsZero() {
		sum.LastActivity = latest(f.DB.ModTime(), modTime(f.WAL))
	}
	if len(c.Trajectory.Workspaces) > 0 {
		sum.CWD = uriPath(h, c.Trajectory.Workspaces[0])
		sum.GitBranch = c.Trajectory.Branch
	}
	if sum.CWD == "" && row.Workspace != "" {
		sum.CWD = uriPath(h, row.Workspace)
	}
	// The title the person set, else the one Antigravity made (its cache repeats the first
	// prompt when it made none), else the first prompt's.
	firstPrompt := c.First
	if firstPrompt == "" {
		firstPrompt = row.Preview
	}
	switch {
	case note != "":
		sum.Title, sum.TitleSource = note, "custom"
	case row.Title != "" && strings.TrimSpace(row.Title) != strings.TrimSpace(row.Preview):
		sum.Title, sum.TitleSource = row.Title, "generated"
	default:
		if t := agent.PromptTitle(firstPrompt); t != "" {
			sum.Title, sum.TitleSource = t, "prompt"
		}
	}
	if lab, orig, ok := agent.StripLegacyLabel(sum.Title); ok {
		sum.LegacyLabel, sum.Title = &lab, orig
	}
	return sum
}

// bareSummary is a conversation known only by its file: one whose format hopsesh does
// not read, missing from the summaries cache.
func bareSummary(h agent.Host, in agent.Install, f *dbFile) agent.Summary {
	return summaryOf(h, in, f, summaryRow{}, conv{}, "", 0)
}

// countSubagents counts each root conversation's descendants, from each child's parent.
func countSubagents(parent map[string]string) map[string]int {
	out := map[string]int{}
	for sid := range parent {
		p, seen := parent[sid], map[string]bool{sid: true}
		for {
			up, child := parent[p]
			if !child || seen[p] {
				break
			}
			seen[p] = true
			p = up
		}
		if p != "" {
			out[p]++
		}
	}
	return out
}

func sortedIDs(convs map[string]*dbFile) []string {
	out := make([]string, 0, len(convs))
	for sid := range convs {
		out = append(out, sid)
	}
	sort.Strings(out)
	return out
}

func fileSig(fi fs.FileInfo) string {
	if fi == nil {
		return "-"
	}
	return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
}

func modTime(fi fs.FileInfo) time.Time {
	if fi == nil {
		return time.Time{}
	}
	return fi.ModTime()
}

func latest(ts ...time.Time) time.Time {
	var out time.Time
	for _, t := range ts {
		if t.After(out) {
			out = t
		}
	}
	return out.UTC()
}

// clip shortens a prompt for a listing.
func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		return string(r[:199]) + "…"
	}
	return s
}
