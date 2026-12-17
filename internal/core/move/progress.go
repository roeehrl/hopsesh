package move

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/journal"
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
// unexpectedly (outside simulated crash failpoints), so failed transfers do not leave
// orphan or partial sessions behind on disk.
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
	if len(j.Entries) > 0 {
		if undoErr := j.Undo(ctx, reachOf(ctx, p, in), true); undoErr != nil {
			if e := j.SealWith(ctx, reachOf(ctx, p, in)); e != nil && res != nil {
				res.Warnings = append(res.Warnings, "could not record what this changed, for a safe undo: "+e.Error())
			}
			return fmt.Errorf("%w (automatic cleanup incomplete: %v; run hopsesh undo %s)", cause, undoErr, j.ID)
		}
	}
	if env.StateDir != "" && j.ID != "" {
		_ = os.RemoveAll(filepath.Join(env.StateDir, "journal", j.ID))
	}
	if p != nil && p.OperationID != "" && env.StateDir != "" {
		_ = os.Remove(operationPath(env, p.OperationID))
	}
	if res != nil {
		res.Journal = ""
	}
	return cause
}
