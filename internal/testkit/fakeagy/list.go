package fakeagy

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
)

// Check opens a conversation's database read only and checks that it reads in the format
// hopsesh reads: database version 1, step format 0, and every step, its metadata, the
// trajectory and each generation decoding with package pb's schema. It returns the
// conversation's step count.
func Check(file string) (steps int, err error) {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file)+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var v int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		return 0, err
	}
	if v != 1 {
		return 0, fmt.Errorf("unsupported database version %d", v)
	}
	rows, err := db.Query(`SELECT idx, step_format, metadata, step_payload FROM steps ORDER BY idx`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var idx, format int
		var meta, payload []byte
		if err := rows.Scan(&idx, &format, &meta, &payload); err != nil {
			return 0, err
		}
		if format != 0 {
			return 0, fmt.Errorf("step %d: unsupported step format %d", idx, format)
		}
		if err := pb.Check(payload, pb.StepMessage); err != nil {
			return 0, fmt.Errorf("step %d: %w", idx, err)
		}
		if meta != nil {
			if err := pb.Check(meta, "exa.cortex_pb.CortexStepMetadata"); err != nil {
				return 0, fmt.Errorf("step %d: %w", idx, err)
			}
		}
		steps++
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	var traj []byte
	switch err := db.QueryRow(`SELECT data FROM trajectory_metadata_blob WHERE id = 'main'`).Scan(&traj); {
	case err == sql.ErrNoRows:
	case err != nil:
		return 0, err
	default:
		if err := pb.Check(traj, pb.TrajectoryMessage); err != nil {
			return 0, err
		}
	}
	gens, err := db.Query(`SELECT data FROM gen_metadata ORDER BY idx`)
	if err != nil {
		return 0, err
	}
	defer gens.Close()
	for gens.Next() {
		var g []byte
		if err := gens.Scan(&g); err != nil {
			return 0, err
		}
		if err := pb.Check(g, pb.GeneratorMessage); err != nil {
			return 0, err
		}
	}
	return steps, gens.Err()
}

// listed is a conversation as `agy conversations list` shows it.
type listed struct {
	id, title, status string
	size              int64
	modified          time.Time
}

// list prints agy's own store's conversations: every database in its conversations
// folder (subagents' too), with its size (the database and its -wal), its time, and its
// title and status from the summaries cache ("(untitled)" and "idle" without one, as agy
// 1.6.1 shows a conversation the cache does not have).
func (p Proc) list(a args) int {
	if len(a.positional) != 2 {
		fmt.Fprintln(p.Stderr, notImplemented("agy "+strings.Join(a.positional, " ")))
		return 2
	}
	store := filepath.Join(p.geminiDir(a), string(CLI))
	entries, _ := os.ReadDir(filepath.Join(store, "conversations"))
	rows := summaryRows(filepath.Join(store, "conversation_summaries.db"))
	var convs []listed
	var total int64
	for _, e := range entries {
		sid, ok := strings.CutSuffix(e.Name(), ".db")
		if !ok || !e.Type().IsRegular() {
			continue
		}
		fi, err := e.Info()
		if err != nil {
			continue
		}
		c := listed{id: sid, size: fi.Size(), modified: fi.ModTime(), title: "(untitled)", status: "idle"}
		if w, err := os.Stat(filepath.Join(store, "conversations", sid+".db-wal")); err == nil {
			c.size += w.Size()
			if w.ModTime().After(c.modified) {
				c.modified = w.ModTime()
			}
		}
		if r, ok := rows[sid]; ok {
			if r.title != "" {
				c.title = r.title
			}
			if r.status != "" {
				c.status = r.status
			}
		}
		total += c.size
		convs = append(convs, c)
	}
	if len(convs) == 0 {
		fmt.Fprintln(p.Stdout, "No saved conversations found.")
		return 0
	}
	// As agy 1.6.1 sorts: by size, largest first, then newest first; by age, oldest first;
	// then by id.
	sort.Slice(convs, func(i, j int) bool {
		ci, cj := convs[i], convs[j]
		if a.sort == "age" {
			if !ci.modified.Equal(cj.modified) {
				return ci.modified.Before(cj.modified)
			}
		} else {
			if ci.size != cj.size {
				return ci.size > cj.size
			}
			if !ci.modified.Equal(cj.modified) {
				return ci.modified.After(cj.modified)
			}
		}
		return ci.id < cj.id
	})
	fmt.Fprintf(p.Stdout, "Saved conversations: %d (total %s)\n\n", len(convs), humanSize(total))
	all := len(convs)
	if a.limit > 0 && len(convs) > a.limit {
		convs = convs[:a.limit]
	}
	tw := tabwriter.NewWriter(p.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSIZE\tMODIFIED\tSTATUS\tTITLE")
	for _, c := range convs {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", c.id, humanSize(c.size), c.modified.Local().Format("2006-01-02 15:04"), c.status, c.title)
	}
	tw.Flush()
	if len(convs) < all {
		fmt.Fprintf(p.Stdout, "\nShowing %d of %d conversations (use --limit 0 to show all).\n", len(convs), all)
	}
	return 0
}

type summary struct{ title, status string }

// summaryRows reads a store's summaries cache (none when it does not read).
func summaryRows(file string) map[string]summary {
	if _, err := os.Stat(file); err != nil {
		return nil
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file)+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil
	}
	defer db.Close()
	rows, err := db.Query(`SELECT conversation_id, title, status FROM conversation_summaries`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string]summary{}
	for rows.Next() {
		var id, title, status string
		if rows.Scan(&id, &title, &status) == nil {
			out[id] = summary{title: strings.Join(strings.Fields(title), " "), status: runStatus(status)}
		}
	}
	return out
}

// runStatus is a cache status as the list shows it ("CASCADE_RUN_STATUS_IDLE" → "idle").
func runStatus(s string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(s, "CASCADE_RUN_STATUS_"), "_", " "))
}

// humanSize is a size as the list shows it.
func humanSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
	return fmt.Sprintf("%.1f GB", float64(n)/(1024*1024*1024))
}
