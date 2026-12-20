package cli

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/roeehrl/hopsesh/internal/agents/all"
)

// notOurFlags are flags the planner's texts name for other programs: hopsesh need not have them.
var notOurFlags = map[string]string{
	"ff-only": "git pull --ff-only",
	"git":     "a diff --git header the fetcher parses",
}

// Every flag the planner's blockers and warnings tell the user to pass exists on the
// commands that print them (plan and pull): a removed flag (--fork) would send the user to
// an option that fails. Each string literal of the move package is scanned, so a text built
// in a helper counts too.
func TestPlannerTextsNameOnlyRealFlags(t *testing.T) {
	root := NewRoot(new(bytes.Buffer), all.Registry())
	cmds := map[string]*cobra.Command{}
	for _, c := range root.Commands() {
		cmds[c.Name()] = c
	}
	for _, name := range []string{"plan", "pull"} {
		if cmds[name] == nil {
			t.Fatalf("no %s command", name)
		}
	}

	files, err := filepath.Glob("../../core/move/*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("move sources: %v (%d files)", err, len(files))
	}
	flagRe := regexp.MustCompile("(?:^|[\\s`(\\[,;:])--([a-z][a-z-]*)")
	type use struct{ file, text string }
	named := map[string][]use{}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		af, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				return true
			}
			for _, m := range flagRe.FindAllStringSubmatch(s, -1) {
				named[m[1]] = append(named[m[1]], use{filepath.Base(f) + ":" + strconv.Itoa(fset.Position(lit.Pos()).Line), s})
			}
			return true
		})
	}
	if len(named) == 0 {
		t.Fatal("found no flags in the planner's texts; the scan is broken")
	}
	for flag, uses := range named {
		if _, ok := notOurFlags[flag]; ok {
			continue
		}
		for _, name := range []string{"plan", "pull"} {
			if cmds[name].Flags().Lookup(flag) == nil && cmds[name].InheritedFlags().Lookup(flag) == nil {
				t.Errorf("hopsesh %s has no --%s, which the planner names at %s: %q", name, flag, uses[0].file, uses[0].text)
			}
		}
	}
}
