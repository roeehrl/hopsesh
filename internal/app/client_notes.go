package app

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/roeehrl/hopsesh/internal/core/clientapi"
)

// The planner writes its warnings and blockers for the command line, naming its flags. A
// client gets each as a note: the same facts without the flags, what the user can do, and
// the actions that do it (plan again with a param set, or set hopsesh up on a machine).

type noteRule struct {
	re *regexp.Regexp
	// note makes the note from the submatches (m[0] the whole text).
	note func(m []string) (text, fix string, actions []clientapi.PlanAction)
}

func replan(label string, params map[string]any, ask ...string) clientapi.PlanAction {
	return clientapi.PlanAction{Kind: clientapi.ActionPlan, Label: label, Params: params, Ask: ask}
}

var chooseDir = replan("Choose a folder", nil, "dir")

var noteRules = []noteRule{
	{regexp.MustCompile(`^(this session is already here, in this folder); to move it to another folder on this machine use --to <dir>$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "choose another folder on this machine", []clientapi.PlanAction{replan("Choose another folder", nil, "dir")}
		}},
	{regexp.MustCompile(`^(.*); try again, or choose a folder here with --to$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "try again, or choose a folder for it here", []clientapi.PlanAction{replan("Try again", nil), chooseDir}
		}},
	{regexp.MustCompile(`^(.*); choose a folder here with --to$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "choose a folder for it here", []clientapi.PlanAction{chooseDir}
		}},
	{regexp.MustCompile(`^(.*) is not cloned on this machine; clone it into (.*) \(pass --clone, or clone it yourself and pass --to\)$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1] + " is not cloned on this machine", "let hopsesh clone it into " + m[2] + ", or choose a folder where it is cloned",
				[]clientapi.PlanAction{replan("Clone it", map[string]any{"clone": true}), chooseDir}
		}},
	{regexp.MustCompile(`^(.*) (is|are) not cloned on this machine; clone (it|them) into (.*) \(pass --clone, or clone (it|them) yourself\)$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1] + " " + m[2] + " not cloned on this machine", "let hopsesh clone " + m[3] + " into " + m[4],
				[]clientapi.PlanAction{replan("Clone "+m[3], map[string]any{"clone": true})}
		}},
	{regexp.MustCompile(`^(.*); quit it first, or let hopsesh quit it \(--stop-local\)$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "quit it, or let hopsesh quit it", []clientapi.PlanAction{replan("Quit it", map[string]any{"stopOpen": true})}
		}},
	{regexp.MustCompile(`^(.*); choose --replace \(the copy here is kept for undo\) or --keep-both \(bring this one in as a separate session\)$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "replace the copy here (it is kept for undo), or keep both, bringing this one in as a separate session",
				[]clientapi.PlanAction{replan("Replace it", map[string]any{"conflict": "replace"}), replan("Keep both", map[string]any{"conflict": "keep-both"})}
		}},
	{regexp.MustCompile(`^(.*); use --keep-both to preserve a separate branch$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "keep both, as separate branches", []clientapi.PlanAction{replan("Keep both", map[string]any{"conflict": "keep-both"})}
		}},
	{regexp.MustCompile(`^(this conversation's history no longer matches .*); choose --keep-both to take it as a separate conversation$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "take it as a separate conversation from where it is now; the copies made before stay as they are",
				[]clientapi.PlanAction{replan("Continue separately", map[string]any{"conflict": "keep-both"})}
		}},
	{regexp.MustCompile(`^(.*); choose --keep-both$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "keep both", []clientapi.PlanAction{replan("Keep both", map[string]any{"conflict": "keep-both"})}
		}},
	{regexp.MustCompile(`^(.*); use --worktree create to work on (.*) in a separate worktree$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "work on " + m[2] + " in a separate worktree", []clientapi.PlanAction{replan("Use a worktree", map[string]any{"worktree": "create"})}
		}},
	{regexp.MustCompile(`^(.*); --carry-rules adds them to the briefing$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "add them to the briefing", []clientapi.PlanAction{replan("Add them", map[string]any{"carryRules": true})}
		}},
	{regexp.MustCompile(`^(the original on (.+) won't be protected: .*); set up hopsesh on .+ first to protect it$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "set up hopsesh on " + m[2] + " first",
				[]clientapi.PlanAction{{Kind: clientapi.ActionSetup, Label: "Set up hopsesh on " + m[2], Machine: m[2]}}
		}},
	{regexp.MustCompile(`^(sub-session .+ is open on .+); close it, pass --skip-live, or pass --fork$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "close it, skip open sub-sessions, or keep the original usable",
				[]clientapi.PlanAction{
					replan("Skip open sub-sessions", map[string]any{"skipLive": true}),
					replan("Keep original usable", map[string]any{"fork": true}),
				}
		}},
	{regexp.MustCompile(`^(skipping live sub-session .+?) per --skip-live$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "", nil
		}},
	{regexp.MustCompile(`^(sub-session .+ ran in .+, which (?:no longer exists|is not on .+)); restore that folder, pass --include-missing-cwd to bring it into (.+), or leave it out with --children$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "restore that folder, or bring it into " + m[2],
				[]clientapi.PlanAction{replan("Bring it into the session's folder", map[string]any{"includeMissingCwd": true})}
		}},
	{regexp.MustCompile(`^(skipping finished subagent .+: its working directory .+ (?:no longer exists|is not on .+)); pass --include-missing-cwd to bring it into (.+)$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "bring it into " + m[2] + " instead",
				[]clientapi.PlanAction{replan("Bring them into the session's folder", map[string]any{"includeMissingCwd": true})}
		}},
	{regexp.MustCompile(`^(sub-session .+ ran in .+, which (?:no longer exists|is not on .+); mapped onto .+) per --include-missing-cwd$`),
		func(m []string) (string, string, []clientapi.PlanAction) {
			return m[1], "", nil
		}},
}

// planNote is a plan's warning or blocker as a client gets it.
func planNote(level, text string) clientapi.PlanNote {
	for _, r := range noteRules {
		if m := r.re.FindStringSubmatch(text); m != nil {
			t, fix, actions := r.note(m)
			return clientapi.PlanNote{Level: level, Text: sentence(t), Fix: sentence(fix), Actions: actions}
		}
	}
	return clientapi.PlanNote{Level: level, Text: sentence(text)}
}

// sentence makes the planner's clause a sentence a client can show alone: a capital first
// letter, unless it starts with a name written in lowercase (hopsesh, a path, a repository),
// and a full stop, unless it ends in a path or has its own.
func sentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	first, _, _ := strings.Cut(s, " ")
	if r, n := utf8.DecodeRuneInString(s); unicode.IsLower(r) && first != "hopsesh" && !strings.ContainsAny(first, "/._-~0123456789") {
		s = string(unicode.ToUpper(r)) + s[n:]
	}
	fields := strings.Fields(s)
	if last := fields[len(fields)-1]; !strings.ContainsAny(last, "/\\") && !strings.ContainsAny(s[len(s)-1:], ".!?") {
		s += "."
	}
	return s
}

// planNotes are a plan's blockers, then its warnings, as notes.
func planNotes(blockers, warnings []string) []clientapi.PlanNote {
	var out []clientapi.PlanNote
	for _, b := range blockers {
		out = append(out, planNote(clientapi.NoteBlocker, b))
	}
	for _, w := range warnings {
		out = append(out, planNote(clientapi.NoteWarning, w))
	}
	return out
}

// noteTexts are the notes' texts at one level.
func noteTexts(notes []clientapi.PlanNote, level string) []string {
	var out []string
	for _, n := range notes {
		if n.Level == level {
			out = append(out, n.Text)
		}
	}
	return out
}

// blockedError is apply's refusal of a plan with blockers.
func blockedError(notes []clientapi.PlanNote) *clientapi.Error {
	var texts, fixes []string
	for _, n := range notes {
		if n.Level == clientapi.NoteBlocker {
			texts = append(texts, n.Text)
			if n.Fix != "" {
				fixes = append(fixes, n.Fix)
			}
		}
	}
	e := clientapi.Errorf(clientapi.CodeBlocked, "%s", strings.Join(texts, " "))
	e.Fix = strings.Join(fixes, " ")
	return e
}
