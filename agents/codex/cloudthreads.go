package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// Codex cloud from Codex 0.175 on. 0.175.0 removed `codex cloud` (exec, list, status, diff,
// apply) and the top-level `codex apply` (openai/codex#65173); its release notes say "Use
// `codex exec --cloud` for non-interactive Cloud runs" (#65586). What is left, read from
// 0.179.0's help and openai/codex's source (codex-rs/exec/src/remote.rs, cli.rs,
// app-server-client/src/cloud_backend) on 2026-12-20:
//
//   - `codex exec --cloud [--env <ENV_ID>] --json <prompt>` starts a Cloud thread and prints
//     JSONL events ({"type":"thread.started","thread_id":"<uuid>"}, then turn.started, …,
//     turn.completed). Without --env the thread runs in a project made from the folder's
//     GitHub origin. There is no --branch, --attempts or CODEX_STARTING_DIFF: the cloud picks
//     the checkout, so hopsesh names the branch in the prompt. exec waits for the turn to
//     end; hopsesh stops waiting once the turn is admitted (turn.started), which leaves the
//     thread running in the cloud (the Cloud client's streams detach without stopping it).
//   - `codex exec --cloud resume <uuid> <prompt>` sends another turn to a thread (not used:
//     it changes the thread). Exec fork and review are refused with --cloud.
//   - `codex --cloud`, `codex resume --cloud <uuid>` and `codex agents --cloud` open Cloud
//     threads in the terminal UI, which is where they are listed and forked.
//
// No command lists Cloud threads, reports one's status or prints its diff, so from 0.175 on
// hopsesh can start a Codex cloud thread but can neither list it nor bring it back.

// cloudCLIRemoved is the first Codex without `codex cloud` and `codex apply`.
const cloudCLIRemoved = "0.175.0"

// threadsCLI reports whether this Codex is one without `codex cloud` (0.175.0 or newer). An
// unknown version takes the old commands; their "unrecognized subcommand" is read as removal.
func threadsCLI(in agent.Install) bool {
	return agent.VersionAtLeast(versionOf(in.Version), cloudCLIRemoved)
}

var versionNumber = regexp.MustCompile(`\d+\.\d+\.\d+(-[0-9A-Za-z.-]+)?`)

// versionOf is the version number in what Codex says of itself ("codex-cli 0.179.0").
func versionOf(s string) string { return versionNumber.FindString(s) }

// threadID is a Cloud thread's id: a UUID.
var threadID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// threadsHome is where Codex cloud threads are opened on the web. The CLI prints no thread
// link, and the form of one is not documented, so a thread's page is Codex's own.
const threadsHome = "https://" + taskHost + "/codex"

// Removal notes: what was removed, then what to do instead.
const (
	removedList  = "Codex 0.175 removed `codex cloud list`, so hopsesh can't list Codex cloud threads or tasks; open them with `codex agents --cloud`, in the Codex app or on chatgpt.com/codex"
	removedFetch = "Codex 0.175 removed `codex cloud status`, `codex cloud diff` and `codex apply`, so hopsesh can't bring a Codex cloud thread or task back. Open it with `codex resume --cloud <thread id>`, in the Codex app or on chatgpt.com/codex, have it push its changes to a branch, and pull that branch"
)

// errRemoved is a removed command's refusal.
func errRemoved(note string) error { return fmt.Errorf("%w: %s", agent.ErrUnsupported, note) }

// unrecognized reports whether codex refused a subcommand it no longer has.
func unrecognized(msg string) bool {
	return strings.Contains(strings.ToLower(msg), "unrecognized subcommand")
}

// sendThread starts a Codex cloud thread with `codex exec --cloud --env <env> --json`, the
// briefing (and the branch to check out) as its prompt.
func (m *Module) sendThread(ctx context.Context, h agent.Host, r agent.SendRequest) (agent.Sent, error) {
	switch {
	case r.Code == agent.ViaStartingDiff:
		return agent.Sent{}, fmt.Errorf("%w: Codex 0.175 and newer take no starting diff (`codex exec --cloud` has no CODEX_STARTING_DIFF); hand it off over a branch", agent.ErrUnsupported)
	case r.Code != "" && r.Code != agent.ViaBranch:
		return agent.Sent{}, fmt.Errorf("%w: Codex cloud takes the code on a branch, not as %s", agent.ErrUnsupported, r.Code)
	case r.Attempts > 1:
		return agent.Sent{}, fmt.Errorf("%w: Codex 0.175 and newer run one attempt (`codex exec --cloud` has no --attempts), not %d", agent.ErrUnsupported, r.Attempts)
	}
	prompt := r.Brief + "\n\n" + branchNote(r)
	args := []string{"codex", "exec", "--cloud", "--env", r.Env, "--json", prompt}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	var ev threadEvents
	o := agent.RunOptions{Dir: r.Dir, Timeout: 5 * time.Minute, Unset: cloud().Unset,
		// exec waits for the whole turn; once the turn is admitted the thread runs on
		// without it.
		StdinReply: func(line []byte) ([]byte, bool) {
			if ev.read(line) {
				stop()
				return nil, true
			}
			return nil, false
		}}
	res, err := h.Exec().Run(runCtx, args, o)
	for _, l := range bytes.Split(res.Stdout, []byte("\n")) {
		ev.read(l) // the host did not stream its lines
	}
	switch {
	case ev.thread != "" && ev.admitted && ev.failed == "":
	case err != nil:
		return agent.Sent{}, err
	case ev.failed != "":
		return agent.Sent{}, refused(ev.failed)
	case res.Code != 0:
		if unrecognized(output(res)) {
			return agent.Sent{}, fmt.Errorf("%w: this codex has no `codex exec --cloud`; update Codex", agent.ErrUnsupported)
		}
		return agent.Sent{}, refused(output(res))
	default:
		return agent.Sent{}, &agent.FormatError{Path: "codex exec --cloud --json", Err: fmt.Errorf("no thread.started and turn.started events in its output: %q", firstLine(stripANSI(string(res.Stdout))))}
	}
	return agent.Sent{Session: agent.CloudSession{Key: agent.SessionKey{Agent: id, Session: agent.SessionID(ev.thread)}, Cloud: cloudName, URL: threadsHome,
		Title: r.Title, Repo: r.Repo, Branch: r.Branch, Base: r.Base, State: agent.CloudRunning, Updated: time.Now().UTC(), Attempts: 1, Env: r.Env}}, nil
}

// branchNote tells the cloud agent where the code is: `codex exec --cloud` cannot pick the
// branch the thread starts from.
func branchNote(r agent.SendRequest) string {
	repo := nonEmpty(r.Repo, "this repository")
	return fmt.Sprintf("The code to continue from is on the branch `%s` of %s. Before anything else, run `git fetch origin %s && git checkout %s`.", r.Branch, repo, r.Branch, r.Branch)
}

// threadEvents is what hopsesh reads of `codex exec --json`: the thread's id, whether its
// turn was admitted, and why it failed.
type threadEvents struct {
	thread   string
	admitted bool
	failed   string
}

// read takes one JSONL line and reports whether the turn has just been admitted.
func (e *threadEvents) read(line []byte) bool {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return false
	}
	var ev struct {
		Type     string          `json:"type"`
		ThreadID string          `json:"thread_id"`
		Message  string          `json:"message"`
		Error    json.RawMessage `json:"error"`
	}
	if json.Unmarshal(line, &ev) != nil {
		return false
	}
	switch ev.Type {
	case "thread.started":
		if threadID.MatchString(ev.ThreadID) {
			e.thread = ev.ThreadID
		}
	case "turn.started", "turn.completed":
		was := e.admitted
		e.admitted = e.thread != ""
		return !was && e.admitted
	case "turn.failed", "error":
		msg := ev.Message
		if msg == "" {
			var inner struct {
				Message string `json:"message"`
			}
			if json.Unmarshal(ev.Error, &inner) == nil {
				msg = inner.Message
			}
		}
		if msg == "" {
			msg = string(line)
		}
		if e.failed == "" {
			e.failed = msg
		}
	}
	return false
}

// listThreads lists what it can without a list command: the threads and tasks hopsesh
// recorded, in an unknown state. The listing is partial; the vendor's picker has the rest.
func (m *Module) listThreads(q agent.CloudQuery) agent.CloudListing {
	l := agent.CloudListing{Partial: true}
	if q.Env != "" {
		return l
	}
	seen := map[agent.SessionID]bool{}
	for _, k := range q.Known {
		if seen[k] {
			continue
		}
		seen[k] = true
		if !taskID.MatchString(string(k)) && !threadID.MatchString(string(k)) {
			l.Errors = append(l.Errors, agent.SessionError{Path: "known/" + string(k), Err: errors.New("not a Codex cloud thread or task id")})
			continue
		}
		l.Sessions = append(l.Sessions, agent.CloudSession{Key: agent.SessionKey{Agent: id, Session: k}, Cloud: cloudName,
			URL: m.CloudURL(cloudName, k), State: agent.CloudUnknown})
	}
	return l
}

// testThreads checks, read-only, that `codex exec --help` still has --cloud and --env, and
// says what Codex 0.175 removed. It starts no thread.
func (m *Module) testThreads(ctx context.Context, h agent.Host, t agent.CloudTest) (agent.CloudTest, error) {
	r, err := cloudRun(ctx, h, agent.RunOptions{Timeout: 20 * time.Second}, "exec", "--help")
	if err != nil {
		return t, err
	}
	help := string(r.Stdout) + string(r.Stderr)
	var missing []string
	for _, f := range []string{"--cloud", "--env", "--json"} {
		if !regexp.MustCompile(`(?m)^\s+(-\w, )?` + f + `\b`).MatchString(help) {
			missing = append(missing, f)
		}
	}
	if len(missing) > 0 {
		t.Checks = append(t.Checks, agent.CloudCheck{Text: "`codex exec --help` no longer lists " + strings.Join(missing, ", ") + ", so hopsesh can't start a Codex cloud thread"})
	} else {
		t.Checks = append(t.Checks, agent.CloudCheck{OK: true, Text: "codex exec --cloud --env --json found"})
	}
	t.Checks = append(t.Checks, agent.CloudCheck{Text: "Codex 0.175 removed `codex cloud list`, `status`, `diff` and `apply`: hopsesh can start a Codex cloud thread, but can't list it or bring it back; open it with `codex agents --cloud`, in the Codex app or on chatgpt.com/codex"})
	return t, nil
}
