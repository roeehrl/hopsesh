package move

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/repos"
)

// ProgressUpdate describes structured transfer progress for progress bars and ETA estimates.
type ProgressUpdate struct {
	Label      string `json:"label"`
	Phase      string `json:"phase,omitempty"`
	Done       int    `json:"done,omitempty"`
	Total      int    `json:"total,omitempty"`
	BytesDone  int64  `json:"bytesDone,omitempty"`
	BytesTotal int64  `json:"bytesTotal,omitempty"`
	Percent    int    `json:"percent,omitempty"` // 0..100
}

type progressDetailKey struct{}

// WithProgressDetail attaches a structured progress sink to ctx for long-running transfers.
func WithProgressDetail(ctx context.Context, fn func(ProgressUpdate)) context.Context {
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, progressDetailKey{}, fn)
}

func progressSink(ctx context.Context, env Env) func(ProgressUpdate) {
	if env.ProgressDetail != nil {
		return env.ProgressDetail
	}
	if fn, ok := ctx.Value(progressDetailKey{}).(func(ProgressUpdate)); ok {
		return fn
	}
	return nil
}

func emitProgress(ctx context.Context, env Env, u ProgressUpdate) {
	if u.Percent < 0 {
		u.Percent = 0
	}
	if u.Percent > 100 {
		u.Percent = 100
	}
	if fn := progressSink(ctx, env); fn != nil {
		fn(u)
	}
}

// progressThrottle limits high-frequency loop progress emissions (e.g., thousands of files)
// while always allowing the first and final update through.
type progressThrottle struct {
	last time.Time
}

func (t *progressThrottle) allow(done, total int) bool {
	if done <= 1 || (total > 0 && done >= total) {
		t.last = time.Now()
		return true
	}
	if time.Since(t.last) >= 150*time.Millisecond {
		t.last = time.Now()
		return true
	}
	return false
}

// errFailpoint wraps a simulated crash error injected by Env.Failpoint so rollbackFailed
// leaves the interrupted journal intact for crash-recovery tests.
type errFailpoint struct {
	err error
}

func (e errFailpoint) Error() string { return e.err.Error() }
func (e errFailpoint) Unwrap() error { return e.err }

func unwrapFailpoint(err error) (error, bool) {
	var fp errFailpoint
	if errors.As(err, &fp) {
		return fp.err, true
	}
	return err, false
}

// rollbackFailed reverses every change recorded in j when a move or continuation fails
// (outside simulated crash failpoints), so a failed transfer leaves nothing behind: it is
// all or nothing. A rollback that cannot undo everything returns a *RollbackError, which
// names what is left and the hopsesh undo command that finishes it.
func rollbackFailed(ctx context.Context, p *Plan, in Input, env Env, j *journal.Journal, res *Result, cause error) error {
	if cause == nil {
		return nil
	}
	if unwrapped, isFP := unwrapFailpoint(cause); isFP {
		return unwrapped
	}
	if j == nil {
		return cause
	}
	// A transfer stopped by Ctrl-C (its context canceled) is still rolled back.
	ctx = context.WithoutCancel(ctx)
	reach := reachOf(ctx, p, in)
	reach.Git = repos.LocalGit{}
	changes := j.Changes()
	if undoErr := j.Rollback(ctx, reach, cause); undoErr != nil {
		if e := j.SealWith(ctx, reachOf(ctx, p, in)); e != nil && res != nil {
			res.Warnings = append(res.Warnings, "could not record what this changed, for a safe undo: "+e.Error())
		}
		return &RollbackError{Cause: cause, Journal: j.ID, Problem: undoErr}
	}
	if p != nil && p.OperationID != "" && env.StateDir != "" {
		_ = os.Remove(operationPath(env, p.OperationID))
	}
	if changes == 0 {
		return cause
	}
	return &RollbackError{Cause: cause, Journal: j.ID, Changes: changes}
}

// RollbackError is the error of a transfer that failed part way. Its automatic rollback
// undid the Changes it had made; or, when Problem is set, could not undo all of them; or,
// when Kept says why, it left them on purpose. hopsesh undo Journal removes what is left.
type RollbackError struct {
	Cause   error
	Journal string
	Changes int
	Problem error
	Kept    string
}

// Incomplete reports whether the transfer left writes behind.
func (e *RollbackError) Incomplete() bool { return e.Problem != nil || e.Kept != "" }

// UndoCommand is the command that undoes what the transfer left.
func (e *RollbackError) UndoCommand() string { return "hopsesh undo " + e.Journal }

func (e *RollbackError) Error() string {
	switch {
	case e.Kept != "":
		return fmt.Sprintf("%v\n%s\nTo remove everything it wrote instead, run: %s", e.Cause, e.Kept, e.UndoCommand())
	case e.Problem != nil:
		problem := strings.TrimPrefix(e.Problem.Error(), "undo was incomplete:")
		return fmt.Sprintf("%v\nThe automatic rollback did not finish, so part of what this wrote is still there:%s\nTo remove the rest, run: %s", e.Cause, indentLines(problem), e.UndoCommand())
	}
	return fmt.Sprintf("%s.\nhopsesh rolled back everything this wrote (%d change(s)), so nothing of it is left.", strings.TrimRight(e.Cause.Error(), ". \n"), e.Changes)
}

func (e *RollbackError) Unwrap() error { return e.Cause }

// errKept marks a failure whose writes stay on purpose (why says so), rather than being
// rolled back: the session a vendor's importer made, for the user to look at.
type errKept struct {
	err error
	why string
}

func (e errKept) Error() string { return e.err.Error() }
func (e errKept) Unwrap() error { return e.err }

// settleFailed ends a continuation that failed: it rolls back what it wrote, unless the
// failure is one whose writes stay (errKept), or one that running the same transfer again
// (its operation id) finishes (recoverable). A session tree that stops before all its
// sessions are written is always rolled back. What stays is recorded in the journal (Failure) and the
// error names the undo command.
func settleFailed(ctx context.Context, p *Plan, in Input, env Env, j *journal.Journal, res *Result, cause error) error {
	if cause == nil || j == nil {
		return cause
	}
	if _, isFP := unwrapFailpoint(cause); isFP {
		return rollbackFailed(ctx, p, in, env, j, res, cause)
	}
	why := ""
	var kept errKept
	switch {
	case errors.As(cause, &kept):
		why = kept.why
	case recoverable(env, p, cause):
		why = fmt.Sprintf("The session was written (or its write may have been), so it is kept: to finish, run the same pull again with --operation-id %s.", p.OperationID)
	default:
		return rollbackFailed(ctx, p, in, env, j, res, cause)
	}
	ctx = context.WithoutCancel(ctx)
	if e := j.SealWith(ctx, reachOf(ctx, p, in)); e != nil && res != nil {
		res.Warnings = append(res.Warnings, "could not record what this changed, for a safe undo: "+e.Error())
	}
	_ = j.Fail(cause)
	return &RollbackError{Cause: cause, Journal: j.ID, Changes: j.Changes(), Kept: why}
}

// recoverable reports whether Apply's recovery can finish the failed transfer: its
// operation record says every session is written (the native phase), or holds the write
// request of the session whose write failed: one session, or the root of a tree (whose
// recovery redoes only the root, so a tree that failed at another session is not).
func recoverable(env Env, p *Plan, cause error) bool {
	if p == nil || p.OperationID == "" || env.StateDir == "" {
		return false
	}
	r, err := operationLoad(env, p.OperationID)
	if err != nil {
		return false
	}
	var root errRootWrite
	tree := p.Graph != nil && len(p.Graph.Nodes) > 1
	return r.Phase == "native" || r.Request != nil && (!tree || errors.As(cause, &root))
}

// errRootWrite marks the failed write of a tree's root session, the one Apply's recovery
// redoes.
type errRootWrite struct{ err error }

func (e errRootWrite) Error() string { return e.err.Error() }
func (e errRootWrite) Unwrap() error { return e.err }

// indentLines puts what an undo reports on lines of their own, indented.
func indentLines(s string) string {
	var b strings.Builder
	for _, l := range strings.Split(strings.TrimSpace(s), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			b.WriteString("\n  " + l)
		}
	}
	return b.String()
}
