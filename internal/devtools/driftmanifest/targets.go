package main

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/roeehrl/hopsesh/sdk/agent"
)

// What the weekly drift check watches. A cloud a module reaches is declared in that
// module's Spec.Clouds (its Watch says what to watch); this file adds how each is reviewed,
// the agents' own watch lists, and the clouds and standards no module reaches yet. A
// cloud-only module (no data folders: Copilot, Jules, Devin, Amp) is watched through its
// clouds alone.

// A target is one upstream surface the drift check watches: an agent a module drives
// today, a vendor cloud hopsesh plans to reach, or a standard it may adopt.
type target struct {
	ID       string `json:"id"`       // "claude", "codex-cloud"; a finding names it
	Name     string `json:"name"`     // "Codex cloud"
	Kind     string `json:"kind"`     // agent, cloud or standard
	Group    string `json:"group"`    // the review that reads it (see groups)
	Vendor   string `json:"vendor"`   // "OpenAI"
	Surface  string `json:"surface"`  // what hopsesh uses, or plans to use, in plain words
	Priority string `json:"priority"` // high, or low for docs-only targets
	// Module is the agent module whose CLI drives the target ("codex" for Codex cloud).
	Module string `json:"module,omitempty"`
	// Tested is the exact version hopsesh was tested with: the module's newest fixture
	// folder. Empty when no module drives the target.
	Tested string `json:"tested"`
	// Baseline is what the probe compares the latest version with: the highest of Tested
	// and the Floors. Help below a floor the code gates on says nothing about what hopsesh
	// runs. Empty means Tested.
	Baseline string  `json:"baseline,omitempty"`
	Floors   []floor `json:"floors,omitempty"`
	Latest   latest  `json:"latest"`
	// Package is the npm package with the CLI that Watch.Help runs. The probe installs it
	// at Tested and at its latest version and diffs the two; without a package the help
	// comes from the runner's own CLI (gh) and is compared with last week's.
	Package string `json:"package,omitempty"`
	// Installer is a script of hopsesh's checkout that installs the CLI where npm has no
	// package (`<installer> latest|<version> <folder>` puts it in <folder>/bin): the
	// probe installs the latest with it, and the baseline when the script pins that version.
	Installer   string   `json:"installer,omitempty"`
	VersionArgv []string `json:"versionArgv,omitempty"` // prints the version hopsesh parses
	Watch       watch    `json:"watch"`
}

// floor is a minimum version the code gates a feature on (agent.VersionAtLeast or
// HookVersionAtLeast; TestFloorsDeclared finds every one). With a package, the probe runs
// the help, and the schema, at the floor too: what the gated feature runs (Relies,
// Methods) must be there at the floor and at the latest.
type floor struct {
	Version string   `json:"version"`
	Gates   string   `json:"gates"`             // what the code gates on it, in plain words
	Source  string   `json:"source"`            // the file with the check
	Relies  []string `json:"relies,omitempty"`  // flags and subcommands of the help it runs
	Methods []string `json:"methods,omitempty"` // strings of the generated schema it calls ("hooks/list")
}

// format is a record or identity format hopsesh reads (or writes) in an agent's or app's
// files, with the names it relies on. The probe counts each field in the target's docs,
// in the week's changes (feeds, docs, help and schema diffs) and in the upstream code it
// checks out: a field that leaves the code or shows up in a change is for the review.
type format struct {
	ID      string   `json:"id"`      // "codex-session-meta"
	What    string   `json:"what"`    // where it lives and what hopsesh takes from it
	Fields  []string `json:"fields"`  // literal names: keys, record types, values, file names
	Readers []string `json:"readers"` // the project's files that read it; each field is in one
}

// latest says where the probe reads a target's newest version.
type latest struct {
	From  string `json:"from"`            // npm, github-release, json, feed (its newest item's title) or none
	Ref   string `json:"ref,omitempty"`   // the npm package, owner/repo or document URL
	Field string `json:"field,omitempty"` // for json: the jq path to the version (".revision")
}

type watch struct {
	// Docs are Markdown pages and llms.txt indexes. The probe hashes them and diffs any
	// that changed since last week's run.
	Docs  []string `json:"docs"`
	Feeds []feed   `json:"feeds"`
	// Grep is an extended regular expression for the feeds' new entries and the docs
	// diffs; the probe keeps the matching lines, and the review searches for the same words.
	Grep string `json:"grep"`
	// Help are commands that need no login, run at the tested and the latest version.
	Help [][]string `json:"help"`
	// Relies are the flags and subcommands in that help which hopsesh uses, or which the
	// cloud design depends on. One that was in the tested help and is gone is a break.
	Relies []string `json:"relies"`
	// Issues are upstream issues and pull requests ("anthropics/claude-code#66373"); the
	// probe records their state, last update and comment count.
	Issues []string `json:"issues"`
	// Searches are GitHub issue searches the probe limits to issues opened since the last run.
	Searches []string `json:"searches"`
	Code     *code    `json:"code,omitempty"`
	Schema   *schema  `json:"schema,omitempty"`
	// Formats are the records and identities hopsesh reads in the target's files.
	Formats []format `json:"formats,omitempty"`
	// Tests is a `go test -run` pattern for hopsesh's real-agent tests, run against the
	// latest CLI (no model calls).
	Tests string `json:"tests,omitempty"`
	// Checks are hopsesh's own programs run against the latest CLI (no model calls), from
	// its checkout: {bin} is the CLI's folder, {snapshots} the target's snapshot folder.
	// Exit 0 is a match, 1 a mismatch (a break for the review), anything else no check.
	// Their output is Markdown for the review.
	Checks [][]string `json:"checks,omitempty"`
}

// feed is a changelog or release feed. markdown: a CHANGELOG, cut at the tested version
// when there is one, otherwise compared with last week's copy. feed: RSS or Atom, items
// since the last run. releases: a GitHub repository's releases since Tag+Tested.
type feed struct {
	Kind string `json:"kind"`
	URL  string `json:"url,omitempty"`
	Repo string `json:"repo,omitempty"` // releases
	Tag  string `json:"tag,omitempty"`  // releases: the tag's prefix before the version ("rust-v")
}

// code is part of an upstream repository the probe checks out (shallow and sparse): it
// lists the commits on Paths since the last run and counts the files that contain each
// canary, so a canary that disappears or appears shows up week to week.
type code struct {
	Repo     string   `json:"repo"`
	Paths    []string `json:"paths"`
	Canaries []string `json:"canaries"`
}

// schema is a protocol schema the CLI generates. Keep is a POSIX expression matched
// against basenames at every depth; relative paths are preserved in full diffs.
type schema struct {
	Argv []string `json:"argv"` // the output folder is appended
	Keep string   `json:"keep"`
}

// groups are the reviews, each with its own budget; ci/drift/groups.json, the review
// matrix of hopsesh's own runs, lists the same.
var groups = []string{"local", "anthropic-cloud", "openai-cloud", "third-party-cloud"}

// agentWatch is what the probe watches for each agent module. A module without an entry
// fails the tests.
var agentWatch = map[agent.ID]target{
	"claude": {
		Group:    "local",
		Surface:  "transcripts and their records under the Claude config folder, `claude --resume` with its fork and Remote Control flags, whether a running session is connected to Remote Control (the live registry) and the remoteControlAtStartup setting hopsesh turns on per machine, typing /remote-control into a session in a hopsesh tab, `claude --desktop` (which can't start Remote Control for the session it hands over), the on-disk effect of `/cd` (hopsesh cd mirrors it for a closed session and asks the user to type it in an open one), `claude auth status --json`, isolated account profiles via CLAUDE_CONFIG_DIR and auth login, public identity and credential-store isolation, `--version` output, CLAUDE.md, skills, settings and the desktop app",
		Priority: "high",
		Latest:   latest{From: "npm", Ref: "@anthropic-ai/claude-code"},
		Package:  "@anthropic-ai/claude-code",
		Watch: watch{
			Docs:   claudeDocs("sessions", "settings", "settings-reference", "skills", "hooks", "headless", "cli-reference", "claude-directory", "permissions", "authentication", "env-vars", "desktop", "remote-control", "memory", "commands", "worktrees"),
			Feeds:  []feed{{Kind: "markdown", URL: claudeChangelog}},
			Grep:   `session|transcript|jsonl|resume|fork|/cd|relocat|working director|set_cwd|CLAUDE_CODE_PROJECT_DIR_NAME|CLAUDE_CONFIG_DIR|hook|SessionStart|UserPromptSubmit|/hooks|skills|CLAUDE\.md|AGENTS\.md|settings|auth|account|login|keychain|credential|Console|oauthAccount|organization|desktop|entrypoint|claude://|deep.link|remote.control|remoteControl|bridgeSessionId|disableRemoteControl|/rc\b|--rc\b|deprecat|remov|rename|breaking`,
			Help:   [][]string{{"claude", "--help"}, {"claude", "auth", "--help"}, {"claude", "auth", "status", "--help"}, {"claude", "auth", "login", "--help"}},
			Relies: []string{"--resume", "--fork-session", "--remote-control", "--desktop", "--version", "-v", "--json", "auth", "auth login", "auth status"},
			// /cd refusing a symlinked target; a transcript moved while live splitting its log.
			Issues: []string{"anthropics/claude-code#86575", "anthropics/claude-code#88277"},
			Formats: []format{
				{ID: "claude-oauth-account", What: "~/.claude.json (or <CLAUDE_CONFIG_DIR>/.claude.json) oauthAccount: the signed-in account and organization, ids only", Fields: []string{"oauthAccount", "accountUuid", "organizationUuid", "emailAddress"}, Readers: []string{"agents/claude/account.go"}},
				{ID: "claude-auth-status", What: "`claude auth status --json`: the public sign-in state and its config directory", Fields: []string{"loggedIn", "authMethod", "apiProvider", "orgId", "configDirectory", "subscriptionType"}, Readers: []string{"agents/claude/account.go"}},
				{ID: "claude-transcript", What: "transcript records: the conversation tree, titles, compaction and relocation", Fields: []string{"parentUuid", "logicalParentUuid", "isSidechain", "isCompactSummary", "customTitle", "aiTitle", "leafUuid", "relocatedCwd", "sessionId"}, Readers: []string{"agents/claude/reader.go"}},
				{ID: "claude-transcript-identity", What: "the organization each launch ran under (a credential_org attachment) and Remote Control bridge-session records with their owner", Fields: []string{"credential_org", "attachment", "bridge-session", "bridgeSessionId", "ownerOrganizationUuid", "ownerAccountUuid"}, Readers: []string{"agents/claude/summary.go", "agents/claude/claude.go"}},
				{ID: "claude-relocated", What: "what /cd does on disk: the transcript and its <id>/ side folder move to projects/<slug of the new folder>/, and a relocated record names the folder (hopsesh cd writes the same for a closed session, and watches for it after the user types /cd in an open one)", Fields: []string{"relocated", "relocatedCwd", "sessionId", "/cd", "projects"}, Readers: []string{"agents/claude/cd.go"}},
				{ID: "claude-live-registry", What: "sessions/<pid>.json: the live registry of running sessions (what started each, what it waits for, and the Remote Control session it is connected to: an id while connected, null after it disconnects, none if it never connected)", Fields: []string{"pid", "sessionId", "status", "waitingFor", "entrypoint", "claude-desktop", "bridgeSessionId", "version"}, Readers: []string{"agents/claude/live.go"}},
				{ID: "claude-remote-control-default", What: "settings.json remoteControlAtStartup in each Claude folder's user settings: hopsesh's per-machine \"Remote Control for every session\" switch writes true (on) or false (off); an absent key is /config's \"default\", which follows the organization's admin default or Claude Code's own and may ask before connecting, so hopsesh shows it as not set (a project's settings can turn it off, not on, since 2.1.222)", Fields: []string{"remoteControlAtStartup", "settings.json"}, Readers: []string{"agents/claude/remote_default.go"}},
				{ID: "claude-desktop-handoff", What: "`claude --desktop --resume <id>`: hands a session to Claude desktop. It accepts only --resume, --continue, --debug and --verbose, so not --remote-control, and Desktop leaves the session it is handed off Remote Control even with its own \"connect new sessions\" setting on (checked with 2.1.311); hopsesh checks after the app opens and asks the person to flip the session's switch. A change here can let hopsesh start it", Fields: []string{"--desktop", "--remote-control", "--resume"}, Readers: []string{"agents/claude/claude.go"}},
				{ID: "claude-account-switch", What: "from 2.1.341 `claude -p` with --resume or --continue stops with \"This session was started with\" before continuing another account's or API key's session unless --allow-account-switch (or CLAUDE_CODE_DISABLE_ACCOUNT_DIALOG=1) is given; an interactive resume asks in its \"This session belongs to another account\" dialog. hopsesh resumes only interactively (`claude [--desktop] --resume <id>` in a terminal, or Claude desktop), so it passes neither; a print-mode resume would need the flag and the stop handled", Fields: []string{"--allow-account-switch", "This session was started with", "This session belongs to another account", "CLAUDE_CODE_DISABLE_ACCOUNT_DIALOG"}, Readers: []string{"agents/claude/claude.go"}},
				{ID: "claude-remote-control-command", What: "/remote-control typed into an idle interactive session connects it (hopsesh types it into a session in its own Terminal tab when the person asks)", Fields: []string{"/remote-control"}, Readers: []string{"agents/claude/claude.go"}},
				{ID: "claude-hooks", What: "settings.json hooks (SessionStart, UserPromptSubmit), the payload a hook reads and the output it prints", Fields: []string{"hooks", "SessionStart", "UserPromptSubmit", "disableAllHooks", "session_id", "transcript_path", "hook_event_name", "hookSpecificOutput", "hookEventName", "additionalContext", "decision", "systemMessage"}, Readers: []string{"sdk/agent/hooks_json.go", "agents/claude/hooks.go", "internal/ui/cli/movement_hooks.go"}},
			},
		},
		Floors: []floor{
			{Version: "2.1.284", Gates: "the SessionStart/UserPromptSubmit protection hooks", Source: "agents/claude/hooks.go"},
			{Version: "2.1.285", Gates: "opening a session in Claude desktop (`claude --desktop --resume <uuid>`)", Source: "agents/claude/desktop.go", Relies: []string{"--desktop", "--resume"}},
			{Version: "2.1.222", Gates: "the per-machine Remote Control default: remoteControlAtStartup in user settings, which since 2.1.222 is where only user or managed settings can turn it on", Source: "agents/claude/remote_default.go"},
			{Version: "2.1.300", Gates: "reading a running session's Remote Control state: a version this old or newer records bridgeSessionId in sessions/<pid>.json, so none there means never connected", Source: "agents/claude/live.go"},
			{Version: "2.1.169", Gates: "hopsesh cd: `/cd`, whose on-disk effect (the transcript moved, a relocated record) it mirrors or asks the user to type", Source: "agents/claude/cd.go", Relies: []string{"--resume"}},
		},
	},
	"codex": {
		Group:    "local",
		Surface:  "rollout files under isolated CODEX_HOME and CODEX_SQLITE_HOME profiles and their session_meta, session_index.jsonl, `codex resume` and `codex fork` with `-C`, a thread's folder as Codex records it on resume (thread_settings_applied, which hopsesh cd has Codex write through app-server thread/resume; Codex's own /cd forks a new thread, so hopsesh does not use it), the `codex app-server` JSON-RPC methods for threads and accounts (account/read with refreshToken:false), login and keyring credential storage, exact desktop navigation through codex://threads/<uuid> for the default profile, `--version` output, AGENTS.md, skills and config.toml",
		Priority: "high",
		Latest:   latest{From: "npm", Ref: "@openai/codex"},
		Package:  "@openai/codex",
		Watch: watch{
			Docs:  codexDocs("app-server", "config-file/config-reference", "build-skills", "agent-configuration/agents-md", "non-interactive-mode", "auth", "config-file/environment-variables", "config-file/config-advanced", "reference/commands", "developer-commands", "hooks"),
			Feeds: []feed{{Kind: "releases", Repo: "openai/codex", Tag: "rust-v"}},
			// Track storage evolution without assuming an old limitation is still present;
			// the reviewer must inspect the current reader and writer.
			Grep:   `session|rollout|thread|resume|fork|/cd|working.directory|resume_cwd|thread_settings_applied|cwd|CODEX_HOME|CODEX_SQLITE_HOME|cli_auth_credentials_store|keyring|refreshToken|workspace|identity|desktop|deep.link|codex://|hook|SessionStart|UserPromptSubmit|hooks/list|/hooks|trust|skills|AGENTS\.md|config\.toml|account|auth|id_token|originator|creator_|thread_source|writer.lock|daemon|app-server|paginated|history_mode|jsonl\.zst|zstd|compress|revert|migrate-rollouts|deprecat|remov|rename|breaking`,
			Help:   [][]string{{"codex", "--help"}, {"codex", "resume", "--help"}, {"codex", "fork", "--help"}, {"codex", "app-server", "--help"}, {"codex", "login", "--help"}, {"codex", "login", "status", "--help"}},
			Relies: []string{"resume", "fork", "app-server", "--version", "login", "login status", "--no-daemon", "--cd"},
			// /cd and resume changing another conversation's folder.
			Issues: []string{"openai/codex#48705"},
			Code: &code{
				Repo: "openai/codex",
				Paths: []string{"codex-rs/protocol/src/protocol.rs", "codex-rs/rollout", "codex-rs/thread-store", "codex-rs/history/src/rollout_payload.rs", "codex-rs/cli/src/main.rs", "codex-rs/app-server-protocol/src/protocol/v2/account.rs", "codex-rs/app-server/src/request_processors/account_processor", "codex-rs/login", "codex-rs/keyring-store", "codex-rs/core/src/config/auth_keyring.rs", "codex-rs/config/src/lib.rs", "codex-rs/config/src/types.rs", "codex-rs/config/src/config_toml.rs",
					"codex-rs/core/src/thread_manager.rs", "codex-rs/core/src/session/session.rs", "codex-rs/hooks/schema/generated", "codex-rs/config/src/hook_config.rs", "codex-rs/app-server-protocol/src/protocol/common.rs", "codex-rs/install-context/src/lib.rs", "codex-rs/tui/src/daemon_startup.rs",
					"codex-rs/otel/src/auth_storage/originator.rs", "codex-rs/app-server-protocol/schema/json/v2/HooksListResponse.json",
					"codex-rs/tui/src/app/working_directory.rs", "codex-rs/tui/src/session_resume.rs", "codex-rs/app-server/src/request_processors/thread_processor.rs"},
				Canaries: []string{"history_mode", "ThreadHistoryMode", ".jsonl.zst", "rollout_id", "migrate-rollouts", "refresh_token", "GetAccountResponse", "AccountLogin", "Chatgpt", "cli_auth_credentials_store", "CODEX_SQLITE_HOME", "hooks/list", "no-daemon", "fork_thread_at", "ThreadSettingsApplied", "ResumeCwdMode"},
			},
			Schema: &schema{
				Argv: []string{"codex", "app-server", "generate-json-schema", "--out"},
				Keep: `^(Initialize|Thread|Account|GetAccount|LoginAccount|LogoutAccount|CancelLoginAccount|ExternalAgentConfig|Hook)|^(ClientRequest|ServerNotification)\.json$`,
			},
			Tests: "TestCodex",
			Formats: []format{
				{ID: "codex-auth", What: "auth.json: tokens.account_id and the ID token's claims (ids only; the tokens are never used)", Fields: []string{"tokens", "account_id", "id_token", "chatgpt_account_id", "chatgpt_user_id", "user_id"}, Readers: []string{"agents/codex/identity.go"}},
				{ID: "codex-session-meta", What: "a rollout's session_meta: who ran it (creator ids), what wrote it (originator: codex_cli_rs, Codex Desktop, codex_work_desktop), voice threads, forks and history mode", Fields: []string{"session_meta", "creator_account_id", "creator_user_id", "originator", "codex_cli_rs", "Codex Desktop", "codex_work_desktop", "thread_source", "realtime_voice", "cli_version", "forked_from_id", "history_mode"}, Readers: []string{"agents/codex/codex.go"}},
				{ID: "codex-index", What: "session_index.jsonl: thread names the resume picker shows", Fields: []string{"session_index.jsonl", "thread_name"}, Readers: []string{"agents/codex/codex.go"}},
				{ID: "codex-thread-settings", What: "a rollout's thread_settings_applied events: the folder Codex resumed the thread in last (codex resume -C, app-server thread/resume with cwd), which hopsesh reads as the session's folder and has Codex write for hopsesh cd", Fields: []string{"thread_settings_applied", "thread_settings", "cwd", "thread_id", "thread/resume", "excludeTurns"}, Readers: []string{"agents/codex/cd.go"}},
				{ID: "codex-writer-lock", What: "thread-writer-locks/<id>.lock: the lock a running thread's writer holds", Fields: []string{"thread-writer-locks", ".lock"}, Readers: []string{"agents/codex/codex.go"}},
				{ID: "codex-hooks", What: "hooks.json (SessionStart, UserPromptSubmit), its payload and output, and hook trust through app-server hooks/list (/hooks in the TUI)", Fields: []string{"hooks.json", "SessionStart", "UserPromptSubmit", "hooks/list", "trustStatus", "eventName", "enabled", "session_id", "transcript_path", "hook_event_name", "hookSpecificOutput", "additionalContext"}, Readers: []string{"agents/codex/hooks.go", "agents/codex/hooktrust.go", "sdk/agent/hooks_json.go", "internal/ui/cli/movement_hooks.go"}},
			},
		},
		Floors: []floor{
			{Version: "0.129.0", Gates: "the protection hooks: user hooks and hook trust read through app-server hooks/list", Source: "agents/codex/hooks.go", Methods: []string{"hooks/list"}},
			{Version: "0.133.0", Gates: "hopsesh cd: app-server thread/resume with a cwd, recorded as thread_settings_applied", Source: "agents/codex/cd.go", Relies: []string{"resume", "--cd", "app-server"}, Methods: []string{"thread/resume"}},
			{Version: "0.156.0", Gates: "`--no-daemon` on resume and fork in hopsesh's own terminal tabs (native writer-lock evidence)", Source: "agents/codex/ownedtab.go", Relies: []string{"--no-daemon"}},
			{Version: "0.175.0", Gates: "Codex cloud hand-offs through `codex exec --cloud --env --json` (0.175.0 removed `codex cloud` and `codex apply`; older versions keep the legacy commands)", Source: "agents/codex/cloudthreads.go", Relies: []string{"exec", "--cloud", "--env", "--json"}},
		},
	},
	"opencode": {
		Group:    "local",
		Surface:  "OpenCode 2.x's SQLite database read through an allowlist of tables (session_v2, session_message, session_part, kv's models.dev catalog, migration; never credential, account, control_account, account_state, permission or workspace) behind a column gate, the settled-message filter and part-row merge of `opencode session export`, the shared background service (`opencode service status`, `--standalone` when it is stopped, never started, stopped or restarted by hopsesh), `opencode api` (GET /api/session, /api/session/active, /api/info, /api/plugin; PATCH /api/session/<id>; POST /api/session/<id>/interrupt), `opencode auth list --format json` (provider names and connection kinds), `opencode -s <id>` with a program of the service's version (the desktop app's bundled or staged CLI), OpenCode's ses_/msg_ ids, XDG data, config and state folders, OPENCODE_DB and AGENTS.md, account folders that set them (with OPENCODE_CONFIG_DIR) and each get their own service port through `opencode service set port` (read back with `service get port`), display settings copied from cli.json, and hopsesh's protection plugin in {config}/plugins/hopsesh: a folder plugin through Plugin.define (tool execute.before, permission evaluate and session prompt hooks, session.created/moved/forked events, session.get, instruction entries) whose failure count hopsesh reads from the plugin's storage in kv",
		Priority: "high",
		Latest:   latest{From: "npm", Ref: "@opencode/cli"},
		Package:  "@opencode/cli",
		Watch: watch{
			Docs:  prefixed("https://raw.githubusercontent.com/anomalyco/opencode/dev/services/site/src/docs/content/", ".mdx", []string{"index", "config", "instructions", "skills", "tools", "permissions", "plugins", "compaction", "migrate-v1", "troubleshooting"}),
			Feeds: []feed{{Kind: "releases", Repo: "anomalyco/opencode", Tag: "v"}},
			Grep:  `session|session_v2|session_message|session_part|migration|export|import|transfer|settled|part_rows|service|standalone|serve|mismatch|api/session|interrupt|active|auth|credential|account|XDG_DATA_HOME|XDG_CONFIG_HOME|XDG_STATE_HOME|OPENCODE_CONFIG_DIR|OPENCODE_DB|OPENCODE_PASSWORD|OPENCODE_SERVER_PASSWORD|port|cli\.json|desktop|opencode-cli|archiv|fork|subagent|parent|title|AGENTS\.md|plugin|instruction|permission|deprecat|remov|rename|breaking`,
			Help: [][]string{{"opencode", "--help"}, {"opencode", "service", "status", "--help"}, {"opencode", "api", "--help"}, {"opencode", "auth", "list", "--help"},
				{"opencode", "session", "export", "--help"}, {"opencode", "session", "import", "--help"}, {"opencode", "session", "list", "--help"}, {"opencode", "session", "delete", "--help"},
				{"opencode", "auth", "login", "--standalone", "--help"}, {"opencode", "service", "set", "--help"}, {"opencode", "service", "get", "--help"}},
			Relies: []string{"--session", "--prompt", "--standalone", "service status", "service set", "service get", "api", "auth list", "auth login", "--format", "session export", "--version"},
			Code: &code{
				Repo: "anomalyco/opencode",
				Paths: []string{"packages/core/src/session/sql.ts", "packages/core/src/session/transfer.ts", "packages/core/src/session/history.ts", "packages/core/src/session/info.ts",
					"packages/schema/src/session.ts", "packages/schema/src/session-message.ts", "packages/schema/src/identifier.ts", "packages/cli/src/database-path.ts",
					"packages/client/src/effect/service.ts", "packages/cli/src/commands/handlers/service/status.ts", "packages/cli/src/commands/handlers/auth/list.ts",
					"packages/cli/src/services/service-config.ts", "packages/schema/src/connection.ts", "packages/cli/src/config/schema.ts",
					"packages/util/src/session-title-fallback.ts", "packages/util/src/global-roots.ts",
					"packages/schema/src/session-legacy.ts", "packages/core/src/session/execution.ts", "packages/core/src/models-dev.ts",
					"packages/core/src/plugin/supervisor.ts", "packages/core/src/plugin/host.ts", "packages/core/src/plugin/source-directory.ts", "packages/core/src/config/plugin/source.ts",
					"packages/plugin/src/promise/adapter.ts", "packages/schema/src/session-event.ts",
					"packages/plugin/src/promise/tool.ts", "packages/plugin/src/promise/session.ts", "packages/plugin/src/promise/plugin.ts", "packages/plugin/src/host.ts", "packages/core/src/permission.ts"},
				Canaries: []string{"session_v2", "session_part", "isSettled", "withParts", "time_suspended", "fork_boundary", "SessionAlreadyProjected", "mismatch", "OPENCODE_DB", "isExactRootFallback",
					"providerResultState", "providerContext", "claimOnCommit", "models-dev:v2:catalog",
					// The plugin API hopsesh's protection plugin uses.
					"Plugin.define", "execute.before", "entry.put"},
			},
			// Real OpenCode, no model: the schema gate on a database it made, every API call
			// hopsesh makes in its OpenAPI document, the stand-in's answers against its own,
			// and a session imported, read, renamed, moved, continued into and undone. They
			// also write the database's migration ids and the OpenAPI document as snapshots,
			// which the probe compares with last week's.
			Tests: "TestRealOpenCode",
			Formats: []format{
				{ID: "opencode-session", What: "session_v2 rows: a session's folder, title, version, parent (subagents), fork, archive and turn times", Fields: []string{"session_v2", "directory", "parent_id", "fork_session_id", "fork_boundary", "time_archived", "time_busy", "time_idle", "time_suspended", "time_compacting", "version"}, Readers: []string{"agents/opencode/sql.go", "agents/opencode/schema.go"}},
				{ID: "opencode-message", What: "session_message rows and their session_part rows (parts first, then inline content), filtered as session export filters them", Fields: []string{"session_message", "session_part", "ordinal", "seq", "completed", "running", "content"}, Readers: []string{"agents/opencode/sql.go", "agents/opencode/model.go"}},
				{ID: "opencode-catalog", What: "kv's cached models.dev catalog: a model's context and input limits", Fields: []string{"models-dev", "catalog", "limit", "context", "input"}, Readers: []string{"agents/opencode/sql.go", "agents/opencode/capacity.go"}},
				{ID: "opencode-plugin", What: "the plugin API hopsesh's protection plugin uses: Plugin.define, the tool, permission and session hooks, the session events, session.get, instruction entries and plugin storage", Fields: []string{"Plugin.define", "execute.before", "evaluate", "prompt", "session.created", "session.moved", "session.forked", "session.get", "instructions", "entry.put", "storage"}, Readers: []string{"agents/opencode/plugin/index.js", "agents/opencode/plugin/hopsesh.js"}},
			},
		},
		Floors: []floor{
			{Version: "2.1.0", Gates: "every OpenCode command and API call hopsesh makes, and the session_v2 tables it reads", Source: "agents/opencode/service.go", Relies: []string{"--standalone", "service status", "api", "session export"}},
			{Version: "2.2.7", Gates: "the protection plugin: a folder plugin through Plugin.define (tool, permission and session hooks, session events, instruction entries, plugin storage) and GET /api/plugin", Source: "agents/opencode/hooks.go", Relies: []string{"api"}},
		},
	},
	// agy is not on npm: scripts/install-agy.sh installs the latest from Google's release
	// server, checked against its SHA-512, with no sign-in (docs/antigravity-design.md, D9).
	"antigravity": {
		Group: "local",
		Surface: "Antigravity's stores in ~/.gemini (antigravity-cli for agy, antigravity for the desktop app, antigravity-ide), read without running agy: " +
			"one SQLite database per conversation (conversations/<id>.db: trajectory_meta, steps with step_payload protobufs and step_format, gen_metadata, trajectory_metadata_blob; user_version 1), " +
			"decoded with hopsesh's own partial schema of field numbers (agents/antigravity/pb), the summaries cache conversation_summaries.db (user_version 3; never its full-text index), " +
			"annotations/<id>.pbtxt titles, presence/<id>.lock locks (never taken where the machine can name their openers), `agy -r <id>` and --gemini_dir, GEMINI.md and AGENTS.md",
		Priority:    "high",
		Latest:      latest{From: "json", Ref: antigravityReleases, Field: ".latest.cli.version"},
		Installer:   "scripts/install-agy.sh",
		VersionArgv: []string{"agy", "--version"},
		Watch: watch{
			Docs: antigravityDocs("cli/conversations", "cli/commands/resume", "cli/commands/title", "changelog", "customization-discovery", "fork", "install", "cli/headless"),
			Grep: `conversation|conversations/|summar|annotation|pbtxt|presence|lock|step_format|trajectory|gemini_dir|\.gemini|antigravity-cli|resume|-r |title|subagent|fork|import|export|sqlite|database|install|manifest|GEMINI_API_KEY|modelProvider|deprecat|remov|rename|breaking`,
			Help: [][]string{{"agy", "--help"}, {"agy", "conversations", "--help"}, {"agy", "conversations", "list", "--help"}},
			// --gemini_dir, which the tests pass on every call, is hidden from the help.
			Relies: []string{"-r", "--conversation", "--resume", "-p", "--print", "--add-dir", "conversations", "list", "--limit", "--sort"},
			// The stand-in against the real agy (no turn, no sign-in), and the partial
			// schema's messages, field numbers, wire kinds and enum values, and the
			// databases' tables and columns, against the binary's own descriptors and
			// schema (read in memory, never written).
			Tests:  "TestRealAgyMatchesStandIn",
			Checks: [][]string{{"go", "run", "./internal/devtools/agydrift", "-agy", "{bin}/agy", "-snapshots", "{snapshots}"}},
			Formats: []format{
				{ID: "antigravity-conversation", What: "a conversation's database: its tables, its format (user_version, step_format), the steps' payloads and metadata, the model calls and the conversation's metadata", Fields: []string{"trajectory_meta", "steps", "step_format", "step_payload", "metadata", "gen_metadata", "trajectory_metadata_blob", "user_version"}, Readers: []string{"agents/antigravity/store.go", "agents/antigravity/preview.go", "agents/antigravity/capacity.go"}},
				{ID: "antigravity-steps", What: "the partial protobuf schema hopsesh keeps: the messages and field numbers it reads (prompts, replies, tool calls, usage, workspaces, context window), checked each week against the latest agy's own descriptors by agydrift", Fields: []string{"gemini_coder.Step", "CortexStepUserInput", "CortexStepPlannerResponse", "ChatToolCall", "ModelUsageStats", "CortexTrajectoryMetadata", "CortexStepGeneratorMetadata", "ContextWindowMetadata"}, Readers: []string{"agents/antigravity/pb/schema.go"}},
				{ID: "antigravity-enums", What: "the enum values hopsesh reads or writes: step types, statuses and sources, a conversation's trajectory type and source, and the summaries cache's run statuses (by name)", Fields: []string{"CortexStepType", "CortexStepStatus", "CortexStepSource", "CortexTrajectoryType", "CortexTrajectorySource", "CascadeRunStatus"}, Readers: []string{"agents/antigravity/pb/enums.go"}},
				{ID: "antigravity-summaries", What: "a store's summaries cache: titles, previews, folders, run status and subagents' parents", Fields: []string{"conversation_summaries", "conversation_parents", "parent_conversation_id", "nesting_depth", "workspace_uris", "last_modified_time", "CASCADE_RUN_STATUS_"}, Readers: []string{"agents/antigravity/store.go", "agents/antigravity/live.go"}},
				{ID: "antigravity-annotation", What: "a conversation's annotation, whose top-level title field hopsesh reads and sets", Fields: []string{"annotations", ".pbtxt", "title"}, Readers: []string{"agents/antigravity/store.go", "agents/antigravity/titles.go"}},
				{ID: "antigravity-presence", What: "the lock a program holds while it has a conversation open", Fields: []string{"presence", ".lock"}, Readers: []string{"agents/antigravity/store.go", "agents/antigravity/live.go"}},
			},
		},
		Floors: []floor{
			{Version: "1.5.0", Gates: "every conversation hopsesh reads from agy's stores (the conversation databases and the summaries cache)", Source: "agents/antigravity/antigravity.go"},
			{Version: "1.5.27", Gates: "hopsesh's hook set in hooks.json (protection and approval rules: deny and ask apply to every tool from 1.5.27)", Source: "agents/antigravity/hooks.go"},
		},
	},
	"grok": {
		Group: "local",
		Surface: "Grok Build desktop app's agent-host-daemon session store (~/.grok/agent-host-daemon/sessions/<id>/{session.sqlite,meta.json}) and daemon data.sqlite " +
			"(execConfig, subagentChild, sessionDeletePending, sessionCreateOwner), read and written via confined SQL; user hooks in ~/.cursor/hooks.json " +
			"(beforeSubmitPrompt, preToolUse); skills in ~/.cursor/skills; picker-cache.json public account keys; desktop bundle verification (product.json displayBrand grok-build) " +
			"and cursor://anysphere.cursor-deeplink/agent?id=<id> deep link",
		Priority:  "high",
		Tested:    "3.35.11",
		Latest:    latest{From: "json", Ref: grokDesktopUpdatesLinux, Field: ".productVersion"},
		Installer: "scripts/install-grok.sh",
		Watch: watch{
			Docs: grokDocs(
				"agents-window/help/getting-started/install",
				"agents-window/agent/overview",
				"agents-window/help/ai-features/side-chats",
				"agents-window/subagents",
				"agents-window/hooks",
				"agents-window/reference/third-party-hooks",
				"agents-window/skills",
				"agents-window/reference/deeplinks",
				"agents-window/configuration/worktrees",
				"whats-new",
				"overview",
				"features/sessions",
				"features/subagents",
				"features/hooks",
				"cli/reference",
				"cli/headless-scripting",
			),
			Feeds: []feed{
				{Kind: "feed", URL: "https://cursor.com/changelog/rss.xml"},
				{Kind: "markdown", URL: "https://docs.grok.com/build/agents-window/agent-sdk/changelog.md"},
			},
			Grep:   `grok-build|agent-host|agent-host-daemon|sessionManifest|listingProjection|latestRootBlobIdHex|ItemTable|cursorDiskKV|execConfig|sideChat|subagentChild|sessionDeletePending|sessionCreateOwner|beforeSubmitPrompt|preToolUse|additional_context|user_message|hooks\.json|picker-cache|deeplink|cursor-deeplink|displayBrand|session|resume|fork|worktree|subagent|deprecat|remov|rename|breaking`,
			Help:   [][]string{{"grok", "--help"}, {"grok", "sessions", "--help"}},
			Relies: []string{"--version", "-r", "--resume", "--fork", "--fork-session", "-s", "--session-id", "-p", "--add-dir", "--cwd", "sessions", "list", "agent-host"},
			Checks: [][]string{{"go", "run", "./internal/devtools/grokdrift", "-grok", "{bin}/grok", "-harness", "{bin}/agent-harness.cjs", "-manifest", "{bin}/harness-manifest.json", "-snapshots", "{snapshots}"}},
			Formats: []format{
				{ID: "grok-session-manifest", What: "session.sqlite ItemTable manifest and listingProjection + content-addressed cursorDiskKV blobs", Fields: []string{"agentHost:sessionManifest", "agentHost:listingProjection", "agentKv:blob:", "agentHost:prompt:", "agentHost:turns:", "latestRootBlobIdHex", "listHeads"}, Readers: []string{"agents/grok/store.go"}},
				{ID: "grok-session-meta", What: "sessions/<id>/meta.json sidecar", Fields: []string{"schemaVersion", "sessionId", "workspacePaths", "isArchived", "latestRootBlobIdHex"}, Readers: []string{"agents/grok/store.go"}},
				{ID: "grok-daemon-exec-config", What: "data.sqlite daemon metadata for workspace, subagent children, side-chat forks, and delete/create markers", Fields: []string{"agentHostDaemon:execConfig:", "agentHostDaemon:subagentChild:", "agentHostDaemon:sessionDeletePending:", "agentHostDaemon:sessionCreateOwner:", "sideChat"}, Readers: []string{"agents/grok/store.go"}},
				{ID: "grok-hooks", What: "user hooks.json contract for movement protection and approval rules", Fields: []string{"hooks.json", "beforeSubmitPrompt", "preToolUse", "additional_context", "user_message", "permission"}, Readers: []string{"agents/grok/hooks.go"}},
			},
		},
		Floors: []floor{
			{Version: "3.35.0", Gates: "reading/writing Grok Build agent-host-daemon session stores", Source: "agents/grok/grok.go"},
			{Version: "3.35.0", Gates: "Grok Build hooks.json protection and approval rules", Source: "agents/grok/hooks.go"},
		},
	},
}

// antigravityReleases lists every Antigravity release, with the latest of each product.
const antigravityReleases = "https://antigravity.google/api/releases.json"

func antigravityDocs(pages ...string) []string {
	return prefixed("https://antigravity.google/docs/", ".md", pages)
}

// review is how the drift check reviews a cloud a module declares (Spec.Clouds, which
// says what to watch). Latest and Package are for a cloud-only module's driver; a cloud
// an agent module drives takes them from the agent's watch list.
type review struct {
	Group   string
	Latest  latest
	Package string
}

// cloudReviews are the reviews of the clouds the modules declare. A declared cloud
// without one fails the tests.
var cloudReviews = map[string]review{
	"claude-cloud":  {Group: "anthropic-cloud"},
	"codex-cloud":   {Group: "openai-cloud"},
	"copilot-cloud": {Group: "third-party-cloud", Latest: latest{From: "github-release", Ref: "cli/cli"}},
	"jules":         {Group: "third-party-cloud", Latest: latest{From: "json", Ref: julesDiscovery, Field: ".revision"}, Package: "@google/jules"},
	// The Devin CLI installs from a download script, not a package.
	"devin": {Group: "third-party-cloud", Latest: latest{From: "json", Ref: devinOpenAPI, Field: ".info.version"}},
	"amp":   {Group: "third-party-cloud", Latest: latest{From: "npm", Ref: "@sourcegraph/amp"}, Package: "@sourcegraph/amp"},
}

// apps are the agents' desktop apps and the runtimes they bundle: hopsesh finds them,
// reads their sign-ins and opens sessions in them by URL. No package prints their help,
// so they are watched through their release feeds, docs and URL schemes.
var apps = []target{
	{
		ID: "claude-desktop", Name: "Claude desktop", Kind: "app", Group: "local", Vendor: "Anthropic",
		Surface: "the Claude desktop app (bundle com.anthropic.claudefordesktop, its public version), its own Claude Code under Application Support/Claude/claude-code/<version>/ " +
			"(CLAUDE_CODE_ENTRYPOINT=claude-desktop), its signed-in account (config.json lastKnownAccountUuid, claude-code-sessions/<account>/<org>/), " +
			"claude://resume?session=<id>, the route that focuses a session Desktop already runs, " +
			"and Remote Control there: Desktop's per-session switch and its \"Connect new sessions to Remote Control\" setting, which hopsesh can't drive and which leave a session handed over by `claude --desktop` off (hopsesh checks the live registry after opening and points to the switch)",
		Priority: "high",
		Latest:   latest{From: "json", Ref: "https://downloads.claude.ai/releases/darwin/universal/RELEASES.json", Field: ".currentRelease"},
		Floors: []floor{
			{Version: "2.19675.1", Gates: "focusing a session Desktop already runs through claude://resume?session=<id> (older builds can duplicate the chat)", Source: "agents/claude/desktop.go"},
		},
		Watch: watch{
			Docs:   claudeDocs("desktop", "desktop-quickstart", "desktop-linux", "deep-links", "remote-control"),
			Feeds:  []feed{{Kind: "markdown", URL: claudeChangelog}},
			Grep:   `desktop|Desktop|claude://|claude-cli://|deep.link|url scheme|protocol|resume|entrypoint|claude-code-sessions|lastKnownAccount|bundle|Code tab|remote.control|Remote Control|connect new sessions|deprecat|remov|rename|breaking`,
			Issues: []string{"anthropics/claude-code#80773"},
			Formats: []format{
				{ID: "claude-desktop-identity", What: "Desktop's config.json and its Code sessions folder: the account it is signed in to, ids only", Fields: []string{"lastKnownAccountUuid", "claude-code-sessions"}, Readers: []string{"agents/claude/desktop.go", "agents/claude/account.go"}},
				{ID: "claude-desktop-runtime", What: "the bundle, its version and the Claude Code it runs (Application Support/Claude/claude-code/<version>/)", Fields: []string{"claudefordesktop", "CFBundleShortVersionString", "Application Support", "claude-code", "CLAUDE_CODE_ENTRYPOINT"}, Readers: []string{"agents/claude/desktop.go", "agents/claude/account.go"}},
				{ID: "claude-desktop-link", What: "the URL that focuses a running Desktop session", Fields: []string{"claude://resume", "session="}, Readers: []string{"agents/claude/claude.go"}},
			},
		},
	},
	{
		ID: "opencode-desktop", Name: "OpenCode desktop", Kind: "app", Group: "local", Vendor: "Anomaly",
		Surface: "OpenCode desktop (Electron, bundle ai.opencode.desktop, /Applications/OpenCode.app), which shares the CLI's database and background service: " +
			"its version (Info.plist), the CLI it bundles at Contents/Resources/opencode-cli with opencode-cli.version and the CLIs it stages under " +
			"Application Support/ai.opencode.desktop/cli/<version>-<arch>/opencode-cli, which hopsesh picks to resume a session with the running service's version, " +
			"its process names (OpenCode, OpenCode Helper…) for presence, and its opencode:// scheme, which hopsesh only detects (no session link exists)",
		Priority: "high",
		Latest:   latest{From: "none"},
		Watch: watch{
			Docs:  prefixed("https://raw.githubusercontent.com/anomalyco/opencode/dev/services/site/src/docs/content/", ".mdx", []string{"index", "troubleshooting"}),
			Feeds: []feed{{Kind: "releases", Repo: "anomalyco/opencode", Tag: "v"}},
			Grep:  `desktop|Desktop|electron|opencode-cli|opencode://|deep.link|bundle|ai\.opencode|Application Support|stag|service|mismatch|replace|deprecat|remov|rename|breaking`,
			Code: &code{Repo: "anomalyco/opencode", Paths: []string{"packages/desktop/src/main", "packages/desktop/src/renderer/startup/deep-links.ts"},
				Canaries: []string{"opencode-cli", "ai.opencode.desktop", "opencode-cli.version", "mismatch"}},
			Formats: []format{
				{ID: "opencode-desktop-bundle", What: "the app bundle: its identifier and version, and the CLI it bundles with that CLI's version", Fields: []string{"ai.opencode.desktop", "CFBundleShortVersionString", "opencode-cli.version", "opencode-cli"}, Readers: []string{"agents/opencode/opencode.go", "agents/opencode/service.go", "agents/opencode/paths.go"}},
				{ID: "opencode-desktop-staged", What: "the CLIs the app stages, one folder per version and architecture", Fields: []string{"Application Support", "ai.opencode.desktop", "cli"}, Readers: []string{"agents/opencode/paths.go"}},
				{ID: "opencode-desktop-process", What: "the app's processes, which presence counts as OpenCode desktop (its staged CLI's service is never a session's host)", Fields: []string{"OpenCode", "OpenCode Helper", "opencode-cli"}, Readers: []string{"internal/core/presence/presence.go"}},
			},
		},
	},
	{
		ID: "codex-desktop", Name: "Codex app (ChatGPT desktop)", Kind: "app", Group: "local", Vendor: "OpenAI",
		Surface: "the ChatGPT desktop app's Codex (bundle com.openai.codex, ChatGPT.app or Codex.app), the runtime it bundles at Contents/Resources/codex-cli/bin/codex " +
			"with codex-package.json's version (used when no Codex CLI is installed; HOPSESH_APP_RUNTIMES=off in tests), and codex://threads/<uuid> for opening a thread",
		Priority: "high",
		Latest:   latest{From: "feed", Ref: codexAppcast},
		Watch: watch{
			Docs:  codexDocs("app", "reference/commands", "reference/settings", "windows/windows-app", "enterprise/manage-app-updates", "remote-connections"),
			Feeds: []feed{{Kind: "feed", URL: codexAppcast}},
			Grep:  `desktop|codex://|deep.link|url scheme|threads/|bundle|codex-cli|codex-package|runtime|com\.openai\.codex|ChatGPT\.app|deprecat|remov|rename|breaking`,
			Formats: []format{
				{ID: "codex-app-bundle", What: "the app bundle and the Codex it bundles: its identifier, codex-package.json's version and entrypoint", Fields: []string{"com.openai.codex", "codex-cli", "codex-package.json", "version", "entrypoint"}, Readers: []string{"agents/codex/desktop.go"}},
				{ID: "codex-app-link", What: "the URL that opens a thread in the app", Fields: []string{"codex://threads/"}, Readers: []string{"agents/codex/desktop.go"}},
			},
		},
	},
	{
		ID: "antigravity-desktop", Name: "Antigravity desktop", Kind: "app", Group: "local", Vendor: "Google",
		Surface: "the Antigravity desktop app (bundle com.google.antigravity, /Applications/Antigravity.app): its version (Info.plist), and its own store of conversations " +
			"in ~/.gemini/antigravity, which hopsesh lists, previews and moves; it does not open them in the app: the app's antigravity:// links (2.40) open its home with a prompt " +
			"(open?prompt=), a plugin page or a sign-in's return, none a given conversation (V9), so a link that opens one is what to look for",
		Priority: "high",
		Latest:   latest{From: "json", Ref: antigravityReleases, Field: ".latest.hub.version"},
		Floors: []floor{
			{Version: "2.40.0", Gates: "reading the app's conversations when agy is older than 1.5 or missing", Source: "agents/antigravity/antigravity.go"},
		},
		Watch: watch{
			Docs: antigravityDocs("overview", "features", "changelog"),
			Grep: `desktop|app|conversation|bundle|com\.google\.antigravity|antigravity://|deep.link|deeplink|url scheme|open\?prompt|\.gemini|store|deprecat|remov|rename|breaking`,
			Formats: []format{
				{ID: "antigravity-desktop-link", What: "the app's URL scheme (CFBundleURLSchemes antigravity): its links open the home with a prompt, a plugin page or a sign-in's return; none opens a given conversation, so hopsesh says to open an app conversation there", Fields: []string{"antigravity", "CFBundleURLSchemes", "open?prompt"}, Readers: []string{"agents/antigravity/antigravity.go", "agents/antigravity/spec.go"}},
				{ID: "antigravity-desktop-bundle", What: "the app bundle: its identifier and version", Fields: []string{"com.google.antigravity", "CFBundleShortVersionString"}, Readers: []string{"agents/antigravity/antigravity.go"}},
				{ID: "antigravity-desktop-process", What: "the app's processes, which presence counts as the Antigravity app, and its language server, which holds the app's conversations open (language_server --subclient_type hub --app_data_dir antigravity, in the bundle's Resources/bin)", Fields: []string{"Antigravity", "Antigravity Helper", "language_server", "--subclient_type", "--app_data_dir"}, Readers: []string{"internal/core/presence/presence.go", "agents/antigravity/live.go"}},
			},
		},
	},
	{
		ID: "grok-desktop", Name: "Grok Build desktop", Kind: "app", Group: "local", Vendor: "xAI",
		Surface:  "the Grok Build desktop app (/Applications/Grok Build.app, verified via product.json displayBrand=grok-build), its daemon process grok-agents, and its cursor://anysphere.cursor-deeplink/agent?id=<id> URL scheme",
		Priority: "high",
		Latest:   latest{From: "json", Ref: grokDesktopUpdatesDarwin, Field: ".name"},
		Watch: watch{
			Docs: grokDocs(
				"agents-window/help/getting-started/install",
				"agents-window/agent/overview",
				"agents-window/help/ai-features/side-chats",
				"agents-window/subagents",
				"agents-window/hooks",
				"agents-window/reference/deeplinks",
				"agents-window/configuration/worktrees",
			),
			Feeds: []feed{{Kind: "feed", URL: "https://cursor.com/changelog/rss.xml"}},
			Grep:  `Grok Build|grok-build|grok-agents|displayBrand|cursor-deeplink|agent\?id=|desktop|deep.link|bundle|deprecat|remov|rename|breaking`,
			Formats: []format{
				{ID: "grok-desktop-bundle", What: "the app bundle verified by Info.plist bundle ID and product.json displayBrand", Fields: []string{"com.todesktop.230313mzl4w4u92", "CFBundleShortVersionString", "displayBrand", "grok-build"}, Readers: []string{"agents/grok/desktop.go"}},
				{ID: "grok-desktop-link", What: "the URL scheme that opens an exact local session in Grok Build's Agents window", Fields: []string{"cursor://anysphere.cursor-deeplink/agent?id="}, Readers: []string{"agents/grok/desktop.go"}},
				{ID: "grok-desktop-process", What: "the app and daemon processes counted as Grok Build desktop", Fields: []string{"Grok Build", "grok-agents"}, Readers: []string{"internal/core/presence/presence.go"}},
			},
		},
	},
}

// clouds are the vendor clouds and standards no module reaches yet, in review order;
// they are watched so the cloud design learns of changes before it is built.
var clouds = []target{
	{
		ID: "wails-desktop", Name: "Wails desktop shell", Kind: "standard", Group: "local", Vendor: "Wails",
		Surface: "native tray, popup, activation, login startup and window lifecycle", Priority: "high",
		Tested: "v3.0.0-beta.27", Latest: latest{From: "none"},
		Watch: watch{
			Docs:  []string{"https://raw.githubusercontent.com/wailsapp/wails/master/v3/README.md"},
			Feeds: []feed{{Kind: "releases", Repo: "wailsapp/wails"}},
			Grep:  `tray|StatusNotifier|activation|autostart|focus|taskbar|window|shutdown`,
			Code:  &code{Repo: "wailsapp/wails", Paths: []string{"v3/pkg/application"}, Canaries: []string{"RegisterStatusNotifierItem", "TaskbarCreated", "HideOnFocusLost", "EnableWithOptions"}},
		},
	},
	{
		ID: "cursor", Name: "Cursor cloud agents", Kind: "cloud", Group: "third-party-cloud", Vendor: "Anysphere",
		Surface:  "the cloud-agent API (docs only; no plan to drive it yet)",
		Priority: "low",
		Latest:   latest{From: "none"},
		Watch: watch{
			Docs:  []string{"https://cursor.com/docs/cloud-agent.md", "https://cursor.com/docs/cloud-agent/api/endpoints.md", "https://cursor.com/docs/cloud-agent/api/v0.md"},
			Feeds: []feed{{Kind: "feed", URL: "https://cursor.com/changelog/rss.xml"}},
			Grep:  `cloud agent|background agent|api|conversation|handoff|deprecat`,
		},
	},
	{
		ID: "acp", Name: "Agent Client Protocol and trajectories", Kind: "standard", Group: "third-party-cloud", Vendor: "community",
		Surface:  "session interchange standards hopsesh may adopt (docs only)",
		Priority: "low",
		Latest:   latest{From: "none"},
		Watch: watch{
			Docs: []string{"https://agentclientprotocol.com/llms.txt", "https://agentclientprotocol.com/get-started/agents.md",
				"https://raw.githubusercontent.com/letta-ai/trajectory/main/README.md"},
			Grep: `session|load|resume|fork|trajectory|RFD`,
		},
	},
}

const (
	claudeChangelog          = "https://raw.githubusercontent.com/anthropics/claude-code/main/CHANGELOG.md"
	codexAppcast             = "https://persistent.oaistatic.com/codex-app-prod/appcast.xml"
	grokDesktopUpdatesLinux  = "https://api2.cursor.sh/updates/api/update/linux-x64/cursor/0.0.0/0000000000000000000000000000000000000000000000000000000000000000/stable"
	grokDesktopUpdatesDarwin = "https://api2.cursor.sh/updates/api/update/darwin-arm64/cursor/0.0.0/0000000000000000000000000000000000000000000000000000000000000000/stable"
	julesDiscovery           = "https://jules.googleapis.com/$discovery/rest?version=v1alpha"
	devinOpenAPI             = "https://docs.devin.ai/v3-openapi.json"
)

func grokDocs(pages ...string) []string {
	return prefixed("https://docs.grok.com/build/", ".md", pages)
}

func claudeDocs(pages ...string) []string {
	return prefixed("https://code.claude.com/docs/en/", ".md", pages)
}

func codexDocs(pages ...string) []string {
	return prefixed("https://learn.chatgpt.com/docs/", ".md", pages)
}

func prefixed(pre, suf string, pages []string) []string {
	out := make([]string, len(pages))
	for i, p := range pages {
		out[i] = pre + p + suf
	}
	return out
}

// buildTargets returns the agents, from their modules, then the clouds the modules
// declare, then the other clouds. Tested comes from the driving module's newest fixture
// folder.
func buildTargets(mods []module) ([]target, error) {
	tested := map[string]string{}
	var out []target
	for _, m := range mods {
		if m.cloudOnly() {
			continue // no agent here: its clouds are its targets
		}
		t, ok := agentWatch[m.ID]
		if !ok {
			return nil, fmt.Errorf("module %s has no drift watch list in internal/devtools/driftmanifest/targets.go", m.ID)
		}
		t.ID, t.Name, t.Kind, t.Vendor, t.Module = string(m.ID), m.Name, "agent", m.Vendor, string(m.ID)
		t.Tested = newest(m.Fixtures)
		if len(m.Binaries) > 0 {
			t.VersionArgv = append([]string{m.Binaries[0].Name}, m.Binaries[0].VersionArgs...)
		}
		tested[t.ID] = t.Tested
		out = append(out, t)
	}
	out = append(out, apps...)
	for _, m := range mods {
		for _, c := range m.clouds {
			t, err := declaredCloud(m, c)
			if err != nil {
				return nil, err
			}
			out = append(out, t)
		}
	}
	for _, c := range clouds {
		if c.Module != "" {
			v, ok := tested[c.Module]
			if !ok {
				return nil, fmt.Errorf("cloud %s is driven by module %s, which is not compiled in", c.ID, c.Module)
			}
			c.Tested = v
		}
		out = append(out, c)
	}
	for i := range out {
		out[i].Baseline = baseline(out[i])
	}
	return out, nil
}

// baseline is the highest of the tested version and the floors, or "" with neither.
func baseline(t target) string {
	var vs []string
	for _, v := range append([]string{t.Tested}, floorVersions(t)...) {
		if v != "" {
			vs = append(vs, v)
		}
	}
	return newest(vs)
}

func floorVersions(t target) []string {
	out := make([]string, len(t.Floors))
	for i, f := range t.Floors {
		out[i] = f.Version
	}
	return out
}

// declaredCloud is the target for a cloud a module declares. When the module's agent
// drives it, the latest version and the package come from the agent's own watch list; a
// cloud-only module's driver has them in its review.
func declaredCloud(m module, c agent.Cloud) (target, error) {
	rv, ok := cloudReviews[c.Name]
	if !ok {
		return target{}, fmt.Errorf("cloud %s (module %s) has no review in internal/devtools/driftmanifest/targets.go", c.Name, m.ID)
	}
	w := c.Watch
	t := target{
		ID: c.Name, Name: c.Title, Kind: "cloud", Group: rv.Group, Vendor: m.Vendor, Surface: w.Surface, Priority: "high",
		Module: string(m.ID), Tested: newest(m.Fixtures),
		Watch: watch{Docs: w.Docs, Grep: w.Grep, Help: w.Help, Relies: w.Relies, Issues: w.Issues, Searches: w.Searches},
	}
	switch {
	case m.cloudOnly():
		if rv.Latest.From == "" {
			return target{}, fmt.Errorf("cloud %s is driven by %s: give its review a latest-version source", c.Name, c.Driver)
		}
		t.Latest, t.Package = rv.Latest, rv.Package
		for _, b := range m.Binaries {
			if b.Name == c.Driver {
				t.VersionArgv = append([]string{b.Name}, b.VersionArgs...)
			}
		}
	case len(m.Binaries) == 0 || c.Driver != m.Binaries[0].Name:
		return target{}, fmt.Errorf("cloud %s is driven by %s, not by %s's agent: give it a latest-version source", c.Name, c.Driver, m.ID)
	default:
		a := agentWatch[m.ID]
		t.Latest, t.Package = a.Latest, a.Package
	}
	for _, f := range w.Feeds {
		t.Watch.Feeds = append(t.Watch.Feeds, feed{Kind: string(f.Kind), URL: f.URL, Repo: f.Repo, Tag: f.Tag})
	}
	if w.Code != nil {
		t.Watch.Code = &code{Repo: w.Code.Repo, Paths: w.Code.Paths, Canaries: w.Code.Canaries}
	}
	return t, nil
}

// newest is the highest of dotted numeric versions ("0.153.2" beats "0.99.0").
func newest(versions []string) string {
	best := ""
	for _, v := range versions {
		if best == "" || versionLess(best, v) {
			best = v
		}
	}
	return best
}

func versionLess(a, b string) bool {
	if c, ok := agent.CompareVersions(a, b); ok {
		return c < 0
	}
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < len(as) && i < len(bs); i++ {
		x, errx := strconv.Atoi(as[i])
		y, erry := strconv.Atoi(bs[i])
		if errx != nil || erry != nil {
			if as[i] != bs[i] {
				return as[i] < bs[i]
			}
			continue
		}
		if x != y {
			return x < y
		}
	}
	return len(as) < len(bs)
}
