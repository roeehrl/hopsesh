// Command grokdrift checks the storage, protobuf, and hook markers that agents/grok
// relies on against a Grok Build unified CLI binary (grok) and the live
// agent-host-harness bundle + manifest. It reads the files only and never executes grok
// or touches the user's home directory.
//
//	grokdrift [-grok PATH] -harness PATH -manifest PATH [-snapshots DIR]
//
// It prints a Markdown report and exits 0 when every marker is present and the harness
// manifest matches schema 1, 1 when any marker is missing or the manifest schema changed,
// and 2 when flags are invalid or inputs cannot be read. With -snapshots it writes
// deterministic grok-cli.tsv and grok-harness.tsv files for weekly drift diffing.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

var cliMarkers = []string{
	"ItemTable",
	"cursorDiskKV",
	"agentHost:listingProjection",
	"agentKv:blob:",
	"latestRootBlobIdHex",
	"sideChat",
	"beforeSubmitPrompt",
	"preToolUse",
	"ConversationTurnStructure",
	"ConversationStep",
}

var harnessMarkers = []string{
	"ConversationTurnStructure",
	"ConversationStep",
	"UserMessage",
	"beforeSubmitPrompt",
	"preToolUse",
	"additional_context",
	"user_message",
	"sideChat",
}

type harnessManifest struct {
	Schema           int               `json:"schema"`
	MainVersion      string            `json:"mainVersion"`
	RequiredRevision int               `json:"requiredRevision"`
	Capabilities     []string          `json:"capabilities"`
	Engines          map[string]string `json:"engines"`
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fl := flag.NewFlagSet("grokdrift", flag.ContinueOnError)
	fl.SetOutput(stderr)
	grokBin := fl.String("grok", "", "path to the grok CLI binary (default: grok on PATH)")
	harnessPath := fl.String("harness", "", "path to agent-harness.cjs")
	manifestPath := fl.String("manifest", "", "path to harness-manifest.json")
	snapshots := fl.String("snapshots", "", "directory to write grok-cli.tsv and grok-harness.tsv")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if *harnessPath == "" || *manifestPath == "" {
		fmt.Fprintln(stderr, "grokdrift: -harness and -manifest are required")
		return 2
	}
	cliPath := *grokBin
	if cliPath == "" {
		p, err := exec.LookPath("grok")
		if err != nil {
			fmt.Fprintln(stderr, "grokdrift: no grok on PATH; give -grok")
			return 2
		}
		cliPath = p
	}
	cliBytes, err := os.ReadFile(cliPath)
	if err != nil {
		fmt.Fprintf(stderr, "grokdrift: read -grok %s: %v\n", cliPath, err)
		return 2
	}
	harnessBytes, err := os.ReadFile(*harnessPath)
	if err != nil {
		fmt.Fprintf(stderr, "grokdrift: read -harness %s: %v\n", *harnessPath, err)
		return 2
	}
	manBytes, err := os.ReadFile(*manifestPath)
	if err != nil {
		fmt.Fprintf(stderr, "grokdrift: read -manifest %s: %v\n", *manifestPath, err)
		return 2
	}
	var man harnessManifest
	if err := json.Unmarshal(manBytes, &man); err != nil {
		fmt.Fprintf(stderr, "grokdrift: parse -manifest %s: %v\n", *manifestPath, err)
		return 2
	}

	var problems []string
	cliStatus := make([]bool, len(cliMarkers))
	for i, m := range cliMarkers {
		cliStatus[i] = bytes.Contains(cliBytes, []byte(m))
		if !cliStatus[i] {
			problems = append(problems, fmt.Sprintf("missing CLI marker `%s`", m))
		}
	}

	if man.Schema != 1 {
		problems = append(problems, fmt.Sprintf("harness manifest schema is %d, want 1", man.Schema))
	}
	if strings.TrimSpace(man.MainVersion) == "" {
		problems = append(problems, "harness manifest mainVersion is empty")
	}
	if man.RequiredRevision <= 0 {
		problems = append(problems, fmt.Sprintf("harness manifest requiredRevision is %d, want > 0", man.RequiredRevision))
	}

	harnessStatus := make([]bool, len(harnessMarkers))
	for i, m := range harnessMarkers {
		harnessStatus[i] = bytes.Contains(harnessBytes, []byte(m))
		if !harnessStatus[i] {
			problems = append(problems, fmt.Sprintf("missing harness marker `%s`", m))
		}
	}

	caps := append([]string(nil), man.Capabilities...)
	sort.Strings(caps)
	cursorEngine := man.Engines["cursor"]

	fmt.Fprintf(stdout, "## Grok Build drift check\n\n")
	fmt.Fprintf(stdout, "- CLI binary: `%s` (%d/%d markers present)\n", filepath.Base(cliPath), countTrue(cliStatus), len(cliMarkers))
	fmt.Fprintf(stdout, "- Harness manifest: schema `%d`, mainVersion `%s`, requiredRevision `%d`, engines.cursor `%s`\n",
		man.Schema, man.MainVersion, man.RequiredRevision, cursorEngine)
	if len(caps) > 0 {
		fmt.Fprintf(stdout, "- Harness capabilities: `%s`\n", strings.Join(caps, "`, `"))
	}
	fmt.Fprintf(stdout, "- Harness bundle: `%s` (%d/%d markers present)\n", filepath.Base(*harnessPath), countTrue(harnessStatus), len(harnessMarkers))

	if len(problems) > 0 {
		fmt.Fprintf(stdout, "\n### Mismatches\n\n")
		for _, p := range problems {
			fmt.Fprintf(stdout, "- %s\n", p)
		}
	} else {
		fmt.Fprintf(stdout, "\nAll Grok Build markers and harness manifest checks matched.\n")
	}

	if *snapshots != "" {
		if err := os.MkdirAll(*snapshots, 0o755); err != nil {
			fmt.Fprintf(stderr, "grokdrift: mkdir -snapshots: %v\n", err)
			return 2
		}
		var cliTSV strings.Builder
		cliTSV.WriteString("marker\tpresent\n")
		for i, m := range cliMarkers {
			fmt.Fprintf(&cliTSV, "%s\t%s\n", m, yesNo(cliStatus[i]))
		}
		if err := os.WriteFile(filepath.Join(*snapshots, "grok-cli.tsv"), []byte(cliTSV.String()), 0o644); err != nil {
			fmt.Fprintf(stderr, "grokdrift: write grok-cli.tsv: %v\n", err)
			return 2
		}

		var harTSV strings.Builder
		harTSV.WriteString("key\tvalue\n")
		fmt.Fprintf(&harTSV, "schema\t%d\n", man.Schema)
		fmt.Fprintf(&harTSV, "requiredRevision\t%d\n", man.RequiredRevision)
		fmt.Fprintf(&harTSV, "engines.cursor\t%s\n", cursorEngine)
		fmt.Fprintf(&harTSV, "capabilities\t%s\n", strings.Join(caps, ","))
		for i, m := range harnessMarkers {
			fmt.Fprintf(&harTSV, "marker:%s\t%s\n", m, yesNo(harnessStatus[i]))
		}
		if err := os.WriteFile(filepath.Join(*snapshots, "grok-harness.tsv"), []byte(harTSV.String()), 0o644); err != nil {
			fmt.Fprintf(stderr, "grokdrift: write grok-harness.tsv: %v\n", err)
			return 2
		}
	}

	if len(problems) > 0 {
		return 1
	}
	return 0
}

func countTrue(bs []bool) int {
	n := 0
	for _, b := range bs {
		if b {
			n++
		}
	}
	return n
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
