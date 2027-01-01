package codex

import (
	"cmp"
	"slices"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// A thread can have several rollout files. Going back to an earlier message (Codex 0.178
// and earlier previews of it) starts a new one, rollout-<time>-<thread>_<rollout>.jsonl,
// whose session_meta still names the thread and whose history_base names the rollout it
// goes on from: the first by the thread's id, a later one by its own. The newest is the
// thread as Codex resumes it; the others are only what it inherits from.

// rolloutIDs are the thread a rollout file belongs to and the rollout's own id (the same
// for a thread's first file), from its name; empty when the name has none.
func rolloutIDs(name string) (thread, own string) {
	n := strings.TrimSuffix(name, ".jsonl")
	if len(n) < 36 || !threadID.MatchString(n[len(n)-36:]) {
		return "", ""
	}
	own = n[len(n)-36:]
	if rest, ok := strings.CutSuffix(n[:len(n)-36], "_"); ok && len(rest) >= 36 && threadID.MatchString(rest[len(rest)-36:]) {
		return rest[len(rest)-36:], own
	}
	return own, own
}

// earlierRollouts maps each path that a newer rollout of its thread replaced to that
// thread's newest, and each newest to the replaced ones, newest first. A thread whose
// files are all plain (a copy of one, say) is left alone: nothing says which is current.
func earlierRollouts(pa agent.Path, files []rollout) (replacedBy map[string]string, earlier map[string][]string) {
	type file struct{ path, name string }
	byThread := map[string][]file{}
	split := map[string]bool{}
	for _, r := range files {
		name := pa.Base(r.path)
		thread, own := rolloutIDs(name)
		if thread == "" {
			continue
		}
		byThread[thread] = append(byThread[thread], file{r.path, name})
		split[thread] = split[thread] || own != thread
	}
	replacedBy, earlier = map[string]string{}, map[string][]string{}
	for thread, fs := range byThread {
		if !split[thread] || len(fs) < 2 {
			continue
		}
		// The names start with the time each file was started.
		slices.SortFunc(fs, func(a, b file) int { return cmp.Compare(b.name, a.name) })
		for _, f := range fs[1:] {
			replacedBy[f.path] = fs[0].path
			earlier[fs[0].path] = append(earlier[fs[0].path], f.path)
		}
	}
	return replacedBy, earlier
}

// rolloutFile is where a rollout is, and its thread.
type rolloutFile struct{ path, thread string }

// rolloutFiles maps rollouts' own ids to their files.
func rolloutFiles(h agent.Host, in agent.Install) map[string]rolloutFile {
	out := map[string]rolloutFile{}
	files, _ := rollouts(h, in)
	for _, r := range files {
		if thread, own := rolloutIDs(h.Path().Base(r.path)); own != "" {
			out[own] = rolloutFile{r.path, thread}
		}
	}
	return out
}

// rolloutPaths maps thread ids to the rollout files Codex resumes them from.
func rolloutPaths(h agent.Host, in agent.Install) map[agent.SessionID]string {
	out := map[agent.SessionID]string{}
	files, _ := rollouts(h, in)
	replaced, _ := earlierRollouts(h.Path(), files)
	for _, r := range files {
		if thread, _ := rolloutIDs(h.Path().Base(r.path)); thread != "" && replaced[r.path] == "" {
			out[agent.SessionID(thread)] = r.path
		}
	}
	return out
}
