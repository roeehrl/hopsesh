package move

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/internal/core/audit"
	"github.com/roeehrl/hopsesh/internal/core/host"
	"github.com/roeehrl/hopsesh/internal/core/journal"
	"github.com/roeehrl/hopsesh/internal/core/lineage"
	"github.com/roeehrl/hopsesh/internal/core/repos"
	"github.com/roeehrl/hopsesh/internal/core/rewrite"
	"github.com/roeehrl/hopsesh/internal/core/scan"
	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// ErrBlocked means the plan has blockers.
var ErrBlocked = errors.New("the move cannot go ahead")

// Env is where apply keeps its state and logs.
type Env struct {
	// Failpoint injects interrupted-transfer failures in scenario tests.
	Failpoint      func(string) error
	StateDir       string
	Audit          *audit.Log
	Progress       func(step string)
	ProgressDetail func(ProgressUpdate)
	// Step runs a driver's terminal step (a hand-off's Sent.Run) where the user sees and
	// answers it, and returns the session it started, as the module read it from what the
	// step printed (or as the user pasted its link). nil: this front end has no terminal for
	// it, and the plan said so.
	Step StepRunner
}

// StepRunner runs a terminal step (Env.Step).
type StepRunner func(ctx context.Context, s TermStep) (StepResult, error)

// StepResult is the session a terminal step started.
type StepResult struct {
	Session agent.CloudSession
	// Pasted: the user pasted its link (hopsesh saw none in what the step printed).
	Pasted bool
}

// TermStep is a cloud driver's command that needs the user's terminal (claude --cloud
// "<briefing>"): the user sees it and answers what it asks; hopsesh only watches what it
// prints and its exit code, and the module reads the session from them.
type TermStep struct {
	Agent      agent.ID `json:"agent"` // the module that reads what it printed
	Cloud      string   `json:"cloud"`
	CloudTitle string   `json:"cloudTitle"`
	Title      string   `json:"title"` // the session handed off, for people
	// Run is the command; its Argv[0] is the driver's path here when hopsesh found it.
	Run agent.Command `json:"run"`
	// Folder is the hand-off folder it runs in, which the driver may ask the user to trust.
	Folder string `json:"folder"`
}

// Result is what a move did.
type Result struct {
	Journal    string            `json:"journal"` // id for undo
	Files      int               `json:"files"`
	Bytes      int64             `json:"bytes"`
	Rewrite    rewrite.Stats     `json:"rewrite"`
	Secrets    scan.Summary      `json:"secrets"`
	Cloned     bool              `json:"cloned,omitempty"`
	Worktree   string            `json:"worktree,omitempty"`
	SetAside   []string          `json:"setAside,omitempty"`
	Stopped    bool              `json:"stopped,omitempty"`
	Pushed     string            `json:"pushed,omitempty"`
	PushError  string            `json:"pushError,omitempty"`
	Sync       *repos.SyncResult `json:"sync,omitempty"`
	SyncNote   string            `json:"syncNote,omitempty"`
	PromptFile string            `json:"promptFile,omitempty"`
	Command    string            `json:"command"` // to resume, for this machine's shell
	// Key is the session as it is now at the destination.
	Key agent.SessionKey `json:"key,omitzero"`
	// Run is Command as an argument list (with the start prompt as its last argument when
	// PromptFile is set), for a terminal hopsesh opens on it.
	Run      agent.Command `json:"run"`
	Notice   string        `json:"notice,omitempty"`
	Warnings []string      `json:"warnings,omitempty"`
	// RestartsService: Run is empty because resuming the session now would restart the
	// agent's background service (agent.ErrRestartsService, decision D2): a user interface
	// opens it only after asking.
	RestartsService bool `json:"restartsService,omitempty"`
	// Fetch is what a fetch from a cloud did.
	Fetch *FetchResult `json:"fetch,omitempty"`
	// Handoff is what a hand-off to a cloud did (also when a step failed).
	Handoff *HandoffResult `json:"handoff,omitempty"`
	// Hop is where a hop from one cloud to another stands (Fetch is its first leg's result,
	// Handoff its second's).
	Hop *HopResult `json:"hop,omitempty"`
	// Graph describes all child/fork sessions and shared notes written during a session-tree transfer.
	Graph *GraphResult `json:"graph,omitempty"`
}

// machinesOf reaches the two machines of a move by name, for the journal.
func machinesOf(ctx context.Context, in Input) func(string) (host.FS, error) {
	return func(name string) (host.FS, error) {
		switch name {
		case in.Target.Machine.Name:
			return in.Target.Machine.FS(ctx)
		case in.Source.Machine.Name:
			return in.Source.Machine.FS(ctx)
		}
		return nil, fmt.Errorf("%s is not part of this move", name)
	}
}

// Apply carries out a plan.
func applyPlan(ctx context.Context, p *Plan, in Input, env Env) (*Result, error) {
	if len(p.Blockers) > 0 {
		return nil, fmt.Errorf("%w: %s", ErrBlocked, strings.Join(p.Blockers, "; "))
	}
	switch p.Kind {
	case KindFetch:
		return applyFetch(ctx, p, env)
	case KindHandoff:
		return applyHandoff(ctx, p, env)
	}
	if len(p.AppRestarts) > 0 {
		// The app layer quits the apps, plans again and applies that plan.
		return nil, fmt.Errorf("%w: quit %s first, or apply with --restart-app", ErrBlocked, appNames(p.AppRestarts))
	}
	if err := stopSources(ctx, p, in, env.Progress); err != nil {
		return nil, err
	}
	if p.manifest != nil {
		for _, side := range []Side{in.Source, in.Target} {
			if err := side.Machine.CommitIdentity(ctx); err != nil {
				return nil, err
			}
		}
		if seg, err := readSegment(ctx, in.Source, in.Session); err != nil {
			return nil, err
		} else if seg.Cursor.Head != p.sourceState.Head || seg.Cursor.Offset != p.sourceState.Offset {
			return nil, fmt.Errorf("source changed since planning; refresh the plan")
		}
	}
	step := func(s string) {
		if env.Progress != nil {
			env.Progress(s)
		}
	}
	tgt := in.Target
	if !tgt.Machine.Local {
		return nil, errors.New("a move installs on this machine")
	}
	if p.NoWork {
		return applyNoWork(ctx, p, in, env)
	}
	if p.Kind == KindContinue {
		return applyContinue(ctx, p, in, env)
	}
	j, err := journal.New(env.StateDir, journal.KindMove, fmt.Sprintf("%s from %s", p.Title, p.Source.Location))
	if err != nil {
		return nil, err
	}
	if err := operationJournal(env, p, j); err != nil {
		return nil, err
	}
	j.TransferID = p.OperationID
	if err := j.Save(); err != nil {
		return nil, err
	}
	j.AddKey(p.Placement.Key)
	res := &Result{Journal: j.ID, Key: p.Placement.Key}
	fail := func(err error) (*Result, error) {
		return res, rollbackFailed(ctx, p, in, env, j, res, err)
	}
	tgtHost, err := tgt.Machine.For(ctx, tgt.Module.Spec(), tgt.Install, j)
	if err != nil {
		return fail(err)
	}

	// 0. Round trip: quit the copy open here, push on the source.
	if p.StopHere {
		step("quitting the copy of this session open here")
		for _, c := range in.Copies {
			selected := false
			for _, dst := range p.SetAside {
				if dst.Key == c.Summary.Key && dst.Path == c.Summary.Path {
					selected = true
					break
				}
			}
			if selected && c.Live.State == agent.Live {
				if err := tgt.Module.(agent.Stopper).Stop(ctx, tgtHost, tgt.Install, c.Summary, 15*time.Second); err != nil {
					return nil, err
				}
			}
		}
		res.Stopped = true
		env.Audit.Write(audit.Entry{Action: "session.stop", Session: p.Key.String()})
	}
	if p.Push && in.Push != nil {
		step("pushing " + p.Repo.SourceBranch + " on " + p.Source.Location)
		msg, err := in.Push(ctx, p.Source.CWD)
		if err != nil {
			res.PushError = err.Error()
		} else {
			res.Pushed = nonEmpty(msg, "pushed")
		}
		env.Audit.Write(audit.Entry{Action: "git.push", Host: p.Source.Location, Session: p.Key.String(), Detail: map[string]any{"ok": err == nil}})
	}

	// 1. Repository and code.
	if err := applyRepo(ctx, p, in, env, j, res, step); err != nil {
		return fail(err)
	}

	if p.SyncTo != nil {
		if err := recordSync(ctx, p, in, j, res); err != nil {
			return fail(err)
		}
	} else {
		mainDst, srcHead, tgtHead, err := install(ctx, p, in, env, j, res, step)
		if err != nil {
			return fail(err)
		}
		env.Audit.Write(audit.Entry{Action: "move.install", Host: p.Source.Location, Session: p.Placement.Key.String(),
			Detail: map[string]any{"target": mainDst, "files": res.Files, "bytes": res.Bytes, "journal": j.ID, "secrets": res.Secrets.Total}})

		if err := operationNative(env, p, mainDst, tgtHead, res); err != nil {
			return fail(err)
		}
		if env.Failpoint != nil {
			if err := env.Failpoint("native-written"); err != nil {
				return res, err
			}
		}
		// An agent that installs its own sessions imports the placed copy now: lineage is
		// recorded only for a session that is there.
		if err := vendorInstall(ctx, tgt, tgtHost, j, p.Placement); err != nil {
			if e := j.SealWith(ctx, reachOf(ctx, p, in)); e != nil {
				res.Warnings = append(res.Warnings, "could not record what this changed, for a safe undo: "+e.Error())
			}
			return res, err
		}
		if env.Failpoint != nil {
			if err := env.Failpoint("vendor-imported"); err != nil {
				return res, err
			}
		}
		// 5. Lineage beside both copies.
		emitProgress(ctx, env, ProgressUpdate{Label: "recording lineage receipts", Phase: "lineage", Percent: 82})
		if err := recordLineage(ctx, p, in, j, mainDst, srcHead, tgtHead, res); err != nil {
			return fail(err)
		}
		if pi, ok := tgt.Module.(agent.PostInstaller); ok && !agent.InstallsViaVendor(tgt.Module) {
			if err := pi.AfterInstall(ctx, tgtHost, tgt.Install, p.Placement.Key, p.Placement); err != nil {
				res.Warnings = append(res.Warnings, "after installing: "+err.Error())
			}
		}
	}
	if err := applyNativeForks(ctx, p, in, env, j, tgtHost, res, step); err != nil {
		return fail(err)
	}

	// 6. Save the start prompt.
	promptFile := filepath.Join(env.StateDir, "prompts", string(p.Placement.Key.Agent)+"-"+string(p.Placement.Key.Session)+".md")
	if p.StartPrompt != "" && os.MkdirAll(filepath.Dir(promptFile), 0o700) == nil && os.WriteFile(promptFile, []byte(p.StartPrompt), 0o600) == nil {
		res.PromptFile = promptFile
	}
	// The session is there now: a module whose command depends on the machine as it is
	// (OpenCode's program must be of its running service's version) says it now.
	finishResume(ctx, p, tgt, tgtHost, res)
	if err := j.SealWith(ctx, reachOf(ctx, p, in)); err != nil {
		res.Warnings = append(res.Warnings, "could not record what this changed, for a safe undo: "+err.Error())
	}
	emitProgress(ctx, env, ProgressUpdate{Label: "done", Phase: "done", Percent: 100})
	step("done")
	return res, nil
}

// applyWorkspace makes the workspace folder and clones the repositories the plan clones
// into it, journaled so undo removes them while they hold nothing new.
func applyWorkspace(ctx context.Context, p *Plan, env Env, j *journal.Journal, res *Result, machine string, step func(string)) error {
	for _, m := range p.Repo.Members {
		if m.Action != RepoClone {
			continue
		}
		step("cloning " + m.Remote + " into " + m.LocalPath)
		if err := j.Clone(machine, m.LocalPath); err != nil {
			return err
		}
		if err := repos.Clone(ctx, m.Remote, m.LocalPath); err != nil {
			return fmt.Errorf("clone of %s failed: %w", m.Name(), err)
		}
		res.Cloned = true
		env.Audit.Write(audit.Entry{Action: "git.clone", Session: p.Key.String(), Detail: map[string]any{"remote": m.Remote, "dest": m.LocalPath}})
	}
	return j.Mkdir(machine, p.Repo.LocalPath)
}

// applyRepo clones the repository and adds the worktree the plan names, journaled in j so
// undo removes them (and a branch made for the worktree) while they hold no work.
func applyRepo(ctx context.Context, p *Plan, in Input, env Env, j *journal.Journal, res *Result, step func(string)) error {
	r := p.Repo
	machine := in.Target.Machine.Name
	if r.Action == RepoWorkspace {
		return applyWorkspace(ctx, p, env, j, res, machine, step)
	}
	if r.Action == RepoClone {
		step("cloning " + r.Remote + " into " + r.LocalPath)
		if err := j.Clone(machine, r.LocalPath); err != nil {
			return err
		}
		if err := repos.Clone(ctx, r.Remote, r.LocalPath); err != nil {
			return fmt.Errorf("clone failed: %w", err)
		}
		res.Cloned = true
		env.Audit.Write(audit.Entry{Action: "git.clone", Session: p.Key.String(), Detail: map[string]any{"remote": r.Remote, "dest": r.LocalPath}})
	}
	// The other machine's repository, for commits and branches that were never pushed.
	var from *repos.FetchSource
	if in.GitFetch != nil && p.Source.Location != p.Target.Location {
		from = in.GitFetch(nonEmpty(r.SourceMain, r.SourceTop))
	}
	if r.Worktree != "" {
		if _, err := os.Stat(r.Worktree); err != nil {
			step("creating worktree " + r.Worktree + " on " + r.SourceBranch)
			ref := "refs/heads/" + r.SourceBranch
			had, err := repos.LocalGit{}.Ref(ctx, r.LocalPath, ref)
			if err != nil {
				return fmt.Errorf("worktree: %w", err)
			}
			if err := j.Worktree(machine, r.LocalPath, r.Worktree); err != nil {
				return err
			}
			if err := repos.AddWorktree(ctx, r.LocalPath, r.SourceBranch, r.Worktree, from); err != nil {
				return fmt.Errorf("worktree: %w", err)
			}
			// The branch the worktree made, so undo deletes it while it is where it started.
			if made, err := (repos.LocalGit{}).Ref(ctx, r.LocalPath, ref); had == "" && err == nil && made != "" {
				if err := j.Ref(machine, r.LocalPath, ref, made, ""); err != nil {
					return err
				}
			}
			res.Worktree = r.Worktree
			env.Audit.Write(audit.Entry{Action: "git.worktree", Session: p.Key.String(), Detail: map[string]any{"path": r.Worktree, "branch": r.SourceBranch}})
		}
	}
	if p.Sync == "" {
		return nil
	}
	step("checking the code against the session's commit")
	dir := p.Target.CWD
	if r.Worktree != "" {
		dir = r.Worktree
	}
	sr, err := repos.Sync(ctx, dir, r.SourceBranch, r.SourceHead, true, from, in.Worktrees)
	if err != nil {
		res.SyncNote = "could not compare the checkout with the session's commit: " + err.Error()
		return nil
	}
	res.Sync = &sr
	res.SyncNote = DescribeSync(sr, r.SourceBranch, p.Source.Location)
	env.Audit.Write(audit.Entry{Action: "git.sync", Session: p.Key.String(), Detail: map[string]any{"state": sr.State, "commit": sr.Commit, "behind": sr.Behind}})
	return nil
}

// DescribeSync turns a sync result into a line for people.
func DescribeSync(r repos.SyncResult, branch, source string) string {
	c := short(r.Commit)
	switch r.State {
	case repos.SyncUpToDate:
		return "the checkout is at the session's commit " + c
	case repos.SyncFastForwarded:
		if r.FromSource {
			return fmt.Sprintf("fast-forwarded the checkout by %d commit(s) to %s, fetched straight from %s (not pushed yet)", r.Behind, c, source)
		}
		return fmt.Sprintf("fast-forwarded the checkout by %d commit(s) to %s", r.Behind, c)
	case repos.SyncAhead:
		return "the checkout already contains the session's commit " + c + " (and more)"
	case repos.SyncMissing:
		if r.FetchError != "" {
			return fmt.Sprintf("commit %s is not here: it is not on origin, and fetching it from %s failed (%s); push it on %s, then run `git pull` here", c, source, r.FetchError, source)
		}
		return fmt.Sprintf("commit %s is not here, even after fetching from origin and from %s: push it on %s, then run `git pull` here", c, source, source)
	case repos.SyncDiverged:
		return fmt.Sprintf("the checkout and %s have diverged from %s; merge or rebase yourself", source, c)
	case repos.SyncDirty:
		return fmt.Sprintf("the checkout is %d commit(s) behind %s but has uncommitted changes; commit or stash, then `git pull --ff-only`", r.Behind, c)
	case repos.SyncOtherBranch:
		return fmt.Sprintf("the checkout is on %s, not %s; switch branches to get commit %s", r.Branch, branch, c)
	case repos.SyncBehind:
		return fmt.Sprintf("the checkout is %d commit(s) behind %s; run `git pull --ff-only`", r.Behind, c)
	}
	return r.State
}

// heads reads the conversation head of the copy as it left the source (the staged raw
// file) and as it arrives (the staged rewritten file), when the module can read. h reads
// files only, so a module that keeps sessions in a database reads the staged files.
func heads(ctx context.Context, p *Plan, in Input, h agent.Host, raw string, staged map[string]string) (src, tgt ir.Cursor) {
	reader, ok := in.Target.Module.(agent.Reader)
	if !ok {
		return
	}
	for _, f := range p.Files.Files {
		if f.From.Role != agent.RoleMain {
			continue
		}
		s := in.Session
		s.Path = filepath.Join(raw, f.From.Root, filepath.FromSlash(f.From.Rel))
		if seg, err := reader.Read(ctx, h, in.Source.Install, s, ir.Cursor{}); err == nil {
			src = seg.Cursor
		}
		t := s
		t.Key, t.Path, t.CWD = p.Placement.Key, staged[agent.StagedKey(f)], p.Target.CWD
		if seg, err := reader.Read(ctx, h, in.Target.Install, t, ir.Cursor{}); err == nil {
			tgt = seg.Cursor
		}
	}
	return
}

// install copies a session's bundle here, rewrites and verifies it, and installs it,
// setting aside the copies it replaces (steps 2 to 4 of a move). It returns the installed
// main file and the heads of the source and of the installed copy.
func install(ctx context.Context, p *Plan, in Input, env Env, j *journal.Journal, res *Result, step func(string)) (string, ir.Cursor, ir.Cursor, error) {
	src, tgt := in.Source, in.Target
	var none ir.Cursor
	// 2. Stage: copy every file here, complete records only.
	stage := filepath.Join(env.StateDir, "staging", j.ID)
	raw, out := filepath.Join(stage, "raw"), filepath.Join(stage, "out")
	defer os.RemoveAll(stage)
	srcFS, err := src.Machine.FS(ctx)
	if err != nil {
		return "", none, none, err
	}
	totalFiles := len(p.Files.Files)
	totalBytes := p.Bytes
	var th progressThrottle
	step(fmt.Sprintf("copying %d file(s), %s", len(p.bundle.Files), Human(p.Bytes)))
	emitProgress(ctx, env, ProgressUpdate{Label: fmt.Sprintf("copying %d file(s), %s", totalFiles, Human(totalBytes)), Phase: "copy", Done: 0, Total: totalFiles, BytesTotal: totalBytes, Percent: 2})
	for i, f := range p.Files.Files {
		from := src.Machine.Path().Join(src.Install.Root(f.From.Root), fromSlash(src.Machine.Path(), f.From.Rel))
		to := filepath.Join(raw, f.From.Root, filepath.FromSlash(f.From.Rel))
		var n int64
		var sum string
		if f.From.Virtual && !src.Machine.IsSnapshot() {
			// The agent keeps it in a database: the module makes its bytes. A peer's
			// snapshot holds them already, made by the sender (packageOf).
			n, sum, err = materialize(ctx, src, in.Session, f.From, to)
		} else {
			n, sum, err = copyStable(srcFS, from, to, f.From.Growable)
		}
		if err != nil {
			return "", none, none, fmt.Errorf("copy %s: %w", from, err)
		}
		res.Files++
		res.Bytes += n
		if th.allow(i+1, totalFiles) {
			pct := 2
			if totalBytes > 0 {
				pct = 2 + int(min(res.Bytes, totalBytes)*33/totalBytes)
			} else if totalFiles > 0 {
				pct = 2 + (i+1)*33/totalFiles
			}
			emitProgress(ctx, env, ProgressUpdate{
				Label:      fmt.Sprintf("copying files (%d / %d · %s / %s)", i+1, totalFiles, Human(res.Bytes), Human(totalBytes)),
				Phase:      "copy",
				Done:       i + 1,
				Total:      totalFiles,
				BytesDone:  res.Bytes,
				BytesTotal: totalBytes,
				Percent:    pct,
			})
		}
		env.Audit.Write(audit.Entry{Action: "copy", Host: p.Source.Location, Session: p.Key.String(), Detail: map[string]any{"src": from, "bytes": n, "sha256": sum}})
	}

	// 3. Scan, then rewrite with the module's policy.
	pol := p.Files.Policy
	if p.Options.OtherAccount {
		san := tgt.Module.(agent.Sanitizer).Sanitize()
		pol.DropElems = append(pol.DropElems, san.DropElems...)
		pol.DropRecords = append(pol.DropRecords, san.DropRecords...)
		pol.RenumberOrdinal = san.RenumberOrdinal
	}
	var redact func([]byte) ([]byte, int)
	if p.Options.Redact {
		redact = scan.Redact
	}
	step("rewriting paths")
	emitProgress(ctx, env, ProgressUpdate{Label: fmt.Sprintf("rewriting paths (0 / %d)", totalFiles), Phase: "rewrite", Done: 0, Total: totalFiles, Percent: 35})
	staged := map[string]string{}
	th = progressThrottle{}
	for i, f := range p.Files.Files {
		in := filepath.Join(raw, f.From.Root, filepath.FromSlash(f.From.Rel))
		dst := filepath.Join(out, f.ToRoot, filepath.FromSlash(f.ToRel))
		staged[agent.StagedKey(f)] = dst
		// A module that rewrites its own files reports the secrets in them (the text it
		// decodes), through the textRewriter.
		if f.From.Rewrite != agent.RewriteNone && f.From.Rewrite != agent.RewriteModule {
			if fh, err := os.Open(in); err == nil {
				s, _ := scan.Reader(fh)
				fh.Close()
				res.Secrets.Merge(s)
			}
		}
		var st rewrite.Stats
		if f.From.Rewrite == agent.RewriteModule {
			err = rewriteByModule(ctx, tgt, f, in, dst, p.Placement, &textRewriter{secrets: &res.Secrets, redact: p.Options.Redact})
		} else {
			st, err = rewriteFile(in, dst, f, p.Placement.Mappings, pol, redact)
		}
		if err != nil {
			return "", none, none, fmt.Errorf("rewrite %s: %w", f.From.Rel, err)
		}
		if f.From.Role == agent.RoleMain {
			res.Rewrite = st
		}
		if th.allow(i+1, totalFiles) && totalFiles > 0 {
			emitProgress(ctx, env, ProgressUpdate{
				Label:   fmt.Sprintf("rewriting and checking files (%d / %d)", i+1, totalFiles),
				Phase:   "rewrite",
				Done:    i + 1,
				Total:   totalFiles,
				Percent: 35 + (i+1)*25/totalFiles,
			})
		}
	}
	emitProgress(ctx, env, ProgressUpdate{Label: "verifying session bundle", Phase: "verify", Percent: 62})
	stagedHost, err := tgt.Machine.For(ctx, tgt.Module.Spec(), agent.Install{}, nil)
	if err != nil {
		return "", none, none, err
	}
	// Staged files are read as files, never through the agent's database.
	stagedHost = host.FilesOnly(stagedHost)
	if err := tgt.Module.Verify(ctx, stagedHost, p.Files, staged, p.Placement); err != nil {
		return "", none, none, fmt.Errorf("verify: %w", err)
	}
	srcHead, tgtHead := heads(ctx, p, in, stagedHost, raw, staged)

	// Freeze and recheck every destination before replacing any native file.
	for path, expect := range p.ExpectedDestination {
		var summary agent.Summary
		for _, c := range in.Copies {
			if c.Summary.Path == path {
				summary = c.Summary
				break
			}
		}
		seg, e := readSegment(ctx, in.Target, summary)
		if e != nil || seg.Cursor != expect {
			return "", none, none, fmt.Errorf("destination changed since planning; refresh the plan")
		}
	}
	for _, path := range p.ExpectedAbsent {
		if _, e := os.Stat(path); !errors.Is(e, os.ErrNotExist) {
			return "", none, none, fmt.Errorf("destination appeared since planning; refresh the plan")
		}
	}
	if len(p.ExpectedAbsent) > 0 && agent.IsVirtual(tgt.Module) {
		// Its anchor can be missing while the agent has the session.
		if there, e := sessionPresent(ctx, tgt, p.Placement.Key); e != nil || there {
			return "", none, none, fmt.Errorf("destination appeared since planning; refresh the plan")
		}
	}
	// 4. Install, keeping what it replaces.
	step("installing")
	tgtHost, err := tgt.Machine.For(ctx, tgt.Module.Spec(), tgt.Install, j)
	if err != nil {
		return "", none, none, err
	}
	if ic, ok := tgt.Module.(agent.InstallChecker); ok && agent.InstallsViaVendor(tgt.Module) {
		// Before anything here changes: the agent here would not import this copy.
		if err := ic.CheckInstall(ctx, tgtHost, tgt.Install, p.Source.Version); err != nil {
			return "", none, none, fmt.Errorf("%s here would not import the session: %w", tgt.Module.Spec().Name, err)
		}
	}
	for _, c := range p.SetAside {
		// A session the agent keeps in a database is backed up and deleted through its
		// program; its anchor and lineage are set aside below like any file.
		if err := setAsideSession(ctx, tgt, tgtHost, j, c.Key); err != nil {
			return "", none, none, err
		}
		b, err := tgt.Module.Bundle(ctx, stagedHost, tgt.Install, c)
		if err != nil {
			continue
		}
		for _, f := range b.Files {
			pth := filepath.Join(tgt.Install.Root(f.Root), filepath.FromSlash(f.Rel))
			if err := j.SetAside(tgt.Machine.Name, pth); err != nil {
				return "", none, none, fmt.Errorf("set aside %s: %w", pth, err)
			}
			res.SetAside = append(res.SetAside, pth)
		}
		_ = j.SetAside(tgt.Machine.Name, lineage.PathFor(c.Path))
	}
	var mainDst string
	th = progressThrottle{}
	emitProgress(ctx, env, ProgressUpdate{Label: fmt.Sprintf("installing files (0 / %d)", totalFiles), Phase: "install", Done: 0, Total: totalFiles, Percent: 70})
	for i, f := range p.Files.Files {
		dst := filepath.Join(tgt.Install.Root(f.ToRoot), filepath.FromSlash(f.ToRel))
		if err := j.Place(tgt.Machine.Name, staged[agent.StagedKey(f)], dst, 0o600); err != nil {
			return "", none, none, err
		}
		if f.From.Role == agent.RoleMain {
			mainDst = dst
			now := time.Now()
			_ = os.Chtimes(dst, now, now) // fresh: agents clean up old sessions by date
		}
		if th.allow(i+1, totalFiles) && totalFiles > 0 {
			emitProgress(ctx, env, ProgressUpdate{
				Label:   fmt.Sprintf("installing files (%d / %d)", i+1, totalFiles),
				Phase:   "install",
				Done:    i + 1,
				Total:   totalFiles,
				Percent: 70 + (i+1)*10/totalFiles,
			})
		}
	}
	return mainDst, srcHead, tgtHead, nil
}

// recordLineage writes the session's lineage beside the new copy and beside the copy
// left behind.
func recordLineage(ctx context.Context, p *Plan, in Input, j *journal.Journal, mainDst string, src, tgt ir.Cursor, res *Result) error {
	m := p.manifest.Clone()
	if m == nil {
		return fmt.Errorf("native transfer requires a verified reader and lineage")
	}
	source, err := readSegment(ctx, in.Source, in.Session)
	if err != nil {
		return err
	}
	// The plan was made for a specific native head. Never attach a stale receipt.
	if source.Cursor.Head != p.sourceState.Head || source.Cursor.Offset != p.sourceState.Offset {
		return fmt.Errorf("source changed since this move was planned")
	}
	if _, err = m.Observe(p.sourceReplica, &source); err != nil {
		return err
	}
	target, err := readSegment(ctx, in.Target, agent.Summary{Key: p.Placement.Key, Path: mainDst, CWD: p.Target.CWD})
	if err != nil {
		return err
	}
	if target.Cursor != tgt {
		return fmt.Errorf("destination changed after native installation; cannot attach a stale receipt")
	}
	var projection []ir.Projection
	if p.Options.OtherAccount {
		if mapper, ok := in.Target.Module.(agent.SanitizedProjection); ok {
			projection, err = mapper.ProjectSanitized(source, target)
		} else {
			projection, err = nativeProjection(source, target)
		}
	} else {
		projection, err = nativeProjection(source, target)
	}
	if err != nil {
		return err
	}
	now := j.Time.UTC()
	to := m.Upsert(lineage.Replica{Endpoint: in.Target.Machine.Facts.Endpoint, Binding: in.Target.Install.BindingID(), Key: p.Placement.Key, Line: p.targetLine, Location: p.Target.Location, AgentVersion: p.Target.Version, Store: placementStore(in.Target.Module, in.Target.Install, p.Placement), Time: now})
	loss := append([]string(nil), p.sourceState.Loss...)
	if p.Options.OtherAccount {
		loss = append(loss, "native reasoning omitted for another account")
	}
	st := m.ReplaceProjection(to, tgt, projection, p.sourceState.Heads, loss)
	if err := m.AppendHop(lineage.Hop{Notify: p.Options.Notify, ID: p.OperationID, Time: now, From: p.sourceReplica, To: to, Source: p.sourceState.ID, Target: st.ID, Kind: lineage.HopMove, Fork: p.sourceLine != p.targetLine}); err != nil {
		return err
	}
	if err = m.Validate(); err != nil {
		return err
	}
	if err = writeNativeReceipt(ctx, j, host.LocalFS(), in.Target, p.Target.Location, mainDst, p.Placement.Key, m.ForBranch(p.targetLine).Encode()); err != nil {
		return fmt.Errorf("recording destination receipt: %w", err)
	}
	if p.Source.Location == p.Target.Location && in.Session.Path == mainDst {
		return nil
	}
	srcFS, err := in.Source.Machine.FS(ctx)
	if err != nil {
		srcFS = nil
	}
	if srcFS != nil && in.Session.Path != "" && !(p.Source.Location == p.Target.Location && in.Session.Path == mainDst) {
		err = j.WriteReceipt(srcFS, p.Source.Location, lineage.PathFor(in.Session.Path), m.ForBranch(p.sourceLine).Encode(), false)
		if err != nil {
			res.Warnings = append(res.Warnings, "destination committed; source receipt acknowledgement pending: "+err.Error())
		}
	}
	if err := recordNativeGraphLineage(ctx, p, in, j, mainDst, m, res); err != nil {
		return fmt.Errorf("recording session tree lineage: %w", err)
	}
	return nil
}

// rewriteFile writes a staged file's rewritten form, then the module's appended records.
func rewriteFile(in, out string, f agent.PlacedFile, maps []agent.Mapping, pol agent.RewritePolicy, redact func([]byte) ([]byte, int)) (rewrite.Stats, error) {
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return rewrite.Stats{}, err
	}
	r, err := os.Open(in)
	if err != nil {
		return rewrite.Stats{}, err
	}
	defer r.Close()
	w, err := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return rewrite.Stats{}, err
	}
	var st rewrite.Stats
	switch f.From.Rewrite {
	case agent.RewriteJSONL:
		st, err = rewrite.JSONL(r, w, rewrite.Options{Mappings: maps, Policy: pol, Redact: redact})
	case agent.RewriteText:
		_, err = rewrite.Text(r, w, maps)
	default:
		_, err = io.Copy(w, r)
	}
	for _, rec := range f.Append {
		if err != nil {
			break
		}
		_, err = w.Write(append(append([]byte(nil), rec...), '\n'))
	}
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	return st, err
}

// rewriteByModule writes a staged RewriteModule file's rewritten form: the module rewrites
// it (agent.FileRewriter), with the core's text and JSON rewriters, on the target.
func rewriteByModule(ctx context.Context, tgt Side, f agent.PlacedFile, in, out string, pl agent.Placement, rw *textRewriter) error {
	fr, ok := tgt.Module.(agent.FileRewriter)
	if !ok {
		return fmt.Errorf("%w: %s cannot rewrite its own files", agent.ErrUnsupported, tgt.Module.Spec().Name)
	}
	data, err := os.ReadFile(in)
	if err != nil {
		return err
	}
	h, err := tgt.Machine.For(ctx, tgt.Module.Spec(), tgt.Install, nil)
	if err != nil {
		return err
	}
	b, err := fr.RewriteFile(ctx, h, tgt.Install, f, data, pl, rw)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return err
	}
	for _, rec := range f.Append {
		b = append(append(b, rec...), '\n')
	}
	return os.WriteFile(out, b, 0o600)
}

// textRewriter is the core's rewriting of paths in text and in JSON, and its secret scan
// and redaction, for modules (agent.TextRewriter). secrets is the move's result's count.
type textRewriter struct {
	secrets *scan.Summary
	redact  bool
}

func (r *textRewriter) Secrets(s string) string {
	if f, err := scan.Reader(strings.NewReader(s)); err == nil && f.Total > 0 {
		r.secrets.Merge(f)
	}
	if !r.redact {
		return s
	}
	b, n := scan.Redact([]byte(s))
	if n == 0 {
		return s
	}
	return string(b)
}

func (*textRewriter) HasSecrets(b []byte) bool { return scan.Has(b) }

func (*textRewriter) Text(s string, maps []agent.Mapping) string {
	var b strings.Builder
	if _, err := rewrite.Text(strings.NewReader(s), &b, maps); err != nil {
		return s
	}
	return b.String()
}

func (*textRewriter) JSON(s string, maps []agent.Mapping) (string, error) {
	var b strings.Builder
	if _, err := rewrite.JSONL(strings.NewReader(s), &b, rewrite.Options{Mappings: maps}); err != nil {
		return "", err
	}
	return b.String(), nil
}

// materialize stages a virtual file: the session as its module makes it from where the
// agent keeps it.
func materialize(ctx context.Context, src Side, s agent.Summary, f agent.BundleFile, dst string) (int64, string, error) {
	mat, ok := src.Module.(agent.Materializer)
	if !ok {
		return 0, "", fmt.Errorf("%w: %s cannot make the session's file", agent.ErrUnsupported, src.Module.Spec().Name)
	}
	h, err := src.Machine.For(ctx, src.Module.Spec(), src.Install, nil)
	if err != nil {
		return 0, "", err
	}
	b, err := mat.Materialize(ctx, h, src.Install, s, f)
	if err != nil {
		return 0, "", err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return 0, "", err
	}
	if err := os.WriteFile(dst, b, 0o600); err != nil {
		return 0, "", err
	}
	sum := sha256.Sum256(b)
	return int64(len(b)), hex.EncodeToString(sum[:]), nil
}

// copyStable copies a file here; a file still being appended to (an open session) is
// copied until two reads agree, else trimmed to its last complete line.
func copyStable(fsys host.FS, src, dst string, growable bool) (int64, string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return 0, "", err
	}
	attempts := 1
	if growable {
		attempts = 3
	}
	var n int64
	var sum string
	for i := 0; i < attempts; i++ {
		before, err := fsys.Stat(src)
		if err != nil {
			return 0, "", err
		}
		if n, sum, err = copyOnce(fsys, src, dst); err != nil {
			return 0, "", err
		}
		after, err := fsys.Stat(src)
		if err != nil {
			return 0, "", err
		}
		if before.Size() == after.Size() && n == after.Size() {
			return n, sum, nil
		}
	}
	return n, sum, trimToLastNewline(dst)
}

func copyOnce(fsys host.FS, src, dst string) (int64, string, error) {
	in, err := fsys.Open(src)
	if err != nil {
		return 0, "", err
	}
	defer in.Close()
	tmp := dst + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, "", err
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), os.Rename(tmp, dst)
}

func trimToLastNewline(p string) error {
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	i := strings.LastIndexByte(string(b), '\n')
	if i < 0 || i == len(b)-1 {
		return nil
	}
	return os.WriteFile(p, b[:i+1], 0o600)
}

// fromSlash turns a bundle's slash path into the machine's form.
func fromSlash(pa agent.Path, rel string) string {
	if pa.Sep() == "/" {
		return rel
	}
	return strings.ReplaceAll(rel, "/", pa.Sep())
}

// Human formats a byte count.
func Human(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(n)/(1<<10))
	}
	return fmt.Sprintf("%d B", n)
}
