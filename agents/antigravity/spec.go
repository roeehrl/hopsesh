package antigravity

import (
	_ "embed"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

const id agent.ID = "antigravity"

// rootGemini is the folder Antigravity keeps its stores in (~/.gemini, which Gemini CLI
// shares). HOME moves it, and so does agy's --gemini_dir; hopsesh's own variable sets it
// for tests and for a folder agy was pointed at.
const rootGemini = "gemini"

// envGeminiDir sets the gemini folder in place of ~/.gemini.
const envGeminiDir = "HOPSESH_ANTIGRAVITY_GEMINI_DIR"

// binName is Antigravity's CLI.
const binName = "agy"

// The oldest versions whose conversations the module reads (decision D9); newer ones are
// not refused by number: each conversation's format is checked instead.
const (
	minVersion    = "1.5.0"
	minAppVersion = "2.40.0"
)

// The session kinds of the stores other than the CLI's.
const (
	kindApp = "app"
	kindIDE = "ide"
)

// iconSVG is a mark drawn for hopsesh (not Antigravity's logo); the installed desktop
// app's icon is preferred.
//
//go:embed icon.svg
var iconSVG string

// desktopApps are where the desktop app is looked for on a Mac.
var desktopApps = []string{"/Applications/Antigravity.app", "~/Applications/Antigravity.app"}

// sqlTables are the tables the module reads: of a conversation's database, and of a
// store's summaries cache. Nothing else, and never the full-text index.
var sqlTables = []string{
	"trajectory_meta", "steps", "gen_metadata", "trajectory_metadata_blob", "parent_references",
	"executor_metadata", "battle_mode_infos",
	"conversation_summaries", "conversation_parents",
}

// sqlDenied are the summaries cache's full-text index and its shadow tables, which copy
// every conversation's text: never read.
var sqlDenied = []string{
	"conversations_fts", "conversations_fts_data", "conversations_fts_idx", "conversations_fts_content",
	"conversations_fts_docsize", "conversations_fts_config",
}

// Spec declares Antigravity: the agy CLI and the desktop app, which keep their
// conversations in stores side by side in ~/.gemini.
func (*Module) Spec() agent.Spec {
	return agent.Spec{
		ID: id,
		// The command's own name, so `--in agy` and `--agent agy` work.
		Aliases:       []string{binName},
		Name:          "Antigravity",
		Vendor:        "Google",
		Stability:     agent.Experimental,
		Tested:        []string{"1.5"},
		DesktopScheme: "antigravity",
		Binaries: []agent.Binary{{
			Name:        binName,
			Candidates:  map[string][]string{"*": {"~/.local/bin/agy"}},
			VersionArgs: []string{"--version"},
		}},
		Roots: []agent.Root{
			{Name: rootGemini, Env: []string{envGeminiDir}, Default: map[string]string{"*": "~/.gemini"}},
		},
		// The sign-in flag, the app's daemon files (a CSRF token), MCP servers' settings
		// (which may hold keys), and Gemini CLI's sign-ins and keys in the same folder.
		Secrets: []string{
			"{gemini}/antigravity-unified-session", "{gemini}/*/daemon/*.json", "{gemini}/config/mcp_config.json",
			"{gemini}/oauth_creds.json", "{gemini}/google_accounts.json", "{gemini}/.env", "{gemini}/mcp-oauth-tokens*.json",
		},
		// The databases are read only through SQL, and are Secrets for every other use.
		SQLFiles:           []string{"{gemini}/antigravity*/conversations/*.db", "{gemini}/antigravity*/conversation_summaries.db"},
		SQLTables:          sqlTables,
		SQLDenied:          sqlDenied,
		Instructions:       []string{"GEMINI.md", "AGENTS.md"},
		GlobalInstructions: []string{"{gemini}/GEMINI.md"},
		Tools:              "read_file, write_file, edit_file, run_command, search_web, invoke_subagent, manage_task",
		Icon: agent.Icon{SVG: iconSVG, Apps: map[string][]string{
			"darwin": desktopApps,
		}},
		Kinds: []agent.SessionKind{
			{ID: kindApp, Name: "Antigravity app conversations", Note: "Conversations of the Antigravity desktop app, which keeps them apart from agy's.", DefaultOn: true},
			{ID: kindIDE, Name: "Antigravity IDE conversations", Note: "Conversations of the Antigravity IDE, which keeps them apart from agy's."},
		},
	}
}
