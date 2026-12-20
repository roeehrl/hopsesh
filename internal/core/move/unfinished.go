package move

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/journal"
)

// Unfinished is a transfer that stopped part way and left writes behind: its process was
// killed (or the machine went down) before it finished or rolled back, or its rollback
// failed. hopsesh undo Journal removes what it left.
type Unfinished struct {
	Journal string    `json:"journal"`
	Title   string    `json:"title"`
	Time    time.Time `json:"time"`
	Changes int       `json:"changes"`
	// Failure is the error that stopped it ("" when it was killed): its rollback did not
	// finish, or it kept its writes on purpose (see RollbackError).
	Failure string `json:"failure,omitempty"`
}

// UndoCommand is the command that removes what the transfer left.
func (u Unfinished) UndoCommand() string { return "hopsesh undo " + u.Journal }

// FindUnfinished lists the unfinished transfers in the state folder, newest first. A
// transfer still running (another hopsesh holds its operation lock) is not one.
func FindUnfinished(stateDir string) ([]Unfinished, error) {
	seen := map[string]bool{}
	var out []Unfinished
	add := func(j *journal.Journal) {
		if seen[j.ID] || j.Undone || len(j.Entries) == 0 {
			return
		}
		seen[j.ID] = true
		out = append(out, Unfinished{Journal: j.ID, Title: j.Title, Time: j.Time, Changes: j.Changes(), Failure: j.Failure})
	}
	// A rollback that did not finish leaves its failure in the journal.
	js, err := journal.List(stateDir)
	if err != nil {
		return nil, err
	}
	for _, j := range js {
		if j.Failure != "" {
			add(j)
		}
	}
	// A transfer killed part way leaves its operation record short of complete, naming a
	// journal that holds writes.
	dir := filepath.Join(stateDir, "operations")
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var r struct {
			Phase   string `json:"phase"`
			Journal string `json:"journal"`
		}
		if json.Unmarshal(body, &r) != nil || r.Phase == "complete" || r.Journal == "" {
			continue
		}
		if running(filepath.Join(dir, name+".lock")) {
			continue
		}
		if j, err := journal.Load(stateDir, r.Journal); err == nil {
			add(j)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Journal > out[b].Journal })
	return out, nil
}

// running reports whether a hopsesh holds the operation lock now (Apply holds it while
// the transfer runs).
func running(lock string) bool {
	f, err := os.OpenFile(lock, os.O_RDWR, 0)
	if err != nil {
		return false // no lock file: nothing holds it
	}
	defer f.Close() // closing releases the lock taken here
	return lockOperationFile(f) != nil
}
