// Package journal makes every write hopsesh does undoable. Before a file is created,
// replaced, appended to or moved, the journal records how to reverse it (and keeps a copy
// of what is replaced), on disk, so an interrupted move can still be undone. Beyond files,
// it records a branch pushed to a git remote, a session started in a vendor's cloud and a
// session file a vendor's CLI wrote; their undo runs git or the module, through Reach.
package journal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Op is a journaled operation.
type Op string

const (
	OpCreate  Op = "create"  // undo: remove
	OpReplace Op = "replace" // undo: put the backup back
	OpAppend  Op = "append"  // undo: cut out the appended bytes (Size, Len, Sum)
	OpRename  Op = "rename"  // undo: move back
	// OpMkdir is a folder a write made because it was missing. Undo removes it once the
	// writes in it are undone, while it is empty.
	OpMkdir Op = "mkdir"
	// OpPushRef is a ref pushed to a git remote. Undo deletes it, with a lease: only while it
	// still points at what hopsesh pushed (Sha).
	OpPushRef Op = "push-ref"
	// OpCloud is a session started in a vendor's cloud. Undo archives it where the cloud
	// can; otherwise archiving it is a step the user owes (Journal.Manual).
	OpCloud Op = "cloud"
	// OpAdopt is a session file a vendor's CLI wrote for the operation (a teleported
	// transcript). Undo sets it aside in the journal, and refuses when it grew since.
	OpAdopt Op = "adopt"
	// OpWorktree is a worktree hopsesh added to a checkout on this machine (Path: the
	// worktree; From: the checkout). Undo removes it, and refuses while it holds changes.
	OpWorktree Op = "worktree"
	// OpRef is a ref hopsesh made or moved in a checkout on this machine (Path: the
	// checkout; Ref; Sha: what hopsesh set it to; Prev: what it was, "" for a new one). A
	// branch hopsesh renamed has From (its name before); Created says the operation made
	// that branch too. Undo puts it back while it still points at Sha.
	OpRef Op = "ref"
	// OpDeletedRef is a branch hopsesh deleted on a git remote once its work was merged (a
	// clean-up): Path is the checkout, Remote the remote's name there, Ref the full ref and
	// Sha the commit it pointed at. Undo pushes it back, and refuses when the remote has a
	// branch of that name again.
	OpDeletedRef Op = "deleted-ref"
	// OpClone is a repository hopsesh cloned on this machine (Path: the clone; Created: the
	// folder was not there before). Undo removes it, after the worktrees and branches the
	// operation made in it, while everything in it is on its remote. A clone with work of
	// its own (changes, stashes, unpushed commits, other worktrees) is never lost: undo
	// leaves it where it is, even forced, and says so (Journal.Left), so it does not stop
	// an undo either.
	OpClone Op = "clone"
	// OpChangeDir is a session whose agent recorded a new folder for it (Key; From: the
	// folder before; Dir: the new one; Path: its file, Size and Sum as the change left it).
	// Undo has the agent change it back, and refuses when the file changed since.
	OpChangeDir Op = "cd"
	// OpVendorSession is a session an agent keeps in a database (agent.SessionStore), changed
	// only through the agent's own program (Key; Machine). Created: the operation made it,
	// and undo deletes it while its stamp is still the one Seal recorded (Stamp). Otherwise
	// the operation deleted it after backing it up (Backup, a file on Machine, taken at
	// Stamp), and undo imports that backup again.
	OpVendorSession Op = "vendor-session"
)

// Entry is one journaled write.
type Entry struct {
	Op        Op        `json:"op"`
	Machine   string    `json:"machine"`
	Path      string    `json:"path"`
	From      string    `json:"from,omitempty"`   // OpRename
	Size      int64     `json:"size,omitempty"`   // OpAppend: size before
	Len       int64     `json:"len,omitempty"`    // OpAppend: bytes appended
	Sum       string    `json:"sum,omitempty"`    // OpAppend: their SHA-256
	Mtime     time.Time `json:"mtime,omitempty"`  // OpAppend: time before
	Backup    string    `json:"backup,omitempty"` // OpReplace: copy of the old file
	KeepMtime bool      `json:"keepMtime,omitempty"`
	Created   bool      `json:"created,omitempty"` // OpAppend: the append created the file
	// OpAppend: lines written later do not build on these bytes (AppendOptions.Standalone).
	Standalone bool `json:"standalone,omitempty"`
	// OpPushRef: Path is the checkout it was pushed from, Remote the remote's name there,
	// Ref the full ref name and Sha the commit pushed.
	Remote string `json:"remote,omitempty"`
	Ref    string `json:"ref,omitempty"`
	Sha    string `json:"sha,omitempty"`
	Prev   string `json:"prev,omitempty"` // OpRef: what the ref was before ("" for a new one)
	// OpCloud: the cloud, the session (its key: the module and the vendor's id), its page,
	// and when it last changed as hopsesh left it. Machine is the one that ran the driver.
	Cloud   string            `json:"cloud,omitempty"`
	Key     *agent.SessionKey `json:"key,omitempty"`
	URL     string            `json:"url,omitempty"`
	Updated time.Time         `json:"updated,omitempty"`
	Dir     string            `json:"dir,omitempty"` // OpChangeDir: the new folder
	// Stamp (OpVendorSession, and OpChangeDir of a session kept in a database): the
	// session's stamp as the operation left it ("" until Seal records it).
	Stamp agent.SessionStamp `json:"stamp,omitempty"`
	// OpAdopt and OpChangeDir use Size and Sum for the whole file as adopted.
	// Keep (OpPushRef): the user chose to keep the branch (delete_branch = "never"), so undo
	// leaves it where it is and says so.
	Keep bool `json:"keep,omitempty"`
	// Undoing (OpVendorSession): an undo deleted the session the operation created, or
	// began importing again the one it set aside. An undo after one that did not finish
	// skips such a deleted session, and finishes such a restore.
	Undoing bool `json:"undoing,omitempty"`
	// Reverted: an undo (or a rollback) already reversed this file write. A later undo of a
	// journal whose first one did not finish skips it, so only what is left is undone.
	Reverted bool `json:"reverted,omitempty"`
}

// Journal is the undo record of one operation (a move, a continuation, a hand-off).
type Journal struct {
	UndoTime   time.Time          `json:"undoTime,omitempty"`
	Receipts   []Receipt          `json:"receipts,omitempty"`
	TransferID string             `json:"transferId,omitempty"`
	ID         string             `json:"id"`
	Kind       string             `json:"kind"` // what kind of operation (Kind*)
	Title      string             `json:"title"`
	Time       time.Time          `json:"time"`
	Keys       []agent.SessionKey `json:"keys"` // the sessions it created or changed
	Entries    []Entry            `json:"entries"`
	Undone     bool               `json:"undone,omitempty"`
	// Remote are journals of the same operation kept by hopsesh on other machines (a push):
	// undoing this one undoes them too.
	Remote []Remote `json:"remote,omitempty"`
	// After is the state the operation left each file it created or replaced in (Seal), so
	// undo can tell when one was used afterwards and refuse to lose that work.
	After []State `json:"after,omitempty"`
	// Manual are steps undo could not take, which the user owes: a cloud session hopsesh
	// cannot archive stays in the vendor's list until the user archives it there.
	Manual []Manual `json:"manual,omitempty"`
	// Kept are the branches undo left on their remotes because the user chose to keep them
	// ("origin hopsesh/handoff/…").
	Kept []string `json:"kept,omitempty"`
	// Left are the clones undo left in place because they hold work of their own, each
	// with why ("~/src/app: it has commits that are not on its remote").
	Left []string `json:"left,omitempty"`
	// Parts are the journals of the legs of a composite operation (a cloud-to-cloud hop:
	// the fetch, then the hand-off), in order; undoing it undoes them, last first. PartOf
	// is the composite operation a leg belongs to.
	Parts  []string `json:"parts,omitempty"`
	PartOf string   `json:"partOf,omitempty"`
	// SourceCleaned is set when the user intentionally deletes the original copy left
	// behind by a move; undoing without --force refuses so the only remaining copy is kept.
	SourceCleaned    bool   `json:"sourceCleaned,omitempty"`
	SourceCleanedKey string `json:"sourceCleanedKey,omitempty"`
	// Failure is the error that stopped the operation part way, recorded by Rollback.
	// RolledBack says that rollback undid everything it wrote (Undone is set too); a
	// journal with a Failure that is not Undone still holds writes to undo by hand.
	Failure    string `json:"failure,omitempty"`
	RolledBack bool   `json:"rolledBack,omitempty"`

	dir string
	mu  sync.Mutex
}

// Dir is where journals live under the state folder.
func Dir(stateDir string) string { return filepath.Join(stateDir, "journal") }

// Kinds of operations.
const (
	KindMove      = "move"     // a session brought here in its own agent
	KindContinue  = "continue" // a session continued in another agent
	KindPush      = "push"     // a session sent to another machine (its lineage here)
	KindHandoff   = "handoff"  // a session handed off to a cloud (a branch, a cloud session, lineage)
	KindFetch     = "fetch"    // a session brought from a cloud (a worktree, an adopted session)
	KindHop       = "hop"      // a cloud session handed on to another cloud through this machine (Parts)
	KindCleanup   = "cleanup"  // branches deleted on a remote once their work was merged
	KindRename    = "rename"   // a session given a new title in its agent's own data
	KindChangeDir = "cd"       // a session continued in another folder
	// KindCleanupCopies: superseded copies of a session archived (or deleted) once the user
	// continues another copy (hopsesh cleanup).
	KindCleanupCopies = "cleanup-copies"
	// KindRelocate: hopsesh's lineage files moved after a transcript its agent moved
	// (Claude Code does when a session changes working folder).
	KindRelocate = "relocate-lineage"
)

// New starts a journal of one operation.
func New(stateDir, kind, title string) (*Journal, error) {
	base := strings.ReplaceAll(time.Now().UTC().Format("20060102T150405.000Z"), ".", "")
	if err := os.MkdirAll(Dir(stateDir), 0o700); err != nil {
		return nil, err
	}
	// Two operations in the same millisecond (the legs of a hop) get ids of their own; a
	// later one sorts after an earlier one.
	id := base
	for n := 2; ; n++ {
		err := os.Mkdir(filepath.Join(Dir(stateDir), id), 0o700)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) || n > 999 {
			return nil, err
		}
		id = fmt.Sprintf("%s-%03d", base, n)
	}
	j := &Journal{ID: id, Kind: kind, Title: title, Time: time.Now().UTC(), dir: filepath.Join(Dir(stateDir), id)}
	if err := os.MkdirAll(filepath.Join(j.dir, "backup"), 0o700); err != nil {
		return nil, err
	}
	return j, j.save()
}

// AddKey records a session the journal concerns.
func (j *Journal) AddKey(k agent.SessionKey) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, x := range j.Keys {
		if x == k {
			return
		}
	}
	j.Keys = append(j.Keys, k)
	_ = j.saveLocked()
}

// Save writes the journal as it is now.
func (j *Journal) Save() error { return j.save() }

func (j *Journal) save() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.saveLocked()
}

func (j *Journal) saveLocked() error {
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	return host.LocalFS().WriteFile(filepath.Join(j.dir, "journal.json"), b, 0o600)
}

// State is a file's size and SHA-256.
type State struct {
	Machine string `json:"machine"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	Sum     string `json:"sum"`
}

// ErrChanged means a file the operation wrote changed since: undoing it would lose that
// later work.
var ErrChanged = errors.New("changed since")

func fileState(fsys host.FS, machine, p string) (State, error) {
	f, err := fsys.Open(p)
	if err != nil {
		return State{}, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return State{}, err
	}
	return State{Machine: machine, Path: p, Size: n, Sum: hex.EncodeToString(h.Sum(nil))}, nil
}

// Seal records the state the operation left each file it created or replaced in. Files on
// machines fsFor cannot reach are left out (their undo is not checked).
func (j *Journal) Seal(fsFor func(machine string) (host.FS, error)) error {
	return j.SealWith(context.Background(), Files(fsFor))
}

// SealWith is Seal that also records the stamp of each session the operation created in
// an agent's database and has no stamp yet, through r.Sessions. A stamp recorded already
// (StampCreatedSession, right after the agent made the session) is kept: a later Seal, as
// in a recovery, would otherwise take work done since for the operation's. One it cannot
// stamp is named in the error: undoing it then needs force.
func (j *Journal) SealWith(ctx context.Context, r Reach) error {
	j.mu.Lock()
	entries := append([]Entry(nil), j.Entries...)
	j.mu.Unlock()
	stamps := map[int]agent.SessionStamp{}
	var unstamped []string
	for i, e := range entries {
		if e.Op != OpVendorSession || !e.Created || e.Key == nil || e.Stamp != "" {
			continue
		}
		if r.Sessions == nil {
			unstamped = append(unstamped, fmt.Sprintf("the %s session %s cannot be reached from here", e.Key.Agent, e.Key.Session))
			continue
		}
		st, err := r.Sessions.Stamp(ctx, e.Machine, *e.Key)
		switch {
		case err == nil:
			stamps[i] = st
		case !errors.Is(err, agent.ErrNotFound):
			unstamped = append(unstamped, fmt.Sprintf("the state of the %s session %s: %v", e.Key.Agent, e.Key.Session, err))
		}
	}
	fsFor := r.FS
	if fsFor == nil {
		fsFor = func(string) (host.FS, error) { return nil, errors.New("no machine can be reached") }
	}
	var after []State
	seen := map[string]bool{}
	for _, e := range entries {
		if e.Op != OpCreate && e.Op != OpReplace || seen[e.Machine+"\x00"+e.Path] {
			continue
		}
		seen[e.Machine+"\x00"+e.Path] = true
		fsys, err := fsFor(e.Machine)
		if err != nil {
			continue
		}
		if st, err := fileState(fsys, e.Machine, e.Path); err == nil {
			after = append(after, st)
		}
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.After = after
	for i, st := range stamps {
		if i < len(j.Entries) && sameSession(j.Entries[i], entries[i]) && j.Entries[i].Stamp == "" {
			j.Entries[i].Stamp = st
		}
	}
	if err := j.saveLocked(); err != nil {
		return err
	}
	if len(unstamped) > 0 {
		return fmt.Errorf("%w, so undoing it will need force: %s", ErrUnstamped, strings.Join(unstamped, "; "))
	}
	return nil
}

// ErrUnstamped is SealWith's report of a session whose state it could not record; the rest
// is recorded.
var ErrUnstamped = errors.New("not recorded")

// Changed reports the first thing that changed since the operation (ErrChanged with what
// changed), or nil: a file it created or replaced, or one it appended to (not Standalone)
// that has more after its bytes; a file a vendor's CLI wrote that grew; a ref it pushed
// that moved on; a cloud session with activity since. What r cannot reach (a machine, a
// remote, a cloud) does not count, nor does a file or a ref that is gone.
func (j *Journal) Changed(ctx context.Context, r Reach) error { return j.changed(ctx, r, nil) }

// ChangedBesides is Changed for an operation later ones built on (the first leg of a hop):
// a file a later journal wrote too, or a session kept in a database it changed too, is
// left to that journal's own check, since undoing the later one first puts it back.
func (j *Journal) ChangedBesides(ctx context.Context, r Reach, later []*Journal) error {
	touched := map[string]bool{}
	for _, l := range later {
		for _, e := range l.Entries {
			touched[e.Machine+"\x00"+e.Path] = true
			if k := sessionMark(e); k != "" {
				touched[e.Machine+"\x00"+k] = true
			}
		}
	}
	return j.changed(ctx, r, func(machine, p string) bool { return touched[machine+"\x00"+p] })
}

func (j *Journal) changed(ctx context.Context, r Reach, skip func(machine, p string) bool) error {
	if j.SourceCleaned {
		who := j.SourceCleanedKey
		if who == "" {
			who = "original"
		}
		return fmt.Errorf("%w: the original copy (%s) was cleaned up; undoing this move would delete the only remaining copy (use --force to undo anyway)", ErrChanged, who)
	}
	if skip == nil {
		skip = func(string, string) bool { return false }
	}
	reverted := j.revertedPaths()
	for i, e := range j.Entries {
		if e.Reverted || (e.Op == OpAppend || e.Op == OpAdopt) && skip(e.Machine, e.Path) {
			continue
		}
		switch e.Op {
		case OpAppend:
			if e.Standalone || j.appendedAgain(i) {
				continue
			}
			fsys, err := r.fs(e.Machine)
			if err != nil {
				continue
			}
			after, err := bytesAfter(fsys, e)
			if err != nil {
				continue
			}
			if after != 0 {
				what := "what hopsesh added was changed"
				if after > 0 {
					what = fmt.Sprintf("%s were added after this", humanBytes(after))
				}
				return fmt.Errorf("%w: %s on %s (%s)", ErrChanged, filepath.Base(e.Path), e.Machine, what)
			}
		case OpVendorSession:
			if skip(e.Machine, sessionMark(e)) {
				continue
			}
			if err := vendorChanged(ctx, r, e, j.Entries); err != nil {
				return err
			}
		case OpChangeDir:
			if e.Stamp != "" {
				if skip(e.Machine, sessionMark(e)) {
					continue
				}
				if err := stampChanged(ctx, r, e, e.Stamp, "undo with force to move it back anyway"); err != nil {
					return err
				}
				continue
			}
			fallthrough
		case OpAdopt:
			fsys, err := r.fs(e.Machine)
			if err != nil {
				continue
			}
			if now, err := fileState(fsys, e.Machine, e.Path); err == nil && now.Sum != e.Sum {
				what := "it was used after this"
				if now.Size > e.Size {
					what = fmt.Sprintf("%s were added after this", humanBytes(now.Size-e.Size))
				}
				return fmt.Errorf("%w: %s on %s (%s)", ErrChanged, filepath.Base(e.Path), e.Machine, what)
			}
		case OpPushRef:
			if r.Refs == nil || e.Keep {
				continue
			}
			if now, err := r.Refs.RemoteRef(ctx, e.Machine, e.Path, e.Remote, e.Ref); err == nil && now != "" && now != e.Sha {
				return fmt.Errorf("%w: %s on %s moved on from what hopsesh pushed (%s is now %s)", ErrChanged, shortRef(e.Ref), e.Remote, short(e.Sha), short(now))
			}
		case OpDeletedRef:
			if r.Refs == nil {
				continue
			}
			if now, err := r.Refs.RemoteRef(ctx, e.Machine, e.Path, e.Remote, e.Ref); err == nil && now != "" {
				return fmt.Errorf("%w: %s on %s is there again (at %s)", ErrChanged, shortRef(e.Ref), e.Remote, short(now))
			}
		case OpCloud:
			if r.Clouds == nil || e.Key == nil {
				continue
			}
			if now, err := r.Clouds.Updated(ctx, e.Cloud, *e.Key); err == nil && now.After(e.Updated) {
				return fmt.Errorf("%w: the %s session %s has new activity", ErrChanged, e.Cloud, e.Key.Session)
			}
		case OpWorktree:
			if r.Git == nil {
				continue
			}
			if dirty, err := r.Git.WorktreeDirty(ctx, e.Path); err == nil && dirty {
				return fmt.Errorf("%w: the worktree %s has changes that are not committed", ErrChanged, e.Path)
			}
		case OpRef:
			if r.Git == nil {
				continue
			}
			if now, err := r.Git.Ref(ctx, e.Path, e.Ref); err == nil && now != "" && now != e.Sha {
				return fmt.Errorf("%w: %s moved on from what hopsesh left (%s is now %s)", ErrChanged, shortRef(e.Ref), short(e.Sha), short(now))
			}
		}
	}
	for _, a := range j.After {
		if skip(a.Machine, a.Path) || reverted[a.Machine+"\x00"+a.Path] {
			continue
		}
		fsys, err := r.fs(a.Machine)
		if err != nil {
			continue
		}
		now, err := fileState(fsys, a.Machine, a.Path)
		if err != nil {
			continue
		}
		if now.Sum != a.Sum {
			what := "it was used after this"
			if now.Size > a.Size {
				what = fmt.Sprintf("%s were added after this", humanBytes(now.Size-a.Size))
			}
			return fmt.Errorf("%w: %s on %s (%s)", ErrChanged, filepath.Base(a.Path), a.Machine, what)
		}
	}
	return nil
}

// revertedPaths are the files whose writes an earlier undo already reversed: their state
// now is what was there before the operation, not what it left (After).
func (j *Journal) revertedPaths() map[string]bool {
	out := map[string]bool{}
	for _, e := range j.Entries {
		if e.Reverted && (e.Op == OpCreate || e.Op == OpReplace) {
			out[e.Machine+"\x00"+e.Path] = true
		}
	}
	return out
}

// sessionMark names, for ChangedBesides, a session kept in a database that an entry
// changed ("" when it changed none).
func sessionMark(e Entry) string {
	if e.Key == nil || e.Op != OpVendorSession && (e.Op != OpChangeDir || e.Stamp == "") {
		return ""
	}
	return "session:" + e.Key.String()
}

// ErrOutOfReach is what a Sessions returns for a machine it does not check from here (a
// listing of what can be undone checks this machine only): such a session is checked when
// undoing, as a file on another machine is.
var ErrOutOfReach = errors.New("not checked from here")

// vendorChanged reports a session the operation created in an agent's database that was
// used since (its stamp moved on), or whose state was never recorded; and a session it set
// aside that is there with other work, unless the operation then made one at its id (whose
// own check covers it, and which undo deletes first).
func vendorChanged(ctx context.Context, r Reach, e Entry, all []Entry) error {
	if e.Key == nil || r.Sessions == nil {
		return nil
	}
	if e.Undoing && e.Created {
		return nil // an earlier undo deleted it
	}
	if !e.Created {
		for _, o := range all {
			if o.Op == OpVendorSession && o.Created && o.Machine == e.Machine && o.Key != nil && *o.Key == *e.Key {
				return nil
			}
		}
		if e.Undoing {
			return nil // a restore an earlier undo began: undo tells it from other work
		}
		now, err := r.Sessions.Stamp(ctx, e.Machine, *e.Key)
		if err != nil || now == e.Stamp {
			return nil // gone (undo puts it back), or checked when undoing
		}
		return fmt.Errorf("%w: the %s session %s, which this set aside, holds other work now; undo with force to leave it as it is", ErrChanged, e.Key.Agent, e.Key.Session)
	}
	if os, ok := r.Sessions.(OpenSessions); ok {
		if open, err := os.Open(ctx, e.Machine, *e.Key); err == nil && open {
			return fmt.Errorf("%w: the %s session %s is open; close it first, or undo with force to delete it anyway", ErrChanged, e.Key.Agent, e.Key.Session)
		}
	}
	if e.Stamp == "" {
		_, err := r.Sessions.Stamp(ctx, e.Machine, *e.Key)
		if errors.Is(err, agent.ErrNotFound) || errors.Is(err, ErrOutOfReach) {
			return nil
		}
		return fmt.Errorf("%w: hopsesh did not record the state of the %s session %s (the operation did not finish), so it cannot tell whether it was used since; undo with force to delete it, with whatever it holds now", ErrChanged, e.Key.Agent, e.Key.Session)
	}
	return stampChanged(ctx, r, e, e.Stamp, "undo with force to delete it, with that work")
}

// stampChanged compares a session's stamp now with the one journaled; force says what
// undoing anyway does. A session gone does not count, nor one on a machine r checks only
// when undoing (ErrOutOfReach); one whose stamp cannot be read is not undone unforced.
func stampChanged(ctx context.Context, r Reach, e Entry, was agent.SessionStamp, force string) error {
	if e.Key == nil || r.Sessions == nil {
		return nil
	}
	now, err := r.Sessions.Stamp(ctx, e.Machine, *e.Key)
	switch {
	case errors.Is(err, agent.ErrNotFound), errors.Is(err, ErrOutOfReach):
		return nil
	case err != nil:
		return fmt.Errorf("%w: hopsesh cannot tell whether the %s session %s was used after this (%v); %s", ErrChanged, e.Key.Agent, e.Key.Session, err, force)
	case now == was:
		return nil
	case now.Format() != was.Format():
		// The module stamps sessions another way now: hopsesh cannot tell, so it asks.
		return fmt.Errorf("%w: hopsesh cannot tell whether the %s session %s was used after this (its agent records sessions differently since); check it there, and %s if it was not", ErrChanged, e.Key.Agent, e.Key.Session, force)
	}
	return fmt.Errorf("%w: the %s session %s was continued after this; %s", ErrChanged, e.Key.Agent, e.Key.Session, force)
}

func (r Reach) fs(machine string) (host.FS, error) {
	if r.FS == nil {
		return nil, errors.New("no machine can be reached")
	}
	return r.FS(machine)
}

// shortRef is a ref without refs/heads/.
func shortRef(ref string) string { return strings.TrimPrefix(ref, "refs/heads/") }

// Git reaches checkouts on this machine, for the worktrees and refs an operation made; the
// repos package implements it.
type Git interface {
	// Ref returns the commit ref points at in the checkout dir ("" when there is no such
	// ref, or no such checkout any more).
	Ref(ctx context.Context, dir, ref string) (string, error)
	// SetRef sets ref to sha ("" deletes it) if it still points at expect (a lease).
	SetRef(ctx context.Context, dir, ref, sha, expect string) error
	// RenameBranch renames a branch (full ref names).
	RenameBranch(ctx context.Context, dir, from, to string) error
	// WorktreeDirty reports whether a worktree has changes that are not committed (false
	// when it is gone).
	WorktreeDirty(ctx context.Context, worktree string) (bool, error)
	// RemoveWorktree removes a worktree of the checkout dir (force: with its changes).
	RemoveWorktree(ctx context.Context, dir, worktree string, force bool) error
	// CloneWork says what a clone holds that is not on its remote ("" when nothing is, or
	// when it is gone).
	CloneWork(ctx context.Context, dir string) (string, error)
	// RemoveClone removes the clone dir, while CloneWork finds nothing in it (one already
	// gone is fine).
	RemoveClone(ctx context.Context, dir string) error
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// appendedAgain reports whether a later entry of the journal appends to the same file: the
// later one's bytes follow these, and its own check covers what comes after.
func (j *Journal) appendedAgain(i int) bool {
	for _, e := range j.Entries[i+1:] {
		if e.Op == OpAppend && e.Machine == j.Entries[i].Machine && e.Path == j.Entries[i].Path {
			return true
		}
	}
	return false
}

// bytesAfter is how many bytes follow what an Append added, or -1 when those bytes are no
// longer there.
func bytesAfter(fsys host.FS, e Entry) (int64, error) {
	fi, err := fsys.Stat(e.Path)
	if err != nil {
		return 0, err
	}
	data, err := fsys.ReadFile(e.Path, fi.Size()+1)
	if err != nil {
		return 0, err
	}
	at, lead, ok := findAppended(data, e)
	if !ok {
		return -1, nil
	}
	return int64(len(data)) - (at + lead + e.Len), nil
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// Manual is a cloud session undo could not archive: the user archives it on its page.
type Manual struct {
	Cloud string           `json:"cloud"`
	Key   agent.SessionKey `json:"key"`
	URL   string           `json:"url,omitempty"`
}

// Reach is how undo gets at what an operation changed.
type Reach struct {
	// FS returns a machine's filesystem by name (an error when it cannot be reached; such
	// entries are reported).
	FS func(machine string) (host.FS, error)
	// Refs reaches git remotes (nil: pushed refs are reported, not deleted).
	Refs Refs
	// Clouds reaches vendor clouds (nil: their sessions become steps the user owes).
	Clouds Clouds
	// Git reaches checkouts on this machine (nil: worktrees and refs are reported, not
	// undone).
	Git Git
	// Dirs reaches the agents that recorded a session's new folder (nil: reported, not
	// undone).
	Dirs Dirs
	// Sessions reaches the sessions agents keep in databases (nil: reported, not undone,
	// and their stamps are not checked).
	Sessions Sessions
}

// Sessions changes sessions agents keep in databases, through each module's
// agent.SessionStore on the machine named, for undo and its checks.
type Sessions interface {
	// Stamp is the session's stamp now (agent.ErrNotFound when it is gone).
	Stamp(ctx context.Context, machine string, key agent.SessionKey) (agent.SessionStamp, error)
	// Delete deletes the session while its stamp is still expect.
	Delete(ctx context.Context, machine string, key agent.SessionKey, expect agent.SessionStamp) error
	// Restore imports a backup of the session again.
	Restore(ctx context.Context, machine string, key agent.SessionKey, backup string) (agent.SessionStamp, error)
}

// OpenSessions is Sessions that can also tell whether the agent has a session open now:
// undo then leaves a session the operation made, and the files placed with it, while it
// is open (deleting it under the agent would lose what the agent writes next).
type OpenSessions interface {
	Open(ctx context.Context, machine string, key agent.SessionKey) (bool, error)
}

// Dirs has an agent change a session's folder, for undo.
type Dirs interface {
	ChangeDir(ctx context.Context, machine string, key agent.SessionKey, dir string) error
}

// Files is a Reach of files only.
func Files(fsFor func(machine string) (host.FS, error)) Reach { return Reach{FS: fsFor} }

// Refs reads and deletes refs on a checkout's git remote, for undo; the repos package
// implements it.
type Refs interface {
	// RemoteRef returns the commit ref points at on remote, as the checkout dir on machine
	// sees it ("" when there is no such ref).
	RemoteRef(ctx context.Context, machine, dir, remote, ref string) (string, error)
	// DeleteRef deletes ref on remote if it still points at expect (a lease), and refuses
	// otherwise.
	DeleteRef(ctx context.Context, machine, dir, remote, ref, expect string) error
	// RestoreRef pushes sha to ref on remote again, and refuses when the remote has a ref of
	// that name.
	RestoreRef(ctx context.Context, machine, dir, remote, ref, sha string) error
}

// Clouds reaches the sessions an operation started in vendor clouds, through the modules'
// cloud capabilities.
type Clouds interface {
	// Updated is when the session last changed, as the cloud lists it (zero when the
	// cloud does not say).
	Updated(ctx context.Context, cloud string, key agent.SessionKey) (time.Time, error)
	// Archive archives the session, or returns ErrManual when the cloud cannot.
	Archive(ctx context.Context, cloud string, key agent.SessionKey) error
}

// ErrManual means a cloud cannot archive its sessions from hopsesh: the user does it on
// the session's page.
var ErrManual = errors.New("only the user can archive it, on its page")

// PushRef records a ref about to be pushed from the checkout dir on machine to remote, so
// undo can delete it again (only while it still points at sha).
func (j *Journal) PushRef(machine, dir, remote, ref, sha string) error {
	return j.record(Entry{Op: OpPushRef, Machine: machine, Path: dir, Remote: remote, Ref: ref, Sha: sha})
}

// KeepPushed records a ref about to be pushed that undo must leave where it is: the user
// chose to keep it (it is reported in Kept).
func (j *Journal) KeepPushed(machine, dir, remote, ref, sha string) error {
	return j.record(Entry{Op: OpPushRef, Machine: machine, Path: dir, Remote: remote, Ref: ref, Sha: sha, Keep: true})
}

// DeletedRef records a branch about to be deleted on remote (it points at sha), so undo
// pushes it back.
func (j *Journal) DeletedRef(machine, dir, remote, ref, sha string) error {
	return j.record(Entry{Op: OpDeletedRef, Machine: machine, Path: dir, Remote: remote, Ref: ref, Sha: sha})
}

// AddPart records the journal of a leg of this composite operation (in order).
func (j *Journal) AddPart(id string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Parts = append(j.Parts, id)
	return j.saveLocked()
}

// SetPartOf records the composite operation this journal is a leg of.
func (j *Journal) SetPartOf(id string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.PartOf = id
	return j.saveLocked()
}

// Cloud records a session the operation started in a cloud (machine ran the driver).
func (j *Journal) Cloud(machine string, s agent.CloudSession) error {
	key := s.Key
	return j.record(Entry{Op: OpCloud, Machine: machine, Cloud: s.Cloud, Key: &key, URL: s.URL, Updated: s.Updated})
}

// Adopt records a session file a vendor's CLI just wrote on machine for this operation
// (its state now), so undo sets it aside, unless it grew since.
func (j *Journal) Adopt(fsys host.FS, machine, p string) error {
	st, err := fileState(fsys, machine, p)
	if err != nil {
		return err
	}
	return j.record(Entry{Op: OpAdopt, Machine: machine, Path: p, Size: st.Size, Sum: st.Sum})
}

// ChangedDir records that the agent itself moved key to dir (from from), and the state
// it left its file in, so undo can change it back while nothing used the session since.
func (j *Journal) ChangedDir(fsys host.FS, machine string, key agent.SessionKey, file, from, dir string) error {
	st, err := fileState(fsys, machine, file)
	if err != nil {
		return err
	}
	return j.record(Entry{Op: OpChangeDir, Machine: machine, Path: file, Key: &key, From: from, Dir: dir, Size: st.Size, Sum: st.Sum})
}

// Worktree records a worktree hopsesh is about to add at path to the checkout dir on
// machine, with the folders above it that adding it makes, so undo removes them.
func (j *Journal) Worktree(machine, dir, path string) error {
	if err := j.recordDirs(os.Stat, machine, path); err != nil {
		return err
	}
	return j.record(Entry{Op: OpWorktree, Machine: machine, Path: path, From: dir})
}

// Clone records a repository hopsesh is about to clone at path on this machine (machine:
// its name), with the folders above it the clone makes, so undo removes them while
// nothing in them is new.
func (j *Journal) Clone(machine, path string) error {
	_, err := os.Stat(path)
	created := errors.Is(err, fs.ErrNotExist)
	if created {
		if err := j.recordDirs(os.Stat, machine, path); err != nil {
			return err
		}
	}
	return j.record(Entry{Op: OpClone, Machine: machine, Path: path, Created: created})
}

// Mkdir makes the folder path on this machine (machine: its name) with the folders above
// it, recording the ones it makes so undo removes them while they are empty.
func (j *Journal) Mkdir(machine, path string) error {
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err := j.recordDirs(os.Stat, machine, path); err != nil {
		return err
	}
	if err := j.record(Entry{Op: OpMkdir, Machine: machine, Path: path}); err != nil {
		return err
	}
	return os.MkdirAll(path, 0o755)
}

// Ref records a ref hopsesh set to sha in the checkout dir on machine (prev: what it was,
// "" when new), so undo puts it back.
func (j *Journal) Ref(machine, dir, ref, sha, prev string) error {
	return j.record(Entry{Op: OpRef, Machine: machine, Path: dir, Ref: ref, Sha: sha, Prev: prev})
}

// RenamedBranch records a branch renamed from from to ref (both full ref names) at sha in
// the checkout dir; created: the operation made the branch too, so undo deletes it rather
// than giving back the old name.
func (j *Journal) RenamedBranch(machine, dir, from, ref, sha string, created bool) error {
	return j.record(Entry{Op: OpRef, Machine: machine, Path: dir, From: from, Ref: ref, Sha: sha, Created: created})
}

// Remote names a journal on another machine's hopsesh.
type Remote struct {
	Machine string `json:"machine"` // as this machine's configuration names it
	ID      string `json:"id"`
}

// AddRemote records a journal the same operation left on another machine.
func (j *Journal) AddRemote(machine, id string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Remote = append(j.Remote, Remote{Machine: machine, ID: id})
	return j.saveLocked()
}

// RecordCreated records a file another program just created for this operation (an
// agent's own importer), so undo removes it.
func (j *Journal) RecordCreated(machine, p string) error {
	return j.record(Entry{Op: OpCreate, Machine: machine, Path: p})
}

// RecordCreatedSession records a session the agent's own program is about to create in its
// database on machine for this operation, so undo deletes it, while nothing used it since
// Seal recorded its stamp. Recording one already recorded does nothing.
func (j *Journal) RecordCreatedSession(machine string, key agent.SessionKey) error {
	j.mu.Lock()
	for _, e := range j.Entries {
		if e.Op == OpVendorSession && e.Created && e.Machine == machine && e.Key != nil && *e.Key == key {
			j.mu.Unlock()
			return nil
		}
	}
	j.mu.Unlock()
	return j.record(Entry{Op: OpVendorSession, Machine: machine, Key: &key, Created: true})
}

// StampCreatedSession records the stamp of a session the operation created, right after the
// agent made it, when it has none yet: what undo deletes without force is then that
// session as the operation made it, also when a recovery runs Seal again later.
func (j *Journal) StampCreatedSession(machine string, key agent.SessionKey, stamp agent.SessionStamp) error {
	if stamp == "" {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for i, e := range j.Entries {
		if e.Op == OpVendorSession && e.Created && e.Machine == machine && e.Key != nil && *e.Key == key {
			if e.Stamp != "" {
				return nil
			}
			j.Entries[i].Stamp = stamp
			return j.saveLocked()
		}
	}
	return nil
}

// ForgetSession drops the entry of a session the operation did not change after all: one
// it was to create that the agent already had (its import found another session at that
// id, and nothing stamped it as the operation's), or one it set aside whose delete the
// agent refused. Undo then leaves that session as it is.
func (j *Journal) ForgetSession(machine string, key agent.SessionKey, created bool) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := len(j.Entries) - 1; i >= 0; i-- {
		e := j.Entries[i]
		if e.Op != OpVendorSession || e.Created != created || e.Machine != machine || e.Key == nil || *e.Key != key {
			continue
		}
		if created && e.Stamp != "" {
			return nil // the operation made it
		}
		j.Entries = append(j.Entries[:i], j.Entries[i+1:]...)
		return j.saveLocked()
	}
	return nil
}

// SetAsideSession reports whether the operation set aside (deleted after a backup) the
// session on machine.
func (j *Journal) SetAsideSession(machine string, key agent.SessionKey) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, e := range j.Entries {
		if e.Op == OpVendorSession && !e.Created && e.Machine == machine && e.Key != nil && *e.Key == key {
			return true
		}
	}
	return false
}

// sameSession reports whether two entries are the same session's of the same op.
func sameSession(a, b Entry) bool {
	return a.Op == b.Op && a.Created == b.Created && a.Machine == b.Machine && a.Key != nil && b.Key != nil && *a.Key == *b.Key
}

// DeletedSession records a session about to be deleted from an agent's database on machine
// (set aside), backed up first to the file backup at stamp, so undo imports it again.
func (j *Journal) DeletedSession(machine string, key agent.SessionKey, backup string, stamp agent.SessionStamp) error {
	if backup == "" {
		return errors.New("a session is deleted only once it is backed up")
	}
	return j.record(Entry{Op: OpVendorSession, Machine: machine, Key: &key, Backup: backup, Stamp: stamp})
}

// ChangedSessionDir is ChangedDir for a session an agent keeps in a database, recorded
// before the change with the session's stamp then: its stamp guards undo, since its file
// (an anchor) does not change when it is used. RestampSessionDir records the stamp the
// change left.
func (j *Journal) ChangedSessionDir(machine string, key agent.SessionKey, file, from, dir string, stamp agent.SessionStamp) error {
	if stamp == "" {
		return errors.New("a folder change of a session kept in a database names its stamp")
	}
	return j.record(Entry{Op: OpChangeDir, Machine: machine, Path: file, Key: &key, From: from, Dir: dir, Stamp: stamp})
}

// RestampSessionDir records the stamp a folder change (ChangedSessionDir) left the session
// at.
func (j *Journal) RestampSessionDir(machine string, key agent.SessionKey, stamp agent.SessionStamp) error {
	if stamp == "" {
		return errors.New("a folder change of a session kept in a database names its stamp")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for i := len(j.Entries) - 1; i >= 0; i-- {
		if e := j.Entries[i]; e.Op == OpChangeDir && e.Stamp != "" && e.Machine == machine && e.Key != nil && *e.Key == key {
			j.Entries[i].Stamp = stamp
			return j.saveLocked()
		}
	}
	return fmt.Errorf("no folder change of %s is recorded", key.Session)
}

// Forget drops the entries for a machine whose own hopsesh journals those writes (the
// sender of a push replays and journals them there).
func (j *Journal) Forget(machine string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	kept := j.Entries[:0]
	for _, e := range j.Entries {
		if e.Machine != machine {
			kept = append(kept, e)
		}
	}
	j.Entries = kept
	return j.saveLocked()
}

// record writes an entry ahead of the operation it describes.
func (j *Journal) record(e Entry) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Entries = append(j.Entries, e)
	return j.saveLocked()
}

// recordDirs records the folders above p that do not exist yet, which writing p makes:
// the outermost first, so undo, which goes backwards, removes the innermost first.
func (j *Journal) recordDirs(stat func(string) (fs.FileInfo, error), machine, p string) error {
	var missing []string
	for d := parentDir(p); d != "" && len(missing) < 64; d = parentDir(d) {
		// A folder that cannot be checked is not one the write makes: it is left alone.
		if _, err := stat(d); !errors.Is(err, fs.ErrNotExist) {
			break
		}
		missing = append(missing, d)
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := j.record(Entry{Op: OpMkdir, Machine: machine, Path: missing[i]}); err != nil {
			return err
		}
	}
	return nil
}

// parentDir is the folder holding p, for this machine's paths or another's (/ or \
// separated); "" at a root.
func parentDir(p string) string {
	i := strings.LastIndexAny(p, `/\`)
	if i <= 0 || i == 2 && p[1] == ':' {
		return ""
	}
	return p[:i]
}

// Changes counts what the operation changed (the folders its writes made are part of
// those writes).
func (j *Journal) Changes() int {
	n := 0
	for _, e := range j.Entries {
		if e.Op != OpMkdir {
			n++
		}
	}
	return n
}

// WriteFile replaces or creates a file, keeping a copy of the old one.
func (j *Journal) WriteFile(fsys host.FS, machine, p string, b []byte, perm fs.FileMode) error {
	e := Entry{Op: OpCreate, Machine: machine, Path: p}
	if _, err := fsys.Stat(p); err == nil {
		backup, err := j.backup(fsys, p)
		if err != nil {
			return err
		}
		e.Op, e.Backup = OpReplace, backup
	} else if err := j.recordDirs(fsys.Stat, machine, p); err != nil {
		return err
	}
	if err := j.record(e); err != nil {
		return err
	}
	return fsys.WriteFile(p, b, perm)
}

// Append adds to a file, remembering where and what, so undo can take out exactly these
// bytes, even from between lines written later when they are Standalone.
func (j *Journal) Append(fsys host.FS, machine, p string, b []byte, o agent.AppendOptions) error {
	sum := sha256.Sum256(b)
	e := Entry{Op: OpAppend, Machine: machine, Path: p, Len: int64(len(b)), Sum: hex.EncodeToString(sum[:]), KeepMtime: o.KeepMtime, Standalone: o.Standalone}
	fi, err := fsys.Stat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		e.Created, e.KeepMtime = true, false // undo removes it once nothing else is in it
		if err := j.recordDirs(fsys.Stat, machine, p); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		e.Size, e.Mtime = fi.Size(), fi.ModTime()
	}
	if err := j.record(e); err != nil {
		return err
	}
	return fsys.Append(p, b, o)
}

// undoAppend removes the bytes an Append added (and the newline Append may have put
// before them); if they changed, nothing is. What was written after Standalone bytes
// stays; after other bytes it built on them, so a forced undo cuts the file there.
func undoAppend(fsys host.FS, e Entry) error {
	fi, err := fsys.Stat(e.Path)
	if err != nil {
		return err
	}
	data, err := fsys.ReadFile(e.Path, fi.Size()+1)
	if err != nil {
		return err
	}
	at, lead, ok := findAppended(data, e)
	if !ok && !e.Created && fi.Size() == e.Size {
		return nil // the append never happened (the operation stopped first): nothing to cut
	}
	if !ok {
		return fmt.Errorf("what hopsesh added to %s has changed since; left as it is", e.Path)
	}
	end := at + lead + e.Len
	if !e.Standalone {
		end = int64(len(data)) // Undo refused this unless forced
	}
	if end == int64(len(data)) {
		if e.Created && at == 0 {
			return fsys.Remove(e.Path) // nothing else is in it
		}
		if err := fsys.Truncate(e.Path, at); err != nil {
			return err
		}
	} else {
		// Keep the newline Append put in front: it ends the line before, which later lines
		// now follow.
		kept := append(append([]byte{}, data[:at+lead]...), data[end:]...)
		if err := fsys.WriteFile(e.Path, kept, fi.Mode().Perm()); err != nil {
			return err
		}
		return nil // the file has newer content: its time stays current
	}
	if e.KeepMtime {
		return fsys.Chtimes(e.Path, e.Mtime)
	}
	return nil
}

// findAppended locates the bytes an Append added: where it put them (after a newline
// Append may have added first), else at the start of a line, for when an earlier append
// to the same file was taken out since. It returns their offset and whether that
// newline comes first.
func findAppended(data []byte, e Entry) (at, lead int64, ok bool) {
	match := func(from int64) bool {
		if from < 0 || from+e.Len > int64(len(data)) {
			return false
		}
		sum := sha256.Sum256(data[from : from+e.Len])
		return hex.EncodeToString(sum[:]) == e.Sum
	}
	if match(e.Size) {
		return e.Size, 0, true
	}
	if e.Size < int64(len(data)) && data[e.Size] == '\n' && match(e.Size+1) {
		return e.Size, 1, true
	}
	for from := int64(0); from+e.Len <= int64(len(data)); from++ {
		if (from == 0 || data[from-1] == '\n') && match(from) {
			return from, 0, true
		}
	}
	return 0, 0, false
}

// Rename moves a file, remembering where from.
func (j *Journal) Rename(fsys host.FS, machine, from, to string) error {
	if _, err := fsys.Stat(to); err == nil {
		return fmt.Errorf("%s already exists", to)
	}
	if err := j.recordDirs(fsys.Stat, machine, to); err != nil {
		return err
	}
	if err := j.record(Entry{Op: OpRename, Machine: machine, Path: to, From: from}); err != nil {
		return err
	}
	return fsys.Rename(from, to)
}

// Place installs a staged local file at dst on this machine (moving, not copying, when
// both are on one volume). An existing dst is kept in the journal.
func (j *Journal) Place(machine, staged, dst string, perm fs.FileMode) error {
	e := Entry{Op: OpCreate, Machine: machine, Path: dst}
	_, statErr := os.Lstat(dst)
	if statErr == nil {
		e.Op, e.Backup = OpReplace, j.backupName(dst)
	} else if err := j.recordDirs(os.Stat, machine, dst); err != nil {
		return err
	}
	// Recorded before the old file moves into the journal: killed in between, undo still
	// knows where it is (and finds it in place when it never moved).
	if err := j.record(e); err != nil {
		return err
	}
	if e.Op == OpReplace {
		if err := moveFile(dst, e.Backup); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if err := moveFile(staged, dst); err != nil {
		return err
	}
	return os.Chmod(dst, perm)
}

// ArchivedSuffix ends the name of a file or folder archived beside itself (Archive).
const ArchivedSuffix = ".hopsesh-archived-"

// Archive moves p, a file or a folder, out of the way, undoably (an OpRename undo moves
// back). On this machine (local) it goes into the journal; elsewhere, or when it cannot
// be moved there (another volume), beside itself as <p>.hopsesh-archived-<journal id>,
// which no agent lists. It returns where p went.
func (j *Journal) Archive(fsys host.FS, machine, p string, local bool) (string, error) {
	if _, err := fsys.Stat(p); err != nil {
		return "", err
	}
	if local {
		dst := j.backupName(p)
		if err := j.record(Entry{Op: OpRename, Machine: machine, Path: dst, From: p}); err != nil {
			return "", err
		}
		if err := os.Rename(p, dst); err == nil {
			return dst, nil
		}
		// Not moved (another volume): forget it and archive it beside itself instead.
		j.mu.Lock()
		if n := len(j.Entries); n > 0 && j.Entries[n-1].Path == dst {
			j.Entries = j.Entries[:n-1]
		}
		err := j.saveLocked()
		j.mu.Unlock()
		if err != nil {
			return "", err
		}
	}
	dst := p + ArchivedSuffix + j.ID
	return dst, j.Rename(fsys, machine, p, dst)
}

// SetAside moves a local file into the journal (it comes back on undo).
func (j *Journal) SetAside(machine, p string) error {
	if _, err := os.Lstat(p); err != nil {
		return nil
	}
	backup := j.backupName(p)
	if err := j.record(Entry{Op: OpRename, Machine: machine, Path: backup, From: p}); err != nil {
		return err
	}
	return moveFile(p, backup)
}

func (j *Journal) backupName(p string) string {
	j.mu.Lock()
	n := len(j.Entries)
	j.mu.Unlock()
	return filepath.Join(j.dir, "backup", fmt.Sprintf("%04d-%s", n, filepath.Base(p)))
}

func (j *Journal) backup(fsys host.FS, p string) (string, error) {
	dst := j.backupName(p)
	return dst, copyOut(fsys, p, dst)
}

// copyOut copies a file from a machine to a local file.
func copyOut(fsys host.FS, p, dst string) error {
	src, err := fsys.Open(p)
	if err != nil {
		return err
	}
	defer src.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, src); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Undo reverses a journal's entries, newest first, reaching machines, remotes and clouds
// through r (what it cannot reach is reported). Unless force, it refuses (ErrChanged) when
// something the operation did changed since: undoing would lose that later work. A forced
// undo deletes a pushed ref wherever it points now. A cloud session undo cannot archive is
// recorded in Manual, for the user.
func (j *Journal) Undo(ctx context.Context, r Reach, force bool) error {
	return j.undo(ctx, r, force, nil)
}

// UndoAfter permits only lineage compensation written by an already undone leg of
// the same composite transaction. Native transcript and code checks remain active.
func (j *Journal) UndoAfter(ctx context.Context, r Reach, force bool, later []*Journal) error {
	touched := map[string]bool{}
	for _, l := range later {
		if !l.Undone {
			return fmt.Errorf("later leg is not undone")
		}
		for _, e := range l.Entries {
			if strings.HasSuffix(e.Path, lineage.Suffix) || strings.HasSuffix(e.Path, lineage.TreeSuffix) {
				touched[e.Machine+"\x00"+e.Path] = true
			}
		}
	}
	return j.undo(ctx, r, force, func(machine, path string) bool { return touched[machine+"\x00"+path] })
}
func (j *Journal) undo(ctx context.Context, r Reach, force bool, skip func(string, string) bool) error {
	if !force {
		if err := j.changed(ctx, r, skip); err != nil {
			return err
		}
	}
	if j.UndoTime.IsZero() {
		j.UndoTime = time.Now().UTC()
		if err := j.Save(); err != nil {
			return err
		}
	}
	captured := j.captureLineage(r)
	var problems, kept, left []string
	var manual []Manual
	// Backups of sessions set aside that were not imported again: the operation wrote them
	// (OpCreate, before the delete), and they are the only copy left. A backup is the file
	// the entry names and the files beside it named after it (keptBackup).
	keepBackup := map[string]bool{}
	// Sessions the operation created whose delete did not happen in this undo: the session
	// set aside at the same id is not put back over them.
	notDeleted := map[string]bool{}
	// Worktrees go first: a branch is only renamed or deleted once no worktree hopsesh made
	// has it checked out.
	for i := len(j.Entries) - 1; i >= 0; i-- {
		if e := j.Entries[i]; e.Op == OpWorktree {
			if err := undoWorktree(ctx, r, e, force); err != nil {
				problems = append(problems, fmt.Sprintf("the worktree %s: %v", e.Path, err))
			}
		}
	}
	for i := len(j.Entries) - 1; i >= 0; i-- {
		e := j.Entries[i]
		if e.Reverted {
			continue // an earlier undo or rollback reversed it
		}
		switch e.Op {
		case OpWorktree:
			continue
		case OpClone:
			if work, err := undoClone(ctx, r, e); err != nil {
				problems = append(problems, fmt.Sprintf("the clone %s: %v", e.Path, err))
			} else if work != "" {
				left = append(left, e.Path+": "+work)
			}
			continue
		case OpRef:
			if err := undoRef(ctx, r, e, force); err != nil {
				problems = append(problems, fmt.Sprintf("%s: %v", shortRef(e.Ref), err))
			}
			continue
		case OpPushRef:
			if e.Keep {
				kept = append(kept, e.Remote+" "+shortRef(e.Ref))
				continue
			}
			if err := undoPushRef(ctx, r, e, force); err != nil {
				problems = append(problems, fmt.Sprintf("%s on %s: %v", shortRef(e.Ref), e.Remote, err))
			}
			continue
		case OpDeletedRef:
			if r.Refs == nil {
				problems = append(problems, fmt.Sprintf("%s on %s: the remote cannot be reached from here", shortRef(e.Ref), e.Remote))
			} else if err := r.Refs.RestoreRef(ctx, e.Machine, e.Path, e.Remote, e.Ref, e.Sha); err != nil {
				problems = append(problems, fmt.Sprintf("%s on %s: %v", shortRef(e.Ref), e.Remote, err))
			}
			continue
		case OpChangeDir:
			switch {
			case e.Key == nil:
			case r.Dirs == nil:
				problems = append(problems, fmt.Sprintf("%s: its folder can't be changed back from here", e.Key.Session))
			default:
				if err := r.Dirs.ChangeDir(ctx, e.Machine, *e.Key, e.From); err != nil {
					problems = append(problems, fmt.Sprintf("changing %s back to %s: %v", e.Key.Session, e.From, err))
				}
			}
			continue
		case OpVendorSession:
			if e.Created && e.Undoing {
				continue // an earlier undo deleted it
			}
			var restored bool
			var note string
			var err error
			mark := func() error { return j.markUndoing(i) }
			switch sk := e.Machine + "\x00" + sessionMark(e); {
			case !e.Created && notDeleted[sk]:
				err = errors.New("it is put back once the session this made at its id is deleted")
			default:
				restored, note, err = undoVendorSession(ctx, r, e, force, mark)
				if e.Created && !restored {
					notDeleted[sk] = true
				}
			}
			if !e.Created && !restored && e.Backup != "" {
				keepBackup[e.Machine+"\x00"+e.Backup] = true
			}
			if note != "" {
				left = append(left, note)
			}
			if err != nil {
				what := "deleting"
				if !e.Created {
					what = "restoring"
				}
				if e.Backup != "" && !e.Created {
					err = fmt.Errorf("%w (its backup stays at %s)", err, e.Backup)
				}
				problems = append(problems, fmt.Sprintf("%s the %s session %s: %v", what, e.Key.Agent, e.Key.Session, err))
			}
			continue
		case OpCloud:
			if e.Key == nil {
				continue
			}
			err := ErrManual
			if r.Clouds != nil {
				err = r.Clouds.Archive(ctx, e.Cloud, *e.Key)
			}
			switch {
			case errors.Is(err, ErrManual):
				manual = append(manual, Manual{Cloud: e.Cloud, Key: *e.Key, URL: e.URL})
			case err != nil:
				problems = append(problems, fmt.Sprintf("the %s session %s: %v", e.Cloud, e.Key.Session, err))
			}
			continue
		}
		fsys, err := r.fs(e.Machine)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s on %s: %v", e.Path, e.Machine, err))
			continue
		}
		if e.Op == OpCreate && keptBackup(keepBackup, e.Machine, e.Path) {
			continue
		}
		if e.Op == OpAdopt {
			err = j.setAside(fsys, i, e.Path)
		} else {
			err = undoEntry(fsys, e)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, fmt.Sprintf("%s: %v", e.Path, err))
			continue
		}
		if e.Op == OpMkdir {
			if _, err := fsys.Stat(e.Path); !errors.Is(err, fs.ErrNotExist) {
				continue // left while it holds something: a later undo tries again
			}
		}
		if err := j.markReverted(i); err != nil {
			problems = append(problems, err.Error())
		}
	}
	if len(problems) == 0 {
		if err := j.compensateLineage(r, captured); err != nil {
			problems = append(problems, err.Error())
		}
	}
	j.mu.Lock()
	j.Undone, j.Manual, j.Kept, j.Left = len(problems) == 0, manual, kept, left
	err := j.saveLocked()
	j.mu.Unlock()
	if err != nil {
		problems = append(problems, err.Error())
	}
	if len(problems) > 0 {
		return fmt.Errorf("undo was incomplete:\n  %s", strings.Join(problems, "\n  "))
	}
	return nil
}

// keptBackup reports whether path on machine is one of the backups undo keeps: the file a
// set-aside entry names, or a file beside it named after it (<name>.<anything>, as a
// module that backs up a session in several files writes them).
func keptBackup(keep map[string]bool, machine, path string) bool {
	if keep[machine+"\x00"+path] {
		return true
	}
	for k := range keep {
		m, backup, _ := strings.Cut(k, "\x00")
		if m != machine {
			continue
		}
		stem := backup
		if i := strings.LastIndexByte(backup, '.'); i > strings.LastIndexAny(backup, `/\`) {
			stem = backup[:i]
		}
		if strings.HasPrefix(path, stem+".") {
			return true
		}
	}
	return false
}

// markReverted records that undo reversed entry i, so an undo after this one, should this
// one not finish, leaves it alone.
func (j *Journal) markReverted(i int) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.Entries[i].Reverted = true
	return j.saveLocked()
}

// Rollback undoes what an operation that failed part way wrote, right away, so the
// operation leaves nothing behind (as if it had not run). cause is why it failed, kept in
// the journal (Failure). It is a forced Undo: nothing used those writes since. When it
// returns nil the journal is RolledBack and Undone; otherwise what could not be undone is
// in the error and stays in the journal, for hopsesh undo to finish.
func (j *Journal) Rollback(ctx context.Context, r Reach, cause error) error {
	if err := j.Fail(cause); err != nil {
		return err
	}
	if err := j.undo(ctx, r, true, nil); err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.RolledBack = true
	return j.saveLocked()
}

// Fail records why the operation stopped part way (Failure), for one whose writes stay
// until the user undoes them.
func (j *Journal) Fail(cause error) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if cause != nil {
		j.Failure = cause.Error()
	}
	return j.saveLocked()
}

// markUndoing records that undo deleted entry i's session or began restoring it.
func (j *Journal) markUndoing(i int) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.Entries[i].Undoing {
		return nil
	}
	j.Entries[i].Undoing = true
	return j.saveLocked()
}

// undoVendorSession deletes a session the operation created in an agent's database, at the
// stamp Seal recorded (forced: at its stamp now), or puts back one it set aside. A created
// session already gone is fine. mark records, before a restore and after a delete, that
// undo took that step (Entry.Undoing).
//
// A session set aside is imported again from its backup when it is gone; one there at the
// stamp it was set aside at was never deleted, which is fine too. One there at another
// stamp may be one a restore began (an import gives a session a new stamp) or one with
// other work: the restore, which leaves the backup's messages as they are and refuses
// others (ErrDiverged), tells them apart. Other work is left as it is: unforced that is a
// problem, forced it is noted (left). restored says the session set aside is as it was,
// so its backup may go.
func undoVendorSession(ctx context.Context, r Reach, e Entry, force bool, mark func() error) (restored bool, left string, err error) {
	if e.Key == nil {
		return true, "", nil
	}
	if r.Sessions == nil {
		return false, "", errors.New("its agent cannot be reached from here")
	}
	if !e.Created {
		now, err := r.Sessions.Stamp(ctx, e.Machine, *e.Key)
		switch {
		case errors.Is(err, agent.ErrNotFound):
		case err != nil:
			return false, "", err
		case now == e.Stamp && !e.Undoing:
			return true, "", nil
		}
		if err := mark(); err != nil {
			return false, "", err
		}
		_, err = r.Sessions.Restore(ctx, e.Machine, *e.Key, e.Backup)
		switch {
		case err == nil:
			return true, "", nil
		case !errors.Is(err, agent.ErrDiverged):
			return false, "", err
		case force:
			return false, fmt.Sprintf("the %s session %s holds other work than it held when it was set aside, so it stays as it is; its backup is %s", e.Key.Agent, e.Key.Session, e.Backup), nil
		}
		return false, "", fmt.Errorf("it holds other work than it held when it was set aside; undo with force to leave it as it is")
	}
	expect := e.Stamp
	if force || expect == "" {
		now, err := r.Sessions.Stamp(ctx, e.Machine, *e.Key)
		switch {
		case errors.Is(err, agent.ErrNotFound):
			return true, "", mark()
		case force && errors.Is(err, agent.ErrNotInstalled):
			// No database where the agent keeps it now: forced, there is nothing to delete
			// here, which is said (it may be one the agent keeps elsewhere).
			return true, fmt.Sprintf("the %s session %s was not deleted: %v", e.Key.Agent, e.Key.Session, err), mark()
		case err != nil:
			return false, "", err
		}
		if expect == "" && !force {
			return false, "", errors.New("its state was never recorded; undo with force to delete it")
		}
		expect = now
	}
	err = r.Sessions.Delete(ctx, e.Machine, *e.Key, expect)
	if errors.Is(err, agent.ErrNotFound) {
		err = nil
	}
	if err != nil {
		return false, "", err
	}
	return true, "", mark()
}

// undoPushRef deletes a pushed ref while it still points at what was pushed; forced, at
// whatever it points at now. A ref that is gone already is fine.
func undoPushRef(ctx context.Context, r Reach, e Entry, force bool) error {
	if r.Refs == nil {
		return errors.New("the remote cannot be reached from here")
	}
	expect := e.Sha
	if force {
		now, err := r.Refs.RemoteRef(ctx, e.Machine, e.Path, e.Remote, e.Ref)
		if err != nil {
			return err
		}
		if now == "" {
			return nil
		}
		expect = now
	}
	return r.Refs.DeleteRef(ctx, e.Machine, e.Path, e.Remote, e.Ref, expect)
}

// undoWorktree removes a worktree hopsesh added (one already gone is fine).
func undoWorktree(ctx context.Context, r Reach, e Entry, force bool) error {
	if r.Git == nil {
		return errors.New("git cannot be reached from here")
	}
	return r.Git.RemoveWorktree(ctx, e.From, e.Path, force)
}

// undoClone removes a clone hopsesh made while everything in it is on its remote, and
// puts back the empty folder it was cloned into. A clone with work of its own stays: it
// returns what that work is.
func undoClone(ctx context.Context, r Reach, e Entry) (string, error) {
	if r.Git == nil {
		return "", errors.New("git cannot be reached from here")
	}
	work, err := r.Git.CloneWork(ctx, e.Path)
	if err != nil || work != "" {
		return work, err
	}
	if err := r.Git.RemoveClone(ctx, e.Path); err != nil {
		return "", err
	}
	if !e.Created {
		return "", os.MkdirAll(e.Path, 0o755)
	}
	return "", nil
}

// undoRef puts a ref back while it points at what hopsesh left; forced, wherever it points.
// A ref that is gone already is fine.
func undoRef(ctx context.Context, r Reach, e Entry, force bool) error {
	if r.Git == nil {
		return errors.New("git cannot be reached from here")
	}
	now, err := r.Git.Ref(ctx, e.Path, e.Ref)
	if err != nil || now == "" {
		return err
	}
	if now != e.Sha && !force {
		return fmt.Errorf("it moved on to %s", short(now))
	}
	switch {
	case e.From != "" && !e.Created:
		return r.Git.RenameBranch(ctx, e.Path, e.Ref, e.From)
	case e.Prev == "":
		return r.Git.SetRef(ctx, e.Path, e.Ref, "", now)
	}
	return r.Git.SetRef(ctx, e.Path, e.Ref, e.Prev, now)
}

// setAside moves the file of entry i (on any machine) into the journal's backup folder.
func (j *Journal) setAside(fsys host.FS, i int, p string) error {
	dst := filepath.Join(j.dir, "backup", fmt.Sprintf("adopted-%04d-%s", i, filepath.Base(p)))
	if err := copyOut(fsys, p, dst); err != nil {
		return err
	}
	return fsys.Remove(p)
}

func undoEntry(fsys host.FS, e Entry) error {
	switch e.Op {
	case OpCreate:
		return fsys.Remove(e.Path)
	case OpReplace:
		b, err := os.ReadFile(e.Backup)
		if err != nil {
			return err
		}
		return fsys.WriteFile(e.Path, b, 0o600)
	case OpAppend:
		return undoAppend(fsys, e)
	case OpRename:
		return fsys.Rename(e.Path, e.From)
	case OpMkdir:
		// Left alone once it holds something else: what is in it is not the operation's.
		if in, err := fsys.ReadDir(e.Path); err != nil || len(in) > 0 {
			return err
		}
		return fsys.Remove(e.Path)
	}
	return fmt.Errorf("unknown journal operation %q", e.Op)
}

// List returns the journals, newest first.
func List(stateDir string) ([]*Journal, error) {
	entries, err := os.ReadDir(Dir(stateDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*Journal
	for _, e := range entries {
		if j, err := Load(stateDir, e.Name()); err == nil {
			out = append(out, j)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID > out[b].ID })
	return out, nil
}

// Load reads one journal.
func Load(stateDir, id string) (*Journal, error) {
	dir := filepath.Join(Dir(stateDir), filepath.Base(id))
	b, err := os.ReadFile(filepath.Join(dir, "journal.json"))
	if err != nil {
		return nil, err
	}
	var j Journal
	if err := json.Unmarshal(b, &j); err != nil {
		return nil, err
	}
	j.dir = dir
	return &j, nil
}

func moveFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Remove(src)
}
