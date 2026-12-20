package move

import (
	"context"
	"errors"
	"fmt"

	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/launch"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// A workless visit synchronizes knowledge, never native transcript bytes or counters.
func applyNoWork(ctx context.Context, p *Plan, in Input, env Env) (_ *Result, failure error) {
	j, err := journal.New(env.StateDir, "lineage-sync", "Sync receipts for "+p.Title)
	if err != nil {
		return nil, err
	}
	if err = operationJournal(env, p, j); err != nil {
		return nil, err
	}
	j.AddKey(p.Placement.Key)
	res := &Result{Journal: j.ID}
	defer func() { failure = settleFailed(ctx, p, in, env, j, res, failure) }()
	if err = applyRepo(ctx, p, in, env, j, res, func(string) {}); err != nil {
		return res, err
	}
	if err = operationNative(env, p, p.SyncTo.Path, p.ExpectedDestination[p.SyncTo.Path], res); err != nil {
		return res, err
	}
	if err = recordSync(ctx, p, in, j, res); err != nil {
		return res, err
	}
	if len(p.nativeForks) > 0 {
		if h, herr := in.Target.Machine.For(ctx, in.Target.Module.Spec(), in.Target.Install, j); herr == nil {
			if err := applyNativeForks(ctx, p, in, env, j, h, res, func(string) {}); err != nil {
				return res, err
			}
		} else {
			return res, herr
		}
	}
	res.Command, res.Run = launch.Shell(p.Resume, "", launch.DefaultShell()), p.Resume
	if h, err := in.Target.Machine.For(ctx, in.Target.Module.Spec(), in.Target.Install, nil); err == nil {
		finishResume(ctx, p, in.Target, h, res) // the command checked there, where it can be
	}
	// What it wrote stays: a session it could not stamp only makes undoing it need force.
	if err := j.SealWith(ctx, reachOf(ctx, p, in)); errors.Is(err, journal.ErrUnstamped) {
		res.Warnings = append(res.Warnings, "could not record what this changed, for a safe undo: "+err.Error())
	} else if err != nil {
		return res, err
	}
	return res, nil
}
func recordSync(ctx context.Context, p *Plan, in Input, j *journal.Journal, res *Result) error {
	seg, err := readSegment(ctx, in.Target, *p.SyncTo)
	if err != nil {
		return err
	}
	if expected, ok := p.ExpectedDestination[p.SyncTo.Path]; ok && seg.Cursor != expected {
		return fmt.Errorf("destination changed since planning")
	}
	m := p.manifest.Clone()
	fsys, err := in.Target.Machine.FS(ctx)
	if err != nil {
		return err
	}
	if actual, e := lineage.Read(fsys, p.SyncTo.Path, ir.LimitsFrom(ctx)); e != nil {
		return e
	} else if actual != nil {
		if e = m.Merge(actual); e != nil {
			return e
		}
	}
	if err = m.Validate(); err != nil {
		return err
	}
	if err = writeNativeReceipt(ctx, j, fsys, in.Target, p.Target.Location, p.SyncTo.Path, p.SyncTo.Key, m.ForBranch(p.targetLine).Encode()); err != nil {
		return err
	}
	fsys, err = in.Source.Machine.FS(ctx)
	if err == nil {
		err = j.WriteReceipt(fsys, p.Source.Location, lineage.PathFor(in.Session.Path), m.ForBranch(p.sourceLine).Encode(), false)
	}
	if err != nil {
		res.Warnings = append(res.Warnings, "source receipt acknowledgement pending: "+err.Error())
	}
	syncNoWorkTree(ctx, p, in, j, res)
	return nil
}
