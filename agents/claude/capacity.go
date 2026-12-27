package claude

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
	"github.com/roeehrl/hopsesh/sdk/ir"
)

// ContextCapacity follows only the resumed branch. Native usage measures the last
// completed prompt; later records use a conservative byte upper estimate. A
// compaction summary resets that baseline. Unknown models keep the small fallback.
func (m *Module) ContextCapacity(ctx context.Context, h agent.Host, in agent.Install, s *agent.Summary) (ir.Capacity, error) {
	c := ir.Capacity{Window: ir.FallbackWindow, Source: "conservative fallback; effective Claude model window unverified"}
	var cfg struct {
		Model   string            `json:"model"`
		Compact int               `json:"autoCompactWindow"`
		Env     map[string]string `json:"env"`
		Models  map[string]struct {
			Compact int `json:"autoCompactWindow"`
		} `json:"modelSettings"`
	}
	// Every consulted settings scope counts, so a plan cannot survive a changed project
	// limit. Reads use the receiving machine, including over SSH.
	paths := []string{h.Path().Join(in.Root(home), "settings.json")}
	if s != nil && s.CWD != "" {
		paths = append(paths, h.Path().Join(s.CWD, ".claude", "settings.json"), h.Path().Join(s.CWD, ".claude", "settings.local.json"))
	}
	cfg.Env = map[string]string{}
	for _, path := range paths {
		raw, e := h.FS().ReadFile(path, 1<<20)
		if errors.Is(e, fs.ErrNotExist) {
			continue
		}
		if e != nil {
			return c, e
		}
		part := cfg
		part.Env = nil
		part.Models = nil
		if e = json.Unmarshal(raw, &part); e != nil {
			return c, e
		}
		cfg.Model, cfg.Compact = part.Model, part.Compact
		for k, v := range part.Env {
			cfg.Env[k] = v
		}
		if part.Models != nil {
			cfg.Models = part.Models
		}
	}
	env := func(key string) string {
		if v, ok := cfg.Env[key]; ok {
			return v
		}
		return h.Facts().Env[key]
	}
	// Only what the window can come from: the rest of these files changes while Claude Code
	// is used (a permission allowed, a hook installed), and must not make a plan stale.
	config, _ := json.Marshal([]any{cfg.Model, cfg.Compact, cfg.Models, env("ANTHROPIC_MODEL"), env("CLAUDE_CODE_DISABLE_1M_CONTEXT"), env("CLAUDE_CODE_AUTO_COMPACT_WINDOW")})
	c.ConfigHash = fmt.Sprintf("%x", sha256.Sum256(config))
	c.Model = cfg.Model
	if v := env("ANTHROPIC_MODEL"); v != "" {
		c.Model = v
	}
	if s != nil {
		f, err := h.FS().Open(s.Path)
		if err != nil {
			return c, err
		}
		defer f.Close()
		recs, _, err := readRecords(&ir.BoundedReader{Context: ctx, Reader: f})
		if err != nil {
			return c, err
		}
		nativeModel := ""
		branch, err := activeBranchMode(recs, strings.Contains(toSlash(s.Path), "/subagents/"))
		if err != nil {
			return c, err
		}
		for _, i := range branch {
			r := recs[i]
			if r.IsCompactSummary {
				c.Existing = 0
			}
			if r.Message == nil {
				continue
			}
			msg := r.Message
			if msg.Model != "" && msg.Model != "<synthetic>" {
				nativeModel = msg.Model
			}
			u := msg.Usage
			if r.Type == "assistant" && u != nil && u.Input >= 0 && u.CacheRead >= 0 && u.CacheCreate >= 0 && u.Output >= 0 && u.Input+u.CacheRead+u.CacheCreate > 0 {
				// Streaming blocks can repeat the same usage. Replacement, not addition,
				// prevents both cached input and repeated assistant blocks being counted twice.
				c.Existing = u.Input + u.CacheRead + u.CacheCreate + u.Output
				c.Source = "native Claude request usage plus subsequent record byte upper estimates"
			} else {
				c.Existing += len(msg.Content) + 32
			}
		}
		if c.Model == "" {
			c.Model = nativeModel
		}
	}
	if c.Model == "" {
		// A new session uses the account's default model, which no settings file names.
		// The newest transcripts here show which model that default currently is.
		if model := recentModel(h, in); model != "" {
			c.Model = model
			c.Source = "model inferred from this account's most recent Claude Code sessions"
		}
	}
	// Only exact model IDs with a documented default 1M window qualify. An alias,
	// old opt-in [1m] variant, or custom gateway never grants a larger cap.
	switch c.Model {
	case "claude-opus-4-7", "claude-opus-4-8", "claude-opus-5", "claude-opus-5-5", "claude-sonnet-5", "claude-sonnet-5-5", "claude-haiku-5-5", "claude-fable-5", "claude-fable-5-1", "claude-fable-5-2", "claude-mythos-5-1", "claude-mythos-5-2":
		c.Window = 1_000_000
		c.Source += "; documented default 1M model window"
	}
	if v := env("CLAUDE_CODE_DISABLE_1M_CONTEXT"); v == "1" || v == "true" {
		c.Window = min(c.Window, 200_000)
	}
	compact := cfg.Compact
	if model, ok := cfg.Models[c.Model]; ok && model.Compact > 0 {
		compact = model.Compact
	}
	if v := env("CLAUDE_CODE_AUTO_COMPACT_WINDOW"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			c.Unknown = true
		} else {
			compact = n
		}
	}
	if compact > 0 {
		c.Window = min(c.Window, compact)
	}
	return c, nil
}

// How many transcripts are read for the model an account uses: Claude Code's own, then
// those hopsesh wrote (which name one once Claude Code has answered in them).
const (
	ownTranscripts     = 20
	writtenTranscripts = 20
)

// recentModel is the model of the newest assistant record in the most recently written
// transcripts, read from their tails only. A transcript hopsesh wrote from another agent
// names none until Claude Code answers in it, so those are read last: a move of many
// sessions must not hide the ones that do.
func recentModel(h agent.Host, in agent.Install) string {
	fsys, pa := h.FS(), h.Path()
	projects := pa.Join(in.Root(home), "projects")
	dirs, err := fsys.ReadDir(projects)
	if err != nil {
		return ""
	}
	type file struct {
		path string
		mod  int64
	}
	var files []file
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		entries, err := fsys.ReadDir(pa.Join(projects, d.Name()))
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
				files = append(files, file{pa.Join(projects, d.Name(), e.Name()), e.ModTime().UnixNano()})
			}
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod > files[j].mod })
	archived := agent.ArchivedSessions(h, in.Root(home))
	var own, written []file
	for _, f := range files {
		if archived[agent.SessionID(strings.TrimSuffix(pa.Base(f.path), ".jsonl"))] {
			written = append(written, f)
		} else {
			own = append(own, f)
		}
	}
	for _, f := range append(own[:min(len(own), ownTranscripts)], written[:min(len(written), writtenTranscripts)]...) {
		if m := tailModel(fsys, f.path); m != "" {
			return m
		}
	}
	return ""
}

func tailModel(fsys agent.FS, p string) string {
	f, err := fsys.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	n := min(fi.Size(), 256<<10)
	buf := make([]byte, n)
	if _, err = f.ReadAt(buf, fi.Size()-n); err != nil && !errors.Is(err, io.EOF) {
		return ""
	}
	lines := strings.Split(string(buf), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var r struct {
			Type    string `json:"type"`
			Message struct {
				Model string `json:"model"`
			} `json:"message"`
		}
		if json.Unmarshal([]byte(lines[i]), &r) == nil && r.Type == "assistant" && r.Message.Model != "" && r.Message.Model != "<synthetic>" {
			return r.Message.Model
		}
	}
	return ""
}
