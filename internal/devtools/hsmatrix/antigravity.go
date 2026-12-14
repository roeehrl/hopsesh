package main

import (
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/roeehrl/hopsesh/agents/antigravity/pb"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/testkit/fakeagy"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Antigravity keeps one SQLite database per conversation in the gemini folder
// ($HOPSESH_ANTIGRAVITY_GEMINI_DIR, else ~/.gemini, as hopsesh reads it). The helper
// reaches it only on a machine whose `agy` is the stand-in (internal/devtools/fakeagent
// built as agy), told apart by its build without running it, as for OpenCode: a
// conversation is written as agy 1.5.30 writes one (internal/testkit/fakeagy), a turn is a
// step added to its database, and conversations are found by the text of their rows. It
// refuses everything else, so it never touches a real Antigravity's conversations.

// agyStandIn is whether the agy on PATH is the stand-in, asked once and never by running it.
var agyStandIn = sync.OnceValues(func() (bool, error) {
	p, err := exec.LookPath("agy")
	if err != nil {
		return false, nil // no agy on this machine
	}
	if !isStandIn(p) {
		return false, fmt.Errorf("the agy on PATH (%s) is not the stand-in (internal/devtools/fakeagent built as agy); the matrix never runs a real agy", p)
	}
	return true, nil
})

// needAgy is an error unless this machine's agy is the stand-in.
func needAgy() error {
	ok, err := agyStandIn()
	if err == nil && !ok {
		err = errors.New("agy is not on PATH")
	}
	return err
}

// geminiDir is the gemini folder hopsesh reads on this machine.
func geminiDir() string {
	if d := os.Getenv("HOPSESH_ANTIGRAVITY_GEMINI_DIR"); d != "" {
		return d
	}
	return filepath.Join(homeDir(), ".gemini")
}

// agyStores are the stores whose conversations hopsesh lists: agy's, the app's, the IDE's.
var agyStores = []fakeagy.Store{fakeagy.CLI, fakeagy.App, fakeagy.IDE}

// agyDB is a conversation's database in agy's store.
func agyDB(id string) string {
	return filepath.Join(geminiDir(), string(fakeagy.CLI), "conversations", id+".db")
}

// agyAnchor is where hopsesh keeps a conversation's anchor (its own conversation file)
// and the lineage beside it.
func agyAnchor(id string) string {
	return filepath.Join(geminiDir(), filepath.FromSlash(agent.AnchorRel("antigravity", agent.SessionID(id))))
}

// agyRanOnce makes agy's store when this machine's agy is the stand-in, as agy leaves it
// after its first start.
func agyRanOnce() error {
	if ok, err := agyStandIn(); err != nil || !ok {
		return err
	}
	return os.MkdirAll(filepath.Join(geminiDir(), string(fakeagy.CLI), "conversations"), 0o700)
}

// agyConversation writes a conversation in agy's store: the prompt and its reply (and the
// padding of a large one, each a reply to "go on"), and returns its database.
func agyConversation(r SeedReq, cwd string) (string, error) {
	if err := needAgy(); err != nil {
		return "", err
	}
	file := filepath.Join(cwd, "src", "main.go")
	turns := []fakeagy.Turn{{Prompt: r.Text + " (" + file + ")", Reply: "Edited " + file}}
	for _, pad := range padding(r) {
		turns = append(turns, fakeagy.Turn{Prompt: "go on", Reply: pad})
	}
	c := fakeagy.Conversation{ID: r.ID, Dir: cwd, Title: r.Title, Turns: turns, Start: time.Now().UTC().Add(-2 * time.Hour)}
	if err := fakeagy.Write(geminiDir(), c); err != nil {
		return "", err
	}
	return agyDB(r.ID), nil
}

// agyRows is a conversation's text as its database holds it: the trajectory's metadata
// and every step's payload, in order, as raw bytes (protobuf keeps text as it is).
func agyRows(file string) ([]byte, error) {
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file)+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var out []byte
	var traj []byte
	if err := db.QueryRow(`SELECT data FROM trajectory_metadata_blob WHERE id = 'main'`).Scan(&traj); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	out = append(out, traj...)
	rows, err := db.Query(`SELECT step_payload FROM steps ORDER BY idx`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		out = append(append(out, '\n'), b...)
	}
	return out, rows.Err()
}

// agyHas is whether a conversation's rows hold s: as it is, JSON-escaped (a tool call's
// arguments), or, for a folder, in the file:// URI Antigravity records folders as.
func agyHas(text, s string) bool {
	if strings.Contains(text, s) || strings.Contains(text, jsonEscape(s)) {
		return true
	}
	if !filepath.IsAbs(s) {
		return false
	}
	uri := fakeagy.URI(s)
	enc := (&url.URL{Scheme: "file", Path: strings.TrimPrefix(uri, "file://")}).String()
	return strings.Contains(text, uri) || strings.Contains(text, enc)
}

// agyFind is every top-level conversation, in any of the stores, whose rows hold the marker.
func agyFind(r FindReq) ([]Found, error) {
	ok, err := agyStandIn()
	if err != nil || !ok {
		return nil, err
	}
	var out []Found
	for _, st := range agyStores {
		dbs, _ := filepath.Glob(filepath.Join(geminiDir(), string(st), "conversations", "*.db"))
		for _, file := range dbs {
			b, err := agyRows(file)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", file, err)
			}
			text := string(b)
			if !strings.Contains(text, r.Marker) {
				continue
			}
			id := strings.TrimSuffix(filepath.Base(file), ".db")
			f := Found{SHA256: fmt.Sprintf("%x", sha256.Sum256(b)), Agent: "antigravity", ID: id, Path: file, Bytes: int64(len(b)), Has: map[string]bool{}}
			for _, n := range r.Needles {
				f.Has[n] = agyHas(text, n)
			}
			if f.Graph, err = lineage.Read(host.LocalFS(), agyAnchor(id)); err != nil {
				return nil, fmt.Errorf("lineage beside %s: %w", agyAnchor(id), err)
			}
			out = append(out, f)
		}
	}
	return out, nil
}

// agyTurn adds a prompt to a conversation as agy adds one: a USER_INPUT step after the
// last, done, in step format 0.
func agyTurn(r AppendReq) error {
	if err := needAgy(); err != nil {
		return err
	}
	file := agyDB(r.ID)
	if _, err := os.Stat(file); err != nil {
		return fmt.Errorf("no Antigravity conversation %s: %w", r.ID, err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	return agyAddTurn(db, r.Text, time.Now())
}

// agyAddTurn adds a user step after a conversation's last one.
func agyAddTurn(db *sql.DB, text string, now time.Time) error {
	meta := new(pb.Builder).Message(1, new(pb.Builder).Varint(1, uint64(now.Unix())).Varint(2, uint64(now.Nanosecond()))).Varint(3, 4)
	in := new(pb.Builder).String(2, text).Message(3, new(pb.Builder).String(1, text))
	payload := new(pb.Builder).Varint(1, pb.StepUserInput).Varint(4, 3).Message(5, meta).Message(19, in)
	_, err := db.Exec(`INSERT INTO steps (idx, step_type, status, has_subtrajectory, metadata, step_payload, step_format)
		VALUES ((SELECT coalesce(max(idx), -1) + 1 FROM steps), ?, 3, 0, ?, ?, 0)`, pb.StepUserInput, meta.Encode(), payload.Encode())
	return err
}

// agyRemove deletes a conversation of agy's store as agy's own delete does (its database,
// annotation and brain folder); hopsesh's anchor and the lineage beside it stay.
func agyRemove(id string) error {
	if err := needAgy(); err != nil {
		return err
	}
	store := filepath.Join(geminiDir(), string(fakeagy.CLI))
	file := agyDB(id)
	if err := os.Remove(file); err != nil {
		return err
	}
	for _, p := range []string{file + "-wal", file + "-shm", file + "-journal", filepath.Join(store, "annotations", id+".pbtxt")} {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return os.RemoveAll(filepath.Join(store, "brain", id))
}
