package agent

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
)

// rulesJSON is approval rules as a file an agent's hook reads (OpenCode's plugin and
// Antigravity's hook read the same shape): the hopsesh command as the agent's shell runs
// it, and the command prefixes after it that run without asking and that always ask.
type rulesJSON struct {
	Format int        `json:"format"`
	Bin    string     `json:"bin"`
	Allow  [][]string `json:"allow"`
	Ask    [][]string `json:"ask"`
}

// RulesFile renders r as a rules file (RuleFile.Render of an agent whose hook applies the
// rules itself), indented, with a final newline.
func RulesFile(r Rules) []byte {
	nonNil := func(p [][]string) [][]string {
		if p == nil {
			return [][]string{}
		}
		return p
	}
	b, _ := json.MarshalIndent(rulesJSON{Format: 1, Bin: r.Bin, Allow: nonNil(r.Allow), Ask: nonNil(r.Ask)}, "", "  ")
	return append(b, '\n')
}

// ParseRulesFile reads a rules file RulesFile wrote.
func ParseRulesFile(b []byte) (Rules, error) {
	var f rulesJSON
	if err := json.Unmarshal(b, &f); err != nil {
		return Rules{}, err
	}
	if f.Format != 1 || f.Bin == "" {
		return Rules{}, errors.New("not a hopsesh rules file")
	}
	return Rules{Bin: f.Bin, Allow: f.Allow, Ask: f.Ask}, nil
}

// Rule decisions for a command (Rules.Decide).
const (
	RuleAllow = "allow"
	RuleAsk   = "ask"
)

// shellSyntax is what makes a command line more than one command with its arguments.
var shellSyntax = regexp.MustCompile("[<>|&;`\\n\\r]|\\$\\(")

// shellSeparators split a command line into the commands it runs.
var shellSeparators = regexp.MustCompile("&&|\\|\\||[|&;`\\n\\r]|\\$\\(")

// Decide is what the rules say about a shell command line: RuleAsk when a command in it is
// one that always asks, RuleAllow when it is a single command that runs without asking
// (nothing but hopsesh with its arguments: no redirection, pipe, list or substitution),
// else "" (the agent's own rules stand).
func (r Rules) Decide(command string) string {
	if r.Bin == "" {
		return ""
	}
	for _, part := range shellSeparators.Split(command, -1) {
		if r.prefixed(r.Ask, strings.Fields(part)) {
			return RuleAsk
		}
	}
	if !shellSyntax.MatchString(command) && r.prefixed(r.Allow, strings.Fields(command)) {
		return RuleAllow
	}
	return ""
}

// prefixed reports whether words are the hopsesh command followed by one of prefixes.
func (r Rules) prefixed(prefixes [][]string, words []string) bool {
	if len(words) == 0 || words[0] != r.Bin {
		return false
	}
	for _, p := range prefixes {
		if len(p) > 0 && len(p) < len(words) && slices.Equal(words[1:1+len(p)], p) {
			return true
		}
	}
	return false
}
