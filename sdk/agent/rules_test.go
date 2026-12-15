package agent

import (
	"strings"
	"testing"
)

// The rules file round-trips, and an agent's hook decides a shell command line the way
// OpenCode's plugin does: ask when any command in it always asks, allow only a single
// hopsesh command with its arguments.
func TestRulesDecide(t *testing.T) {
	r := Rules{Bin: "hopsesh", Allow: [][]string{{"ls"}, {"hosts", "--json"}}, Ask: [][]string{{"pull"}, {"clouds", "cleanup"}}}
	b := RulesFile(r)
	if !strings.HasSuffix(string(b), "}\n") || !strings.Contains(string(b), `"format": 1`) {
		t.Fatalf("rules file: %s", b)
	}
	back, err := ParseRulesFile(b)
	if err != nil || back.Bin != "hopsesh" || len(back.Allow) != 2 || len(back.Ask) != 2 {
		t.Fatalf("parse: %+v %v", back, err)
	}
	for _, bad := range []string{"", "{}", `{"format":2,"bin":"hopsesh"}`, `{"format":1,"bin":""}`, "[]"} {
		if _, err := ParseRulesFile([]byte(bad)); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
	if s := string(RulesFile(Rules{Bin: "hopsesh"})); !strings.Contains(s, `"allow": []`) || !strings.Contains(s, `"ask": []`) {
		t.Errorf("no prefixes: %s", s)
	}
	for command, want := range map[string]string{
		"hopsesh ls":                   RuleAllow,
		"hopsesh ls --json":            RuleAllow,
		"  hopsesh   ls  ":             RuleAllow,
		"hopsesh hosts --json":         RuleAllow,
		"hopsesh hosts":                "",
		"hopsesh lsx":                  "",
		"hopsesh":                      "",
		"hopsesh ls > out":             "",
		"hopsesh ls | sh":              "",
		"hopsesh ls; rm -rf x":         "",
		"hopsesh ls $(rm x)":           "",
		"hopsesh ls `rm x`":            "",
		"hopsesh ls\nrm x":             "",
		"hopsesh ls &":                 "",
		"/opt/hopsesh ls":              "",
		"FOO=1 hopsesh ls":             "",
		"hopsesh pull x --yes":         RuleAsk,
		"hopsesh clouds cleanup --yes": RuleAsk,
		"hopsesh clouds":               "",
		"hopsesh ls && hopsesh pull x": RuleAsk,
		"echo hi | hopsesh pull x":     RuleAsk,
		"cd /w; hopsesh pull x":        RuleAsk,
		"x=$(hopsesh pull x)":          RuleAsk,
		"npm test":                     "",
		"":                             "",
	} {
		if got := r.Decide(command); got != want {
			t.Errorf("%q: %q, want %q", command, got, want)
		}
	}
	if got := (Rules{Allow: [][]string{{"ls"}}}).Decide("hopsesh ls"); got != "" {
		t.Errorf("no command: %q", got)
	}
}
