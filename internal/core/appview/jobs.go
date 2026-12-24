package appview

import (
	"os"
	"sort"
	"strings"
	"time"
)

// A job is work a hopsesh program without a window is doing (a tool call of the MCP
// server that changes something): the app shows it while it runs and when it ends, so
// that work it did not start is seen in its window. The program writes the job when the
// work starts, keeps it fresh while it runs and writes how it ended; the app only reads.

// Job states.
const (
	JobRunning = "running"
	JobDone    = "done"
	JobFailed  = "failed"
)

// Levels of showing: how much an agent shows of its work.
const (
	LevelOff         = "off"
	LevelResult      = "result"
	LevelCheckpoints = "checkpoints"
	LevelSteps       = "steps"
)

// Levels in order.
var Levels = []string{LevelOff, LevelResult, LevelCheckpoints, LevelSteps}

// Level is a setting's level: checkpoints when it is none of them.
func Level(s string) string {
	if contains(Levels, s) {
		return s
	}
	return LevelCheckpoints
}

// Job is one piece of work.
type Job struct {
	ID string `json:"id"`
	// What is the command, for people: "hopsesh pull mini claude/abc".
	What string `json:"what"`
	// Client is the agent that started it.
	Client  string    `json:"client"`
	State   string    `json:"state"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
	// Detail is why it failed.
	Detail string `json:"detail,omitempty"`
	// Result is where its result is seen (a route), once it ended.
	Result string `json:"result,omitempty"`
}

const (
	jobFresh = 20 * time.Second // a running job's file is touched more often than this
	jobKeep  = 10 * time.Minute // an ended job stays listed this long
	maxJobs  = 50
)

// StartJob records work that begins and returns its id.
func (c Channel) StartJob(what, client string) string {
	j := Job{ID: NewID(), What: Plain(what, 300), Client: Plain(client, 40), State: JobRunning, Started: time.Now()}
	if os.MkdirAll(c.path("jobs"), 0o700) != nil || writeJSON(c.path("jobs", j.ID+".json"), j) != nil {
		return ""
	}
	return j.ID
}

// TouchJob says a job still runs.
func (c Channel) TouchJob(id string) {
	now := time.Now()
	_ = os.Chtimes(c.path("jobs", id+".json"), now, now)
}

// EndJob records how a job ended and where its result is seen.
func (c Channel) EndJob(id string, failed bool, detail, result string) {
	var j Job
	p := c.path("jobs", id+".json")
	if !idRE.MatchString(id) || readJSON(p, &j) != nil {
		return
	}
	j.State, j.Ended, j.Detail, j.Result = JobDone, time.Now(), Plain(detail, 300), result
	if failed {
		j.State = JobFailed
	}
	_ = writeJSON(p, j)
}

// Jobs are the jobs that run and the ones that ended lately, newest first. A running job
// whose program went away, and an old ended one, are removed.
func (c Channel) Jobs() []Job {
	entries, err := os.ReadDir(c.path("jobs"))
	if err != nil {
		return nil
	}
	var out []Job
	for _, e := range entries {
		p := c.path("jobs", e.Name())
		id, ok := strings.CutSuffix(e.Name(), ".json")
		fi, ierr := e.Info()
		var j Job
		if !ok || ierr != nil || !idRE.MatchString(id) || readJSON(p, &j) != nil || j.ID != id ||
			(j.State == JobRunning && time.Since(fi.ModTime()) > jobFresh) ||
			(j.State != JobRunning && time.Since(j.Ended) > jobKeep) {
			if ierr == nil && time.Since(fi.ModTime()) > jobFresh {
				_ = os.Remove(p)
			}
			continue
		}
		if j.State != JobRunning && j.State != JobFailed {
			j.State = JobDone
		}
		j.What, j.Client, j.Detail = Plain(j.What, 300), Plain(j.Client, 40), Plain(j.Detail, 300)
		if _, err := Parse(j.Result); err != nil {
			j.Result = ""
		}
		out = append(out, j)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Started.After(out[b].Started) })
	if len(out) > maxJobs {
		out = out[:maxJobs]
	}
	return out
}
