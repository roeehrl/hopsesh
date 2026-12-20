package grok

import (
	_ "embed"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

const id agent.ID = "grok"

// Storage root names.
const (
	rootGrok   = "grok"
	rootCursor = "cursor"
)

// Root override environment variables.
const (
	envGrokHome       = "GROK_HOME"
	envHopseshGrok    = "HOPSESH_GROK_HOME"
	envHopseshCfgDir  = "HOPSESH_GROK_CONFIG_DIR"
)

// binName is Grok Build's bundled CLI wrapper.
const binName = "grok-build"

// minVersion is the oldest Grok Build desktop app version whose session layout this
// module reads and writes.
const minVersion = "3.35.0"

// kindArchived marks sessions archived inside Grok Build.
const kindArchived = "archived"

// iconSVG is a geometric mark drawn for hopsesh (not xAI's trademarked logo); the
// installed desktop app's icon is preferred when available.
//
//go:embed icon.svg
var iconSVG string

// sessionSchema is the SQLite schema for a Grok Build session.sqlite file.
//
//go:embed session.sql
var sessionSchema string

// desktopApps are the macOS bundle paths checked for Grok Build.
var desktopApps = []string{"/Applications/Grok Build.app", "~/Applications/Grok Build.app"}

// sqlTables are the only tables this module reads or writes.
var sqlTables = []string{"ItemTable", "cursorDiskKV"}

// Spec declares Grok Build: the desktop app backed by ~/.grok/agent-host-daemon.
func (*Module) Spec() agent.Spec {
	return agent.Spec{
		ID:            id,
		Aliases:       []string{"grokbuild"},
		Name:          "Grok Build",
		Vendor:        "xAI",
		Stability:     agent.Experimental,
		Tested:        []string{"3.35"},
		Features:      []agent.Capability{agent.CapApp},
		DesktopScheme: "cursor",
		Desktop:       &agent.Desktop{Tool: "Grok Build", Product: "Grok Build"},
		// Grok Build sessions store content-addressed blobs without account-bound
		// encryption requirements for cross-account listing/handoff.
		ResumeAcrossAccounts: true,
		Binaries: []agent.Binary{{
			Name: binName,
			Candidates: map[string][]string{
				"darwin": {
					"/Applications/Grok Build.app/Contents/Resources/app/bin/grok-build",
					"~/Applications/Grok Build.app/Contents/Resources/app/bin/grok-build",
				},
			},
			VersionArgs: []string{"--version"},
		}},
		Roots: []agent.Root{
			{Name: rootGrok, Env: []string{envHopseshGrok, envGrokHome}, Default: map[string]string{"*": "~/.grok"}},
			{Name: rootCursor, Env: []string{envHopseshCfgDir}, Default: map[string]string{"*": "~/.cursor"}},
		},
		Secrets: []string{
			"{grok}/build-desktop/byok.json",
			"{grok}/build-desktop/plugin-mcp/mcp-auth.json",
			"{grok}/workspaced/auth.json",
			"{grok}/workspaced-*/auth.json",
			"{grok}/agent-host-daemon/.agent-host-daemon-lock.sqlite",
			"{grok}/agent-host-daemon/.agent-host-daemon-lock.sqlite-*",
		},
		SQLFiles: []string{
			"{grok}/agent-host-daemon/data.sqlite",
			"{grok}/agent-host-daemon/sessions/*/session.sqlite",
		},
		SQLTables:          sqlTables,
		Instructions:       []string{"AGENTS.md", "CLAUDE.md"},
		GlobalInstructions: []string{"{grok}/AGENTS.md"},
		Tools:              "Read, Write, Edit, Delete, List, Grep, Shell, Fetch, Task",
		Icon: agent.Icon{SVG: iconSVG, Apps: map[string][]string{
			"darwin": desktopApps,
		}},
		Kinds: []agent.SessionKind{
			{ID: kindArchived, Name: "Archived", Note: "Conversations archived in Grok Build.", DefaultOn: false},
		},
	}
}
