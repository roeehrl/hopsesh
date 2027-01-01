# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/).

## Unreleased

## [0.12.4] - 2027-01-01

### Fixed

- **A session that ends in a long run of agent work keeps its recent context.** When a session
  continued in another agent had more work after the last request than fits, hopsesh left all
  of that work out: the other agent started with a short extract (a few thousand tokens of a
  budget of hundreds of thousands) and the archive. It now keeps the newest part of the run, as
  much as fits, after the request it answers.

## [0.12.3] - 2027-01-01

### Fixed

- **Long sessions move, whatever their size.** An Antigravity conversation with more than
  128 MiB of rows could not be continued in another agent ("the conversation is larger than
  hopsesh moves at once"). Most of such a conversation is what each model call was sent, which
  its history does not need: hopsesh reads only the history now. OpenCode and Grok Build
  sessions had the same fixed limit. What is left is the limits in Settings › History, and
  their defaults hold much longer sessions: 1 GiB to read a transcript (256 MiB before),
  128 MiB for one record (32), 2 GiB for the archive (256 MiB) and for a file (1 GiB), and
  256 MiB for the movement ledger (64). A limit that is reached names its setting.
- **`hopsesh serve` and the app stay quiet beside many or growing sessions.** Three faults
  together could keep a core busy without an end: every file in a folder someone keeps among
  Claude Code's sessions was watched (22,000 in one case); what was worked out about a
  session was kept again for each message added to it, up to gigabytes; and with that much in
  use, a fixed memory limit kept Go collecting garbage without a break.
- **A Claude Code session used in two windows moves.** Its transcript can hold a message long
  before the one it answers, and hopsesh refused it ("forward parent reference"). So it did
  when a subagent's messages were saved a little out of order.
- **A Codex thread that went back to an earlier message is one session.** Codex 0.178 and later
  keep such a thread in several files. hopsesh listed it once for each, asked which one was
  meant, and could not read the later ones. They travel together now; one thing is refused:
  a second copy under a new id, which could not find its own beginning.
- **Commits that were not pushed come along after a connection error.** Fetching them from the
  other machine is tried again, and when it fails for good, the move says why.
- **An Antigravity conversation moved from macOS or Linux to Windows keeps its folder.**
  hopsesh wrote the folder's address in a form that is not one (`file://D:\app` for
  `file:///D:/app`), so the conversation had no folder there, and named the wrong one once it
  was moved back. Copies made before are read right too.

## [0.12.2] - 2026-12-27

### Fixed

- **A session with many sub-sessions moves to Codex whole.** hopsesh worked out how much the
  destination can take again before each session it wrote, from the agent's newest sessions.
  After a few writes those were its own, which say nothing about the model, so a later
  sub-session was refused for a window of 64,000 tokens and the whole move was rolled back.
  The limit is now worked out once, before anything is written, for every agent.
- **A move made after a large one is not shortened needlessly.** Sessions hopsesh wrote no
  longer hide the window of the model that Codex or Claude Code uses.
- **An unrelated settings change no longer stops a move.** Codex and Claude Code write to
  their settings files while they are used, and a move planned before that failed with
  "destination capacity changed since planning". Only a change of the model or its window
  does that now, before anything is written.
- The message about a conversation that does not fit is in plain words.

## [0.12.1] - 2026-12-27

### Fixed

- **Antigravity sessions on a Windows machine can be pulled.** hopsesh had no way to read a
  database on another machine that runs Windows, so its Antigravity conversations were left
  out of the list without a word and a pull said "session not found". hopsesh on the
  Windows machine now reads them for the other one, read only (update hopsesh on both). A
  machine whose Antigravity conversations cannot be read now says why. OpenCode sessions on
  Windows are read the same way, which is faster than through OpenCode's own commands.
- **The macOS app no longer hangs now and then when it quits.** It could be updating its View
  menu at that moment, and the two waited for each other.

## [0.12.0] - 2026-12-26

### Added

- **An MCP server: `hopsesh mcp`.** Every hopsesh command is now a Model Context Protocol
  tool an agent can call: one tool per command (`hopsesh_ls`, `hopsesh_plan`,
  `hopsesh_pull`, …), a command with sub-commands taking an `action`, the flags as
  parameters and the command's JSON as the answer. Everything the command line does, the
  tools do, and a test fails when a command or flag is added without its tool. Reading runs
  at once; anything that changes something asks you first, through the agent's own
  question where it can show one, otherwise the agent shows the plan and calls again after
  your yes. A command that needs you at a terminal (`hosts setup-key`, a password, a
  sign-in) opens in a window of your terminal app, so a password never passes through the
  agent. It runs on standard input and output and needs neither the app nor
  `hopsesh serve`.
- **An agent shows its work in the app's window.** With the hopsesh app open, an agent
  connected through `hopsesh mcp` brings the window to what it did: the session it moved,
  the change in Activity, a settings page. It works through the tools and never operates
  the window; it never brings the app to the front, opens a window or moves one you are
  typing in or have a dialog open in. A bar in the window names the agent, and "What it
  did" lists everything it asked of the window. New tools: `hopsesh_gui` (the screens and
  what the window shows), `hopsesh_gui_show`, `hopsesh_gui_state` and `hopsesh_open_gui`.
- **An agent's read includes the Terminal.** `hopsesh_gui_state` with `content` now also
  returns the rows on the screen of the hopsesh Terminal tab in front (not its scrollback).
- **An agent marks the window and reads it.** `hopsesh_gui_mark` draws over the app's
  window to point at the agent's work: a pointer with its name, an outline, a circle, a
  highlight, an underline, an arrow, a note, numbered steps, a freehand stroke. Marks take
  no input, are never saved, and go with Esc, another screen, their time, or "Clear marks"
  in the bar. `hopsesh_gui_state` can also return the controls on the screen and its
  text; a password field's content is never returned.
- **An agent's work shows itself.** Activity lists what agents' tools are doing now and
  what they just finished ("Agents at work"), with who started it and why a failure
  failed; the sessions and changes it made appear without a refresh. Each changing tool's
  answer says where its result is seen, so the agent shows it and points at it. With the
  app in the background, the Dock icon shows that work runs and a notification says when
  a result is ready; the app is never brought forward.
- **You choose how much an agent shows**: nothing, results, checkpoints (the default) or
  every step, in Settings › General and in the agent's bar (`agent_showing` in
  `config.toml`).
- **Links to a screen.** `hopsesh://show/<screen>?…` opens the app on a screen, for example
  `hopsesh://show/settings?tab=machines&machine=here`. A link only navigates.
- **`hopsesh mcp install` adds the MCP server to your agents.** It writes one entry into
  the MCP settings of Claude Code (every account folder), Codex and Grok Build, leaving the
  rest of each file as it is with a backup beside it, and runs OpenCode's and Antigravity's
  own `mcp add` command for those two. `hopsesh mcp status` shows where it is installed and
  `hopsesh mcp remove` takes it out. An entry named `hopsesh` that starts something else is
  left alone unless you pass `--force`.
- **The app installs the MCP server too.** Settings › Machines › This Mac shows where
  hopsesh's MCP server is in each agent's MCP settings, with Install, Update and Remove.
- **MCP terminal steps open in the app when it runs.** What the MCP server needs you at a
  terminal for (a password, a sign-in, a hand-off's step) opens as a tab in the hopsesh
  app's Terminal when the app is running and set to open things there, and in your
  terminal app otherwise.
- **The skill uses the MCP tools first.** An agent with the hopsesh skill now uses the MCP
  tools when it has them, offers once to install them when it does not, and falls back to
  the command line if you decline or a tool fails.
- **`hopsesh ls --since` shows only recently active sessions.** `--since 48h` or `--since 7d`
  keeps sessions whose last activity falls inside the window; a session with no known
  activity is left out.
- **`doctor` reports whether the Tailscale CLI is available.** It shows the Tailscale version
  when the CLI runs, and says machines come from `~/.ssh/config` only when it is not
  installed. A missing or non-executable CLI path counts as not installed, not as an unknown
  version.
- **The skill teaches cleanup.** The hopsesh skill's main page now has a "Clean up old
  copies" section, covering the plan, the archive and its undo, and what is skipped, and its
  description names that use, so an agent asked to clean up old copies picks it up. Before,
  cleanup was only in its reference page. The reference also covers copies whose transcript
  was deleted.
- **Cleanup handles copies whose transcript was deleted, and is in the app.** Claude Desktop
  deletes a session's transcript and leaves hopsesh's lineage files beside it; such a copy
  dropped out of every listing, so `hopsesh cleanup` neither offered its files nor found the
  originals it came from. Cleanup now reads the lineage left behind: the files of a deleted
  copy are offered with the family's other copies (archived, undoable), and naming the
  deleted copy, or an original that moved on to it, plans after it. Nothing continues that
  conversation any more, so its other copies need `--force`, and the deleted copy's files
  stay while any copy they name is left, so it can still be named. The app gains **⋯ → Clean
  up old copies…**, which shows the same plan and archives what you confirm (a box takes the
  copies that need force); Activity undoes it.
- **`--restart-app`** for `pull` and `plan`: when an agent's desktop app on this machine has
  the session, a sub-session or a fork open (Antigravity on a Mac, and an
  `agy remote-control serve` that holds it), hopsesh quits the app gracefully, waits for it to
  go (bounded; nothing is transferred if it does not), plans again, transfers, and opens the
  app again, also when the transfer fails. Agent modules plug in through
  `agent.AppRestarter`.
- **`hopsesh cleanup <session>`: archive or delete the old copies of a session you continue
  elsewhere.** Name the copy you continue (or any copy: one that moved on is followed to where
  it went). hopsesh finds the other copies of that conversation family on this machine and the
  machines you allowed, in every agent (older Claude Code, Codex, OpenCode and Grok Build
  copies, Antigravity originals in the app and agy), with their sub-sessions, subagents and
  forks, and the leftovers of pulls of it that never finished, and shows a plan first
  (`--dry-run`, `--json`). Only copies the one you continue grows from are offered; a newer
  copy and the copy you continue are never touched, and copies open in their agent or its
  desktop app are refused even with `--force`. Copies with work the active copy lacks, on a
  separate branch, or unblocked after the move need `--force`. Archiving is the default and
  undoable (`hopsesh undo <journal>`): on this machine into hopsesh's journal (database
  sessions through the agent's own backup), elsewhere beside the files; `--delete` removes
  them for good. The active copy's lineage retires the removed copies, so nothing offers to
  return to them, and their movement blocks and notices are cleared. A failed pull's
  leftovers are removed by undoing its journal. Paths outside the agent's folders, on another
  mounted volume, or under a device mount (Xcode's CoreDevice/DeviceFS) are never touched.

### Changed

- **`ls --json` and `show --json` no longer list every lineage revision.** Each entry's
  `lineage` keeps its family, branches, replicas and hops and now counts what it leaves out
  (`revisionCount`, `stateCount`, `latestRevision`); the `revisions` and `states` lists,
  which grow with every message (one `ls --tree --with-forks --json` reached 167 MB), come
  back with the new `--lineage` flag. The app reads lineage directly and is unaffected.
- **A session tree's plan prints each sub-session's conversion report once.** `plan --json`
  (and `pull --json`) repeated every node's report in `graph.report.perNode`; it is now only
  on its node (`graph.nodes[].report`), and `graph.report` keeps the totals. A 142-node plan
  went from 279 KB to 188 KB.
- A sub-session or fork that a desktop app only has loaded, idle, no longer blocks a tree
  transfer: it moves as it is now, with a warning (the transfer never writes the source copy).
  One that is working, of unknown state, or also open in a terminal still blocks, and the plan
  points at `--restart-app` when that would free it.
- `--stop-local` also quits open sub-sessions on this machine that the agent can stop.
- **The terminal UI's `/` filter also matches branch names.** Typing a branch such as
  `feat/checkout` shows the sessions whose checkout is on it.

### Fixed

- **`hopsesh serve` stays light while another program watches the session list.** Each read
  of another machine left a finished `ssh` process behind until the service ended; it is
  now cleaned up. A watch no longer starts every agent program for its version on each
  read, and rests after a read in proportion to how long it took, so many sessions or a
  busy machine no longer keep it reading without a break.
- **A move is no longer refused because "account … changed" when nothing about it did.** A
  hopsesh run inside a session of an added account folder and the app each saved their own
  default folder over the other's, and a plan made meanwhile was refused. Such a session's
  folder is now the default for that run only, and a plan is refused only when the
  account's name, folder or sign-in changed, not for a new tag or default. A run inside
  such a session also no longer records the default Claude Code account as signed out, and
  a `<folder>.lock` beside an account folder is not taken for an account.
- **Remote Control for every session: off stays off.** Turning it off now writes
  `remoteControlAtStartup: false` in each Claude Code folder's settings instead of removing
  the key. Claude Code reads a missing key as *default* (its `/config` toggle is now on, off
  or default), which follows the organization's admin default and may turn auto-connect on.
  The Machines page shows each folder as on, off or not set; a folder an earlier hopsesh
  turned off shows as not set until you switch it off again.
- **Codex cloud with Codex 0.175 and newer.** Codex 0.175 removed `codex cloud` (exec,
  list, status, diff, apply) and `codex apply`, which broke every Codex cloud hand-off,
  listing and bring-back. With Codex 0.175 or newer, a hand-off now starts a Codex cloud
  thread with `codex exec --cloud --env <environment>`, naming the branch to check out in the
  briefing; a starting diff and extra attempts are refused, since that command has neither.
  Codex no longer has a command that lists cloud threads or prints their diff, so hopsesh
  lists the threads it started (in an unknown state) and refuses to bring one back, saying
  what was removed and what to do instead; the cloud test says so too. Codex before 0.175
  works as before. (#172)
- **Session trees with removed worktrees.** A tree transfer no longer stops halfway when a
  finished subagent ran in a worktree that has since been deleted. `plan` now checks every
  child's working directory: finished subagents whose folder is gone are skipped with a
  warning naming each (id and path), other sub-sessions in that state block the plan, and a
  root session whose own folder is gone on the same machine is a blocker. The new
  `--include-missing-cwd` flag brings such children anyway, working in the root session's
  folder.
- **A failed continuation no longer leaves half a session tree behind.** When a pull into
  another agent (`--in`, including `--with-children`/`--with-forks` trees) fails part way,
  hopsesh now rolls back everything it wrote (sessions, archives, receipts, folders) from
  its journal, as moves already did, and says so. If the rollback cannot finish, the error
  lists what is left and prints the exact `hopsesh undo <journal>` command, which then
  undoes only what remains. Files that were there before the pull are never touched. (A
  `--via import` keeps the session the agent's importer made, to inspect, and an interrupted
  single-session write stays recoverable with `--operation-id`; both print the undo command.)
- **Interrupted transfers are reported.** A transfer killed part way (or whose rollback
  failed) is now listed by `hopsesh doctor` and noted before the next `hopsesh pull`, with
  its `hopsesh undo` command.
- A transfer blocked by an open sub-session told you to "pass --fork", an option `pull`
  and `plan` no longer have. It now says to close it or pass `--skip-live`, and a test
  checks that every flag the planner's texts suggest exists on `plan` and `pull`.
- **`--keep-both` no longer leaves "receipt would replace another branch" warnings.** When a
  session moved earlier had its history change and was then moved again with `--keep-both`,
  the move went ahead as a separate conversation but the source's lineage acknowledgement
  (for the root and each fork) stayed pending, because the new branch differed from the one
  the earlier move recorded. A receipt whose branch grows from the session's current branch
  is now recorded as an additional branch; one made before the session was acknowledged
  further along keeps the newer branch and adds its records. `hopsesh lineage retry
  <journal-id>` resolves receipts left pending by earlier versions. A true conflict (branches
  that do not grow from one another) now says so and names the command:
  `hopsesh lineage retry <journal-id> --skip-conflicts` drops such receipts without writing.
  `lineage retry` also takes `--json`.
- **A Claude Code session that changes working folder keeps its lineage.** Claude Code moves
  the transcript to the new folder's project and left hopsesh's `.hopsesh.json` and
  `.hopsesh-tree.json` behind, so the session lost its family, its departure notice and its
  old-copy cleanup. The scan now moves them after the transcript, journaled and undoable,
  only when they name that session and nothing is in the way; the movement notice hook reads
  them where they were until then, `hopsesh doctor` lists any it cannot place, and
  `hopsesh cd` moves the tree file along with the lineage.

## [0.11.0] - 2026-12-20

xAI's **Grok Build** desktop app joins Claude Code, Codex, OpenCode, and Antigravity as an
experimental fifth local agent, and plan sheets now show a cancellable progress bar with
cleaner busy status labels.

### Added

- **Grok Build desktop app, experimental.** Full local session discovery, preview, rename,
  live open-session detection, account detection, desktop deep-link opening, native moves,
  cross-agent continuations, session-tree/fork transfers, old-copy cleanup, and movement
  protection:
  - **Discovery & desktop integration:** detects `/Applications/Grok Build.app` (`3.35.x`+)
    via `Info.plist` and `product.json` (`displayBrand: "grok-build"`) so vanilla Cursor is
    never misidentified, reads `picker-cache.json` public account keys, strips `<user_query>`
    wrappers in previews, detects open sessions via write descriptors on `session.sqlite`,
    `-wal`, and `-shm` (without locking live databases), and opens conversations directly in
    Grok Build via `cursor://anysphere.cursor-deeplink/agent?id=<id>`.
  - **Native moves & redaction:** transports `~/.grok/agent-host-daemon/sessions/<id>/`
    (`session.sqlite`, `meta.json`), companion project transcripts, and shared notes with
    confined SQL access, bottom-up content-addressed SHA-256 Merkle re-hashing on path
    rewrites and ID remaps, and `--redact` secret masking; integrates with `Delete old copy…`
    and `undo` (removing child subagent databases bottom-up).
  - **Cross-agent continuations & session graphs:** bi-directional continuations and 5×5
    subagent/fork session-graph transfers across Claude Code, Antigravity, Codex, OpenCode,
    and Grok Build.
  - **Protection & skill:** `hopsesh notices install` manages `beforeSubmitPrompt` and
    `preToolUse` hooks in `~/.cursor/hooks.json`; `hopsesh skill install --add-rules` shares
    the `~/.agents/skills` install and writes approval rules to
    `~/.grok/hopsesh/grok/rules.json`.
- **Full Grok Build drift coverage & automated drift fix PRs.** Added `scripts/install-grok.sh`
  (installing the unified `grok` CLI and live `agent-host-harness` bundle with SHA-256
  verification), `internal/devtools/grokdrift` (verifying storage, protobuf, and hook markers
  and harness manifest schema 1), live desktop update feeds, official `docs.grok.com/build`
  docs/changelogs, and nightly `grokdrift` checks. Added an automated `fix` job to
  `.github/workflows/drift.yml` (`ci/drift/fix*.sh`) that produces minimal, gated,
  test-verified pull requests on `drift/fix-<group>` for `break` and `risk` findings (with
  GitHub tokens stripped from the model subprocess, `.github/` edits rejected, and AI
  attribution blocked).

### Fixed

- Plan sheets now display a cancellable progress bar (`Cancel` aborts in-flight planning
  RPCs and closes the sheet cleanly), and busy control toasts show only the control's label
  without appended badges or descriptions.
- Installing movement protection hooks now creates missing secondary config roots (such as
  `~/.cursor` when `~/.grok` is present) automatically.
- Live-session opener inspection on Linux now also checks `/proc/<pid>/fd` write
  descriptors (not just `/proc/locks`) so SQLite daemons holding session databases open
  between transactions are reported as live.

## [0.10.0] - 2026-12-18

Google Antigravity joins Claude Code, Codex and OpenCode, as an experimental fourth agent:
hopsesh lists, moves and continues the conversations of `agy`, Antigravity's command line, and
lists the desktop app's, between machines and between agents, and protects a moved
conversation's original with a hook. Full session trees (sub-sessions, subagents, teammates,
and shared notes) can now move, round-trip, and inspect across agents, alongside default-on
moved/stale filtering, account folder auto-discovery, and safe old-copy cleanup.

### Added

- **Session trees across agents** ([docs/client-api.md](docs/client-api.md),
  [docs/antigravity.md](docs/antigravity.md)). hopsesh discovers, inspects, moves, continues,
  round-trips, unblocks, and undoes full session trees—child sub-sessions, subagents,
  teammates, and shared notes—across Claude Code, Antigravity (`1.5.31+` `InvokeSubagent`
  and earlier subagents), Codex (native `thread_spawn` and `subagent_notification` nodes),
  and OpenCode:
  - **Discovery & CLI:** `ls --tree` displays hierarchy and shared notes while keeping child
    sessions collapsed from flat listings (`--with-forks` includes native/desktop user forks).
    `plan`, `pull`, and `push` include children by default (`--root-only`, `--with-forks`,
    `--skip-live`, and `--children` select subsets), and `unblock --tree` releases or
    restores blocks across a tree.
  - **Round trips & undo:** `TreeManifest` tracks per-node lineage and delta-appends new work
    to matching child sessions on return across agents, while `undo` removes the whole
    written tree.
  - **Client API, TUI & Desktop GUI:** `session-graphs` capability, `Session.subagents`,
    `session.tree`, `session.unblockTree`, tree inspection (`t`), inline expandable
    sub-session chips and Inspector trees, plan tree previews and toggles, and tree-wide
    unblock controls.

- **Antigravity, experimental** ([docs/antigravity.md](docs/antigravity.md)). hopsesh lists,
  moves and continues conversations of `agy` 1.5 or newer (tested with 1.5), and lists those
  of the Antigravity desktop app 2.40 or newer (#184, #185, #187, #190, #191, #192, #193):
  - **Listing and the conversation's details:** on this machine and over SSH (with `sqlite3`
    or `python3` there), with preview, rename, whether a program has the conversation open
    and the context window. Rename writes the conversation's annotation, which `agy` shows
    only for a conversation it has not listed yet. Open conversations are found by their
    presence lock, whose holders hopsesh asks the system for (`lsof`, `/proc/locks`) without
    taking it. A conversation's subagent conversations are counted with it; sizes are message
    counts. A conversation in a format hopsesh does not know (from a newer `agy`) is listed
    with a note and only read.
  - **The desktop app:** its conversations are a kind you can show in Settings › Agents, with
    an `app` chip. They are previewed, moved and continued in another agent, but opened only
    in the app, which has no link that opens a conversation. On a Mac, Settings names the app
    and its version, and presence knows its processes.
  - **Moves** between machines bring the conversation's subagent conversations, its `brain/`
    files and its annotation. hopsesh reads the rows in one transaction, rewrites the paths
    inside Antigravity's protobuf steps, and makes a new database here, never writing one
    Antigravity has or has open. Likely secrets are counted and `--redact` masks them;
    `--keep-both` gets new ids throughout; undo refuses while the conversation is open, and
    after it was used unless forced. `hopsesh cd` is refused with the command that does it in `agy`
    (`agy -r <id> --add-dir <dir>`).
  - **Protection:** `hopsesh notices install` adds a `hopsesh` set to
    `~/.gemini/config/hooks.json` (`agy` 1.5.27 or newer; not on Windows yet) and leaves the
    other sets as they are. In a moved conversation's original, prompts go through, a hopsesh
    system message tells the model where the conversation went, and every tool call is denied.
    Antigravity runs hooks without an approval step, so Settings reads "Installed · Antigravity
    runs it without asking".
  - **Approval rules:** `hopsesh skill install --add-rules` writes
    `~/.gemini/hopsesh/antigravity/rules.json`, which the hook applies to `run_command` calls:
    `allow` for hopsesh's read-only commands, `force_ask` for the commands that always ask.
    The skill itself is the copy `agy` and the app read in `~/.agents/skills`.
  - **Continuing** from Claude Code, Codex or OpenCode into Antigravity (`--in agy`) writes a
    new conversation in which earlier tool calls and their results are text (Gemini models
    need a signature on each tool call, which hopsesh cannot make); a return makes a new
    conversation too. Out of Antigravity, the tool calls, their results (the whole output
    from `brain/` when the database's is shortened) and each subagent's last answer carry
    over, and a conversation can be handed off to Claude Code's or Codex's cloud.
  - **Never touched:** Antigravity's sign-in, its summaries cache (never written; its
    full-text index never read), `history.jsonl` and `cache/`. hopsesh runs `agy` only for
    `--version` and to resume a conversation (`agy -r`), and calls no model. Not in this
    release: account folders and Antigravity's own cloud.

  Experimental means it is tested against a stand-in `agy` in every pull request and,
  nightly, against the latest `agy`. It becomes stable after two green weeks of those nightly
  runs and a manual check on real machines.
- `agy` is accepted as Antigravity's name wherever a command takes an agent's name (`--in`,
  `ls --agent`, `terminals run --agent`, `accounts add|register`, `notices --agent`), and
  `hopsesh agents --json` lists each agent's `aliases`. Session references and the client API
  take the id, `antigravity` (#192).
- The window shows the kinds a session is, once you show them in Settings › Agents: a chip in
  the list (`app` for an Antigravity app conversation, and likewise for Codex's voice
  conversations and Work threads and OpenCode's archived sessions) and the kind in the
  session's details (#192).
- Settings › Agents names each agent's desktop app found on this machine, with its version
  ("Desktop app installed on this Mac: Antigravity 2.40.0") (#192).
- **Old-copy cleanup in the desktop app (#199).** Permanently remove a moved-out old copy
  and its native files, databases, and sub-sessions (`Delete old copy…` from the old-copy
  banner, action menu, or active session's Old copy card) while keeping Codex parent-fork
  rollouts intact, refusing live/open copies, guarding diverged, unblocked, unverified, or
  fork-dependent copies behind confirmation, retiring its stale return slot so future
  move-backs create a clean new session on the same lineage family, and marking the move
  journal so `Undo` will not delete the remaining active copy.
- **Default-on moved & stale hiding, resizable Status column, and account auto-discovery (#199).**
  Display options enable **Hide moved sessions** and **Hide stale sessions** (over 30 days)
  by default while persisting explicit off/day overrides in config, allow resizing the
  `Session | Status` boundary across all table rows (up to 800 px), auto-discover
  hopsesh-managed account folders under `~/.hopsesh/accounts/<agent>/<name>` unless
  forgotten, and deduplicate `Filter → Account` entries by email and account state.
- For contributors: a stand-in `agy` (`internal/testkit/fakeagy`) and Antigravity scenarios;
  the scenario matrix, the lineage routes and the context tests run Antigravity through it
  (nightly, mesh and release runs; pull requests leave it out, as they do OpenCode). The
  nightly job and the weekly drift check install the latest `agy` without signing in
  (`scripts/install-agy.sh`, checked against the SHA-512 in Google's manifest), compare the
  stand-in with it, and run `agydrift`, which checks hopsesh's partial schema and the
  databases' tables against the descriptors built into that `agy`; with an
  `AGY_GEMINI_API_KEY` secret the nightly job also resumes a moved conversation and one
  hopsesh wrote, with a short model turn each (#185, #193).
- For module authors: `Spec.Aliases` (`Registry.Resolve` turns one into its id), the Host's
  `LockOpeners`, `RewriteModule` files rewritten by the module (`FileRewriter`, with the
  core's text, JSON and secret handling as a `TextRewriter`), `SQLMaker` (`MakeDB`,
  `RemoveDB`, on this machine only), `HookFile.Dir`, approval rules a hook applies
  (`agent.RulesFile`, `ParseRulesFile`, `Rules.Decide`), the notice hook's `PreToolUse` with
  `--rules`, and the `user_version` pragma, read only, in the SQL allowance (#184, #187,
  #190, #192).

### Changed

- Undo leaves a session hopsesh made in OpenCode or Antigravity, and the files placed with
  it, while the agent has it open (for OpenCode, while a turn runs or waits to resume), and
  says to close it first or to undo with force (#187).
- A plan for an agent whose resume command takes no first message (`agy -r`) no longer saves
  a start prompt (`--go`) that the command would not pass (#187).

### Fixed

- A closed OpenCode or Antigravity database on a remote Mac, which macOS's own `sqlite3`
  cannot open read only once its side files are gone, is now read with `python3` when it is
  there (#193).
- macOS lock checks (`lsof`) no longer mistake read-only file-watcher descriptors (`O_EVTONLY`)
  for live open Antigravity sessions, inherited Electron helper descriptors on a single lock
  file are deduplicated, and old-copy and return cards display store labels (`agy CLI` vs
  `Antigravity app`) and only offer automatic closing for agents that support `CapStop` (#199).
- Tree-fork parent resolution now uses local `.hopsesh-tree.json` manifests so active copies
  link to active parents instead of departed originals, scoped sub-session discovery avoids
  stale single-node caches when sub-sessions exist, and multi-badge compact rows wrap cleanly (#199).

### Security

- Built with Go 1.27.5, which fixes three vulnerabilities in `net/http` and its HTTP/2 code
  ([GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049),
  [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051),
  [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052)). (#186)

## [0.9.1] - 2026-12-10

An account folder can get its shell command (`claude-work`) after it was made, or get it back
after it went missing, on this machine or another. Fixes opening OpenCode sessions on a Mac
whose OpenCode desktop app runs the service, a false "not on your PATH" in the app, and two
misleading lines in plans.

**Upgrading on macOS:** from 0.9.1 the macOS app and command are signed by Codonic Dev LLC
(team J9WSQUD2PU). A 0.9.0 or older copy on a Mac updates only to a release signed by its own
team, so it refuses this one ("signed by team "J9WSQUD2PU", not "MKNM96EU7J""): install 0.9.1
by hand once, from [the disk image](https://github.com/roeehrl/hopsesh/releases/latest/download/hopsesh-macos-universal.dmg),
`brew upgrade hopsesh`, or `scripts/install.sh`. Updates work as before from then on. Linux
and Windows are not affected.

### Added

- An account folder can get its `<agent>-<name>` shell command after it was made, or get it
  back after it went missing (for example, after restoring a machine from a backup without
  `~/.local/bin`): **Add command** on the folder's row, or `hopsesh accounts command
  <profile-id>`, on this machine or one with hopsesh running; `--remove` removes it.
  `hopsesh accounts add --command` adds it when a folder is made or adopted. The folder's
  row, `hopsesh accounts list` and `hopsesh doctor` say when a recorded command is missing.

### Fixed

- Moving account folders out of hopsesh's state folder now updates their shell commands,
  which kept running the old folder.
- Forgetting an account folder on another machine now removes its shell command there too,
  when hopsesh there is reached.
- A plan or continuation whose original can't be protected now says why (for example, the
  agent's hook isn't installed) instead of "no hopsesh on" a machine that has it.
- A session folder that is a git repository without a remote shows as that, not as "not a
  git repository".
- Opening an OpenCode session on a Mac whose OpenCode desktop app runs the service now
  works: the tab ran the desktop app's own CLI (`opencode-cli`) and refused it as "not an
  agent's program". `hopsesh open` also checks the command before it opens a tab, so a
  refusal is reported instead of an empty tab.
- The app no longer says `~/.local/bin` is not on your PATH (and offers to install the
  `hopsesh` command again) after it added the PATH line itself: it read the login shell's
  PATH once at start-up and kept it until restarted. It now reads it again after changing
  your shell profile, and when a check is more than 30 seconds after the last read.

## [0.9.0] - 2026-11-15

OpenCode joins Claude Code and Codex, as an experimental third agent: hopsesh lists, moves
and continues OpenCode 2.x sessions, between machines and between agents, and protects a
moved session's original with a plugin. A Codex 0.166 fork can now be continued, and a
session whose earlier copies cannot be checked continues as a separate conversation instead
of being refused.

### Added

- **OpenCode, experimental** ([docs/opencode.md](docs/opencode.md)). hopsesh lists, moves
  and continues OpenCode 2.x sessions (2.1.0 or newer; tested with 2.2 and 2.3) as it does
  Claude Code and Codex sessions:
  - **Listing and the session's details:** on this machine and over SSH, with preview,
    rename, whether a turn is running, Stop (an interrupt through OpenCode) and the context
    window. A session's subagent sessions are counted with it; archived sessions are a kind
    you can show in Settings › Agents. Sizes are message counts ("7 messages").
  - **Moves** between machines go through OpenCode's own export and import, with subagent
    sessions, keep-both copies, `hopsesh cd` and undo. A move leaves out OpenCode's `/undo`
    snapshots, archived state, slug, fork link, times, instruction state and jobs; the plan
    says so.
  - **Continuing** from Claude Code or Codex into OpenCode (`--in opencode`) and back. A
    return into OpenCode makes a new session that continues the copy there, since OpenCode
    can't add to a session it has.
  - **Protection:** `hopsesh notices install` puts a hopsesh plugin in OpenCode's config
    folder. In a moved session's original, prompts go through, but every tool call fails with
    hopsesh's reason. Settings, the Machines page and `hopsesh notices status` say whether
    OpenCode loaded it, count failed checks and offer to update an older copy.
    `hopsesh skill install --add-rules` writes approval rules the plugin applies; the skill
    itself is the copy OpenCode reads in `~/.agents/skills`.
  - **Account folders:** `hopsesh accounts add opencode <name>`, with its own data, state and
    config folders and its own service port. Sign-ins are per provider, read from
    `opencode auth list`.
  - **OpenCode's background service** is never started, stopped or restarted by hopsesh's own
    commands, which run with `--standalone` when it is stopped. Opening a session runs
    OpenCode itself, which starts a stopped service as opening OpenCode does, with an
    `opencode` of the running service's version (yours, the desktop app's bundled one or one
    it staged). When there is
    none, hopsesh asks first, since OpenCode would restart its service: the window asks,
    `hopsesh open` and `hopsesh terminals run` ask or take `--restart-service`, and the client
    API's `terminal.open` refuses with `blocked` and takes `restartService`.
  - **Never touched:** OpenCode's database is read only (a fixed list of tables) and never
    copied, every change goes through OpenCode's own program, and its credentials,
    `auth.json`, `service.json` and `opencode.json` are never read. No model is called.

  Experimental means it is tested against a stand-in OpenCode in every pull request and,
  nightly, against a pinned real OpenCode without model calls. It becomes stable after two
  green weeks of those nightly runs and a manual check on real machines.
- The secret scan also finds OpenRouter, Groq and xAI API keys.
- A Claude Code or Codex session running in OpenCode desktop's terminal panel reads
  "Working in OpenCode desktop".
- For contributors: the scenario matrix runs Claude Code, Codex and OpenCode as source and
  target (98 pairwise rows; `-agents` or `HSMATRIX_AGENTS` limits a run), the lineage routes
  and context transfers run through OpenCode, the nightly job runs the real-agent tests
  against a pinned OpenCode 2.3.0 (no model calls, `--standalone` enforced, every OpenCode
  folder the test's own), and the weekly drift check keeps OpenCode's migration ids and
  OpenAPI document as snapshots and diffs them.
- For module authors: optional SDK contracts for agents that keep sessions in a database they
  own: read-only SQL through the Host (`Spec.SQLFiles`, `SQLTables`, `SQLDenied`), roots set
  inside a variable's folder (`Root.EnvSub`), virtual sessions (`VirtualSessions`,
  `Materializer`, `SessionStamper`), changes through the agent's program (`SessionStore`,
  `VendorInstaller`, `InstallChecker`, `SessionIDMinter`), plugin folders (`HookDir`) and the
  notice hook's own protocol (`NoticeHookProtocol`), `HostResumer`, `HostStarter`,
  `AccountPreparer`, `ResumeOptions.RestartService` with `ErrRestartsService`,
  `Bundle.Warnings` and `ListingSummaryKey`. Claude Code and Codex use none of them.
- For module authors: `ir.WriteResult.Stamp`, the stamp a writer for an agent that keeps
  sessions in a database read right after the write. hopsesh records it when it is given
  and reads one itself otherwise, so writers that give none work as before.

### Changed

- For module authors (the SDK is v0 and changes with the app): the conformance suite
  (`agenttest.Run`) now checks every optional capability a module has, for each listed
  session. A module that passed before can fail these: `Rename` must refuse an empty title,
  `ResumeOn` must refuse a session that is not there, every `SessionWatchPaths` path must be
  inside one of the install's roots, `Stop` of a session that is not open must leave it as
  it was, `ContextCapacity` must give a window above zero or say it is unknown, and the
  identity move is planned for every listed session.
- For module authors: `HookTrustReporter` now only reports whether the agent runs hopsesh's
  hook; an agent that runs a new hook only after the user approves it (Codex) also
  implements the new `HookApprover`.
- In `hopsesh hosts status` and Settings › Machines, a Codex hook that is installed but that
  Codex does not run reads "installed, not running in Codex" (a warning, with Codex's
  detail) instead of "installed", and `hopsesh notices status` says "NOT RUNNING: not seen by
  the agent".
- Settings' bell option describes how any agent says it is waiting (the bell or a
  notification), not Claude Code alone, and the "experimental" badge says what it means in
  visible text.

### Fixed

- A Codex session forked in Codex 0.166 could not be continued anywhere ("inherited
  paginated history is not materialized"). Codex 0.166 forks a long thread by naming its
  parent's first records instead of copying them; hopsesh now reads the parent's records up
  to that point, checks they are the ones the fork names (a fork of a fork too), then the
  fork's own. Native fork checks pair them the same way. Adding to such a fork is still
  refused. (#159)
- A session whose lineage hopsesh could not verify ("both copies changed: history was
  compacted or rewound") was refused for every transfer. Continuing it in another agent, or
  with `--keep-both`, now makes a separate conversation from what it holds now, with a
  warning in the plan. A plain move of it is still refused. (#159)
- Fable 5.2 and Mythos 5.1/5.2 have a 1M token window by default; hopsesh used its 64K
  fallback, so a continuation into Claude Code with those models condensed far more history
  than needed. (#159)
- Continuing a session again could lose a tool result whose call an earlier continuation had
  already carried (such as an OpenCode subagent's answer that came after its parent was
  continued). Such a result is now carried as text.
- For contributors: tests on a developer's machine could run that machine's real agents,
  since hopsesh also looks for agent programs in system folders, inside desktop apps and on
  the login shell's PATH. A test binary now marks itself a test machine
  (`HOPSESH_APP_RUNTIMES=off`), so it and every program it starts look only on PATH and under
  the test's own home; real-agent tests (`HOPSESH_REAL_AGENTS=1`) still find the installed
  agents. (#162)

### Security

- Built with Go 1.27.4, which fixes a vulnerability in `net/http`
  ([GO-2026-6859](https://pkg.go.dev/vuln/GO-2026-6859)).

## [0.8.0] - 2026-11-02

A Claude Code session that was moved once can be moved and continued again: hopsesh reads
past the parent links Claude Code leaves unwritten, and a session whose history really
changed can go on as a separate conversation. Other programs on the same machine, such as
a phone companion, can list, watch and move sessions through a client API, and
`hopsesh://` links open a session in the app.

### Added

- A client API for other programs on the same machine, such as a phone companion's host
  ([docs/client-api.md](docs/client-api.md)). It is versioned on its own (API 1) and
  reached through hopsesh serve's socket (`{"mode":"client"}`) or `hopsesh client --stdio`.
  - **The catalog:** every session and machine hopsesh knows, with each machine's identity,
    a session's live state and Remote Control, and its lineage replica and last hop. It
    also lists what needs the user: an old copy that is open or was used after a move, or
    a machine that needs something.
  - **Watching:** changes arrive as events, this machine's within seconds.
  - **Moving:** plan a move or continuation here, or a push to another machine, then
    apply it with each step as an event and a receipt. Undo it by its journal.
  - **Terminals:** run a session in a terminal hopsesh serve owns.
  - **Plan notes:** each warning and blocker says what the user can do, in words without
    command-line flags, with actions a client can offer as buttons: plan again with a
    folder, a clone, the open copy quit, the copy there replaced or kept, a worktree, or the
    user's instructions carried; or set hopsesh up on the machine (`machines.setup`).
- On a Mac, Settings › Machines suggests [MyCNC](https://codonic.dev/apps/mycnc/), the
  companion for iPhone, iPad and Mac, and says whether MyCNC Host runs there (Hide puts the
  suggestion away). With MyCNC Host there, a running session's details offer **Follow on
  your phone**. `hopsesh doctor` lists it as optional. hopsesh only links to MyCNC.
- `hopsesh://session/<machine id>/<agent>/<session>` links open a session in the hopsesh
  app (macOS, and Windows through its installer). **Copy hopsesh link** in a session's ⋯
  menu copies one.
- Owner records: a program that runs agent processes itself writes
  `~/.hopsesh/owners/<program>/<pid>.json`. hopsesh then names it as the session's owner,
  and the client API won't apply a move of that session until the program has stopped it.

### Fixed

- A Claude Code session that had been moved once could not be moved or continued again,
  to any account or agent: "cannot verify session lineage: both copies changed: history
  was compacted or rewound", and nothing in the review could get past it. Claude Code
  leaves parent links that hopsesh's reader stopped at, dropping all history before them:
  - A record naming a parent that was never written: the first reply of a turn in some
    Claude Code versions (hundreds per long session), records lost to a full disk, and a
    compaction boundary whose logical parent is missing. The conversation now continues
    from the record just before, when that record has no other child. The live preview
    reads past them too, instead of showing one turn.
  - A child written one record before its parent (a tool result ahead of its tool call):
    refused as "forward parent reference". Such a session can now be moved; a parent
    further ahead is still refused.
- When a session's own history really no longer matches what hopsesh recorded for it (it
  was rewound after a move), the review says so in plain words and offers **Continue as a
  separate conversation** (`--keep-both`, `[B]` in the terminal view, a "Continue
  separately" action for client API plans). Before, it was a blocker with no way past it.
- The Accounts screen:
  - A sign-in hopsesh couldn't read showed as a tall oval, and long folder paths ran into
    the next column. Avatars are round, and paths wrap at their slashes.
  - Accounts seen only in session records are one card, numbered so each can be told
    apart ("Claude account 1 · 16 sessions on laptop"), in the folders' counts too.
  - A folder's name and path are on lines of their own, its sessions are counted in
    words, and Forget no longer stands out.
  - An extra account folder that was once taken for the default kept the name "Claude
    Code default"; it now takes its folder's name.
  - Claude desktop's sign-in on another machine says why it's not known.

## [0.7.0] - 2026-10-31

A running Claude Code session says whether Remote Control reaches it, and Settings ›
Machines can start every session there connected. hopsesh installs from Homebrew, Scoop and
winget, and its skill as a plugin from inside the agents. Every hopsesh on a machine is one
version, the terminal's sessions come back after quitting or updating, and the copy a move
leaves behind shows as an old copy.

### Added

- A running Claude Code session says whether Remote Control reaches it now, on this machine
  and on your others: a **Remote Control** chip on its row links its page on claude.ai, the
  details say when it is off and how to turn it on, and `hopsesh show` has a `remote` line.
  hopsesh reads it from Claude Code's own record of its running sessions (2.1.300 or newer).
- **Turn on** in a session's details connects a Claude Code session running in a hopsesh
  Terminal tab to Remote Control, by typing its own `/remote-control` once it waits for you.
- Settings › Machines has a **Remote Control** switch for each machine: every new Claude
  Code session there starts connected (Claude Code's own `remoteControlAtStartup`, set in
  each of its folders' settings; off removes it). On another machine it goes through
  hopsesh there, which needs this version.
- hopsesh is in Homebrew (`brew install roeehrl/tap/hopsesh`, and the app as
  `--cask roeehrl/tap/hopsesh-app`) and Scoop (the `roeehrl` bucket), and each published
  release goes there, and to winget as `roeehrl.hopsesh`, by itself
  (`.github/workflows/packages.yml`), once it is complete.
- The hopsesh skill installs from inside the agents as a plugin:
  `/plugin marketplace add roeehrl/hopsesh` in Claude Code, `codex plugin marketplace add
  roeehrl/hopsesh` in Codex, or `npx skills add roeehrl/hopsesh`. It carries the newest
  release's skill and still needs the `hopsesh` command.
- hopsesh resumes the sessions its terminal tabs ran when it quit. The next time it starts it
  offers to resume them, each in a tab again; after installing an update it does so without
  asking. A session hopsesh shows from another machine, which keeps running there, is shown
  again.
- Quitting, or installing an update, while an agent in a tab is in the middle of a turn names
  it and offers to wait: **Quit when they're idle** and **Update when they're idle** go ahead
  once no agent has worked for 10 seconds.

### Changed

- Moving or continuing a session into Claude desktop with Remote Control turned on (the
  option, or the agent's default in Settings › Agents) no longer stops the move. Claude
  desktop can't be told to start Remote Control for a session it is handed, and its own
  "Connect new sessions" setting doesn't cover one, so the plan says so; once the app opens
  it, hopsesh checks and, if it isn't connected, says to turn on the session's Remote Control
  switch there, with **Show in Claude**.
- Every hopsesh on a machine is one version. A machine can have the app, a command you
  installed, one a package manager owns and the copy hopsesh puts in `~/.hopsesh/bin`; they
  share hopsesh's settings and history. Setting a machine up or updating it now updates each
  copy older than this one: the app with its own verified updater, a command in place, and
  hopsesh's own copy becomes a link to the machine's own hopsesh (or, if that couldn't be
  updated, stays and runs the machine). A package manager's copy is left to it, with its
  command. The login service runs the machine's own hopsesh. Before, Update refreshed only
  `~/.hopsesh/bin` and left an app there at its old version.
- The Update dialog lists what happens to each hopsesh on that machine before you agree, and
  how many terminals hopsesh runs there the restart ends.
- Each machine's page lists its copies of hopsesh (where, which version, which one the
  machine, your terminal and the login service run), and Up next says when they differ or
  when the login service starts one that isn't there any more. `hopsesh installs` lists them
  here and `hopsesh installs --align` brings them to this version; `hopsesh hosts status`
  says when they differ.
- The app's **Install the command** over a hopsesh you installed says which version it is,
  and offers to use the app's (keeping a backup) or keep both.
- The copy a move leaves behind is an old copy, not a fork. It is its own dimmed row under
  its own machine (a copy on another machine no longer shows as a "↳" line under this Mac's
  row), right after the copy it moved to, and says "Moved to …". Its chips say when it was
  used after the move (red), when it isn't blocked or is still open (amber) and when its
  protection is unknown. The copy it moved to says when its old copy needs attention, and its
  details have an **Old copy** section.
- An old copy's details open with a banner that says where the session went and whether the
  old copy is protected, with the button that fixes it (set up protection, update or open the
  machine). Its main action is **Go to the active copy**; **Continue this old copy anyway…**
  asks first and then removes its block. Continue, Move, Hand off and Change folder no longer
  start from an old copy, in the window, the palette, the plan and on the machine that has it.
- Protection of a copy on another machine is read from that machine's last status instead of
  "Checking current movement and protection status" forever; hopsesh rereads it in the
  background at most every 10 minutes, and says when it's unknown. A hook turned off, or set
  up only for another agent folder, counts as not protected.

### Fixed

- A moved session whose old copy was used after the move now shows as diverged on both
  copies; before, only a change on the copy it moved to was noticed.
- The bottom terminal no longer leaves an empty strip under the sidebar: the sidebar keeps the
  window's full height beside it.
- **Update hopsesh** on the screen for settings from a newer version asks before ending the
  programs in the terminal's tabs, as Settings › Updates does.
- The quit dialog no longer counts a session shown from another machine as a program it
  ends: it keeps running there.
- `install.sh` stops before downloading when `~/.local/bin/hopsesh` links into the hopsesh
  app, and `install.ps1` no longer replaces the app's own `hopsesh.exe` (`HOPSESH_FORCE=1`
  overrides both). After installing, `install.sh` says when the app is there too.
- A hopsesh from a Linux package (`.deb`, `.rpm`, `.apk`) no longer replaces itself with
  `hopsesh update`; it names the package command instead.

## [0.6.4] - 2026-10-23

Settings › Machines is the one place for a machine's hooks, skill and command, agent folders
are named by who is signed in there, and a session in a window hopsesh can't identify can be
resumed. A machine's Recent conversation waits longer and offers **Try again**.

### Changed

- Settings › Machines is the one place for a machine's hooks, skill and command. The
  separate Hooks & skills, Skill and Command line tabs are gone: this machine's page holds
  its command, skill and protection hooks in full, and "Add hooks and skill when hopsesh is
  set up on a machine" is in General. Up next sets up every agent folder's hooks and skill in
  one line ("both agent folders need the hook and skill" · Set up), the list's "to do" counts
  those lines, and "Set up hooks and skill on all …" covers every machine at once.
- An agent folder is named by who is signed in there (`Claude Code · you@example.com`), so
  several folders of one agent are told apart; `hopsesh hosts status` names them the same way.
- This machine's login session says when hopsesh doesn't start at login, with **Start at
  login** (`hopsesh serve install`, on your click), and receiving says "switched on, not
  receiving yet" instead of "on, not listening".
- A session running in a window hopsesh can't identify can be resumed: **Resume in …**, with
  the other places beside it and a warning to close it first if it is still open.

### Fixed

- A session's Recent conversation from another machine waits 10 seconds instead of 3 before
  saying the machine "is slow to answer", and that note (or any failed read) now offers
  **Try again**.
- After updating hopsesh on a machine, its page checks the machine again at once, however
  the dialog is closed, instead of showing the old version.
- The sidebar keeps a gap between a machine's name and hopsesh's mark.
- What hopsesh can do on a machine no longer overlaps the text beneath it on its page.

## [0.6.3] - 2026-10-23

Sessions started in a folder of repositories move between machines, each repository found
or cloned there; `hopsesh cd` and the app's **Change folder…** reach your other machines.
This release also carries 0.6.2, which was tagged but not released: what hopsesh can do on
each machine, `hopsesh cd`, "Block the original" only where it can work, and sessions the
app opens find hopsesh.

### Added

- What hopsesh can do on each machine, check by check: whether it is installed and its
  version against the newest on your machines (the baseline), whether it runs in the login
  session and receives sessions, whether its command is on PATH (asked of your own shell
  there, as you use it), and each agent folder's movement hook and skill. A machine's hooks
  and skill are read over SSH when hopsesh there isn't in a login session, so they are known
  either way; they are read again every 10 minutes and turn "unknown" when too old.
  - `hopsesh hosts status [machine] [--json] [--refresh]` lists them, with the command that
    fixes each; it exits 3 when a machine needs something.
  - The app marks each machine in the sidebar with hopsesh's own mark: green and filled when
    it receives sessions, gray and hollow when it is installed but not, none without
    hopsesh, and an ↑ when a newer hopsesh is on another machine.
  - Settings › Machines is the one place for a machine: your machines beside the selected
    one's details, with "Up next" (only what is left, each with its fix), its hopsesh, login
    and receiving, its agents' hooks and skill, how hopsesh logs in, its host key and removing
    it. The Machines screen opens it; clouds have their own tab, Settings › Clouds.
  - Settings › Hooks & skills shows the command, hooks and skill on every machine at once,
    one column per agent folder: fix a column, a selection or everything, with progress in
    the cells and a summary that says which machines are waiting and why.
  - The TUI shows the mark beside each machine in its header, and `m` opens the machines
    and their checks.
- "Block the original" (or "Warn in the original") is available only when the machine the
  session leaves can do it: hopsesh 0.6.0 or newer there (older ones can't read where the
  session went) and the hook in that agent folder. Otherwise the plan shows it off, with
  the reasons and the fixes, and `pull`/`plan` say why the original won't be protected.
- Setting hopsesh up on a machine can add its hooks and skill too (Settings › Hooks &
  skills › "Add hooks and skill when hopsesh is set up on a machine"; off by default, and
  `[peer] setup_integrations` in the configuration).
- `hopsesh cd <session> <dir>` continues a session on this machine in another folder and
  keeps it the same session: its id, and every record its agent wrote. Claude Code sessions
  change folder the way Claude Code's own `/cd` does (the transcript and its side folder move
  to the new folder's project folder, with a `relocated` record); for one that is open,
  hopsesh tells you to type `/cd <dir>` in it and waits until Claude Code has moved it. Codex
  sessions change folder through Codex itself (`codex app-server` resumes the thread in the
  new folder with no turn, and Codex records it in the rollout and its own index). Codex's
  `/cd` starts a new thread, so an open Codex session is quit first with `--stop-local`. The
  folder must be a checkout of the session's repository unless you pass `--other-repo`.
  `hopsesh undo` reverses it. The weekly upstream-drift check watches what this relies on:
  `/cd` and its `relocated` record, Codex's `thread/resume` with a folder, its
  `thread_settings_applied` record, `-C`, and whether Codex's `/cd` still forks.
- README shell-completion setup for Bash, Zsh, Fish and PowerShell.

- `hopsesh cd` on another machine: `hopsesh cd studio:<session> <dir>` has hopsesh there plan
  and make the change (it must run there and receive sessions; a hopsesh too old for it says
  so), and `hopsesh undo` here reverses it there. The peer protocol gains `cd/plan`,
  `cd/apply` and `cd/wait`.
- The app's **Change folder…** (a session's ⋯ menu): plans the change as you choose a folder
  (other checkouts of its repository are offered), says what moves, and makes it, with Undo;
  for a session open in Claude Code it shows the `/cd` to type there and waits for it. It
  works for sessions on your other machines too.
- `hopsesh pull <session> --to <dir>` for a session already on this machine, in its own agent
  and account folder, changes its folder as `hopsesh cd` does: the same session, not a copy.
- Sessions started in a folder of repositories (`~/git/course` holding `course-core` and
  `course-sdk`, rather than being a repository itself) move to another machine: the plan
  continues in the same folder there and lists each repository in it, found there (in the
  folder first, then your repos folder and the usual places) or cloned into it, with what
  each one leaves behind (unpushed commits, uncommitted files). Paths in the conversation
  point at each repository. Other folders in it, such as worktrees, are not brought. The
  app lists them under "Repository and code" with "Clone … for me"; `pull --clone` and the
  terminal app's `c` clone them.

### Fixed

- A session the macOS app opens in its own terminal finds `hopsesh`, the agents and
  Homebrew's tools: the app now puts your shell's PATH in front of its own, as
  `hopsesh serve` does. Started from Finder, it had only the system folders, so a moved
  session's agent got `command not found: hopsesh` and said hopsesh wasn't installed.
- The briefing a moved session gets names hopsesh by its full path when your shell doesn't
  find it by name, so its archive commands run either way.
- `hopsesh doctor` names each account folder of an agent (`Claude Code · work`) instead of
  listing the agent once per folder under the same name.
- The app's sidebar shows its place names as written, not in capitals.
- A Codex session resumed in another folder (`codex resume -C`) is listed in that folder:
  hopsesh reads the folder Codex recorded last, not only the one the thread started in.
  `hopsesh` resumes Codex sessions with `-C <folder>`, so Codex no longer asks which folder to
  use, or goes back to the old one when `tui.resume_cwd = "session"`.

- A session in a folder that is not a repository, brought from another machine, continues
  in the same folder under this machine's home (`/Users/sam/notes` → `/Users/kim/notes`),
  not at the other machine's path, which named another user's home.
- Continuing a session under another account says so ("This session was run by another …
  account") when the account it ran under differs, also across account profiles; the
  "different runtime profiles" warning is for the same account in two profiles.
- Adding or trusting a machine no longer fails with "reading SSH settings … context
  deadline exceeded" when ssh is slow to start (common on busy Windows machines).

## [0.6.2] - 2026-10-22

Tagged but not released; its changes are in 0.6.3.

## [0.6.1] - 2026-10-21

Compressed Codex sessions listed again, sizes, faster scans of other machines, undo that
cleans up clones and worktrees, and lineage files a seventh of their size. 0.6.0 was tagged
but not published, so this release includes its changes. **Update hopsesh on every
machine:** an older hopsesh cannot read the new lineage files.

### Security

- Built with Go 1.27.3, which distrusts compromised intermediate certificates in
  `crypto/x509` ([GO-2026-6809](https://pkg.go.dev/vuln/GO-2026-6809)).

### Changed

- Lineage files (`<session>.hopsesh.json`) are about a seventh of their size (on a Mac with
  39 of them: 226 MB to 32 MB), so scans read less, over SSH too. They are written in
  `lineage/6`: compact JSON that writes each record's ids, anchors and hashes once instead of
  up to three times. The history they hold is unchanged, and machines still exchange it as
  `lineage/5` (peer protocol unchanged). Each file is rewritten the next time a move updates
  it, and both formats are read. The lineage size limit (`history.lineage_mb`) still
  measures the history itself, so the same histories fit as before. An older hopsesh cannot
  read a `lineage/6` file: it shows that session's lineage as unsupported and does not move
  it. Update hopsesh on every machine instead of archiving such a file there.

### Added

- Sizes: `hopsesh ls` shows each session's size and each group's total, and ends with what
  each agent's sessions take on each machine (for example `my-mac (here)  1.3 GB: Claude Code 1.2 GB,
  Codex 172.7 MB`). In the app, a session's size is beside when it was last active, a
  group's total is in its heading, and the Machines screen says what each machine's
  sessions take. `hopsesh show` gives the size in KB, MB or GB.

### Fixed

- Codex sessions that Codex has compressed are listed again. Codex rewrites a rollout it has
  not written for a week as `rollout-….jsonl.zst` (with `local_thread_store_compression`),
  and hopsesh, which read only `.jsonl`, left those sessions out. On a Mac with 432 of them,
  they included the newest work. hopsesh now reads them as Codex does: a session keeps its
  `.jsonl` path while its file is compressed, the plain file is the one in use when both
  exist, and a change to a compressed session (a move's mark, an undo) first writes it back
  as plain `.jsonl`, with its permissions and modification time, and removes the `.zst`, as
  Codex does when it resumes one. This works for every agent and on every machine, over SSH
  too. Claude Code does not compress its transcripts.
- Undo removes the folders an operation's writes made, once they are empty: undoing a push
  no longer leaves an empty project folder (such as `~/.claude/projects/<folder>`) on the
  target. A folder that holds something else since, or was there before, stays.
- Scanning a machine over SSH no longer waits out the scan's 3-minute limit when it holds
  large Codex forks or moved sessions (a Mac with 10 GB of them: 184 s → 14 s). A listing
  no longer reads those transcripts over the network. A command about a session still checks
  its family there: a Codex fork's ancestry, and whether its moved copies are ahead or
  behind. Until then a listing shows another machine's Codex fork as a session of its own,
  and asks to verify a return to a copy there, as it does for a copy it cannot read.
- Undo removes the clone and the worktree a move made (`--clone`, `--worktree create`),
  with the branch made for the worktree and the folders they made, on this machine or on
  the machine a push went to. A clone with work of its own (changes, untracked or ignored
  files such as an `.env`, stashes, commits that are not on its remote, other worktrees)
  is never removed, even by `--force`: undo leaves it and says so.

## [0.5.0] - 2026-10-15

Every machine a full place: hopsesh can now run on your other machines, in your login session
there, set up from here. See [Machines](docs/machines.md).

### Added

- `hopsesh hosts setup <machine>` (Machines › Set up hopsesh) installs this hopsesh in
  `~/.hopsesh/bin` on a machine reached over SSH (the same verified release for another kind of
  machine), turns receiving on, and starts `hopsesh serve` in the login session there at each
  login (LaunchAgent, systemd user service, sign-in task; no administrator rights). Only on
  request: scans never install anything.
- `hopsesh serve` answers other machines from the login session (a Mac's Keychain and desktop
  apps included) through a private socket behind `hopsesh peer`, and runs sessions for them in
  terminals it owns. `hopsesh terminals run <machine>` and `terminals attach` show them here;
  in the app, **Continue on ‹machine›** does, and a new session or an account's sign-in can run
  there too.
- Machines says how hopsesh works with each machine (running there, there but not running,
  older, SSH only), what that lets it do, and sets it up or updates it step by step.
- Accounts is new: your accounts by email, who each tool (Claude Code, Claude desktop, Codex,
  the Codex app) is signed in as on every machine and in which folder, accounts only seen in
  records, when two accounts write to one folder, and each folder's sessions by account.
  Claude desktop's own sign-in is read from its account id and session index (never its
  tokens).
- Account folders live in `~/.hopsesh/accounts/<agent>/<name>` and can be added on any machine
  with hopsesh, signed in from this machine's browser, with an optional `<agent>-<name>` shell
  command. Folders made by earlier versions move there after you agree. A Codex folder keeps
  its sign-in the way your default folder does.
- Move › **Choose where it continues** lists every machine, folder and tool with who it runs
  as there, what carries over, and whether the copy left behind is protected. Bringing a
  session that is working on another machine offers to wait until it is idle, or to join it
  there. After a send, **Open it there** runs it in a tab here.
- Settings › **Hooks & skills** shows the command, protection hooks and skill on every machine
  and sets them up from here; `hopsesh doctor --all-machines` checks the same. The skill goes
  into every account folder. Sessions points out machines that need hopsesh, an update or
  their protection set up.
- A Mac with only the Codex app (ChatGPT.app) uses the app's built-in Codex for sign-in
  checks, resuming and protection hooks; a Codex CLI is still preferred when installed. Local
  and remote Macs alike.
- Codex voice conversations and Work threads from the Codex app are hidden by default;
  Settings › Agents (or `voice_threads` / `work_threads` under `[agents.codex]`) shows them.

### Changed

- Two machines agree on the newest peer protocol both speak (6, down to 0.4's 5) instead of
  requiring the same one.
- hopsesh never writes its files on a machine without hopsesh: the identity of one reached
  over SSH only is kept here until hopsesh is set up there.
- A Mac's sign-ins hidden from an SSH login are unknown, never a changed login; an original
  left on a machine without hopsesh is said to be unprotected (session list, move review,
  CLI); an unreadable account registry no longer hides a machine's sessions.
- Hopsesh's record of who ran a session is kept per folder, moves with the session and is
  shared between machines; inside Claude desktop it records desktop's own account.
- Agents' versions are probed in parallel.
- Version checks use semantic version precedence: a pre-release past a minimum counts (the
  Codex app's built-in 0.162.0-alpha), one before it does not. The Codex protection hook
  needs Codex 0.129.0 or newer (hooks and their review), down from 0.160.0.
- The protection card lists every detected agent, including one that cannot take the hook
  and why, says what each hook covers (Terminal, the desktop app), and keeps each step's
  result on screen until Done. "Not now" is remembered until the problems change.
- A skill copy installed by a newer hopsesh is never replaced by an older one.

- Sessions are attributed from every record of the account they ran under: Claude Code's
  per-run organisation stamp (not only Remote Control), Codex's session creator, and a new
  Hopsesh record written by its prompt hook. Runs that name the user match only that user,
  a session that changed accounts says so, and shared Team/Enterprise organisations name no
  one. To match them, Hopsesh reads the public identity next to each login on this machine
  (Claude Code's `oauthAccount`, Codex's account and user IDs); never tokens.
- Account filters, account groups, family names and move-back labels no longer change when a
  profile signs in to another account.

- CI: the weekly drift check compares from the code's version floors and watches the identity,
  record and hook formats hopsesh reads, and the Claude and Codex desktop apps; the skill is
  checked against the built program (and the release's) and a command-tree golden; remote
  scenarios run hopsesh over SSH with no hopsesh, nobody logged in, serve, 0.4.5 and offline.

### Fixed

- `hopsesh hosts setup` copies this hopsesh to a Linux machine of the same kind again
  instead of looking for a release: `uname -m` (x86_64, aarch64) is read as Go's arch name.
- Continuing a session from a machine without hopsesh in another agent says the original
  there is not protected, as a move does.
- hopsesh never stops the Codex app's process: its one app-server holds every app thread.
  Such a thread shows as open in ChatGPT desktop, with Open instead of a stop.
- The skill's reference named a `--fork` flag that does not exist.
- Claude Code sessions continue in place under the account signed in now (**Continue
  here**); Codex sessions that ran, or may have run, under another account are not resumed
  as they are (Codex would fail) but continue as a cleaned copy.
- The quick panel showed a profile's current email as each session's account.
- Sessions on other machines were shown as run by "another account" even when their root was
  signed in to it, because peers dropped the account fingerprint.
- The move review names the account that ran the session as its source account. It
  names profiles by folder and says who is signed in to each now, so a profile's label
  no longer changes with a new sign-in.

## [0.4.5] - 2026-10-14

### Fixed

- Sessions show the account that ran them, as Claude Code recorded it, instead of
  whichever account their profile is signed in to now. A profile that was signed in to
  another account before no longer labels that account's sessions with the new email;
  unrecorded sessions claim no account. Account filters and grouping follow suit.
- Status chips in the session list no longer get cut off mid-word: the account email
  shortens with an ellipsis and the Remote Control link folds to its icon when space is
  short, with the full text in tooltips and Details.
- Accounts offer **Sign in** only when a profile is signed out or its check failed; the
  sign-in check is a refresh button beside the status.

### Added

- The session list's status column is resizable from its header: drag, use the arrow
  keys (Shift for larger steps, Home/End, Enter to reset), or double-click to fit what the
  rows show. The width is remembered.

## [0.4.4] - 2026-10-13

### Fixed

- Closing the desktop app during a refresh now exits normally instead of hanging.
- The built-in terminal preserves complete input in order and reports write failures
  instead of silently losing bytes or leaving Codex waiting for an incomplete reply.
- Repository details say they are still being checked while discovery is pending,
  instead of incorrectly reporting that the checkout is missing.
- Movement indicators use the session list's right-hand status column, leaving room
  for session titles; session actions remain in the inspector.

- Local movement updates appear while other machines are still loading, preserving
  pending remote rows and selection. Return plans recheck the exact destination's
  current activity instead of requiring an already closed client to be ended again.
- Claude's verified default profile uses native configuration lookup for account
  probes and sign-in as well as resuming; explicit and custom roots stay isolated.
- Raising a History resource limit permits an immediate retry without a manual
  refresh. Settings invalidate obsolete reviews while preserving active transfers
  and their transports. Delayed process evidence can confirm terminal association
  without another scan, and concurrent tab exit does not deadlock that refresh.
- Background refreshes update list cells in place and keep compact rows at a stable
  height. Completed session lists stay visible throughout slower background reads.
- Session actions stay in the inspector instead of appearing over metadata on hover.
  Ending a reviewed original refreshes both sides before offering the move back.
- Unknown agent windows no longer display a made-up terminal badge or offer a Show action.
  Resuming the default Claude profile keeps its existing configuration and onboarding state.
- Native-fork cache results follow session identity rather than listing position.
  Reordering or adding sessions no longer attaches another conversation’s originals.
- Inspecting an original no longer replaces its conversation's parent row or adds
  duplicate rows after a refresh. Child rows name the actual session; blocked originals
  show “Blocked” and lead to the destination rather than resuming the protected source.
- The movement ledger no longer has an invisible 16 MiB cap. Settings → History exposes
  its size limit (64 MiB by default, up to 512 MiB), and limit failures link to that setting.
  Complete movement history is preserved, including ledgers larger than the former cap.

- Session list entries show where a conversation moved from or to, with the original
  visible as a selectable line underneath. The same movement labels appear in details,
  the terminal UI and CLI.
- Repository groups render their session rows without deferred WebKit visibility, which
  could leave an expanded group blank until another redraw.
- A return whose original is missing offers a reviewed new session on the same branch.
  A changed account observation no longer hides a missing original after a complete scan.

- A Claude Code session forked after it was compacted can be moved and continued. Its
  history starts at the compaction boundary, whose link to the earlier conversation
  points at a message copied after it; hopsesh refused it as "both copies changed:
  Claude branch has a forward parent reference".
- A move is always a move. The review no longer offers "Keep the old session running
  too", the source notice no longer offers "Fork here instead…", and `hopsesh pull` and
  `push` no longer take `--fork`: that option made a separate copy that was never blocked,
  silently overriding "Block the original". Separate copies hopsesh still makes on its own
  (both copies changed, bounded continuations) are called separate conversations.
- Moving back into a protected open original closes only its exact agent client before
  appending, then lets you reopen the same conversation without archiving it. Blocked clients
  still write bookkeeping with an old parent UUID; writing while they stayed open could
  leave returned messages outside the resumed history.
- Returning clears notices about forks from an earlier residency, so an unblocked
  original does not incorrectly say its old separate copy is still the destination.
- Large compact summaries and diagnostic attachments no longer make a real Claude
  session disappear when the lightweight head/tail windows contain only metadata.
- Return capacity accounts for instructions and tools already included in the original's
  measured usage. Near-limit originals carry a warning that the agent may need its own
  compaction before answering. When a new session is needed, the review explains why
  and does not ask you to end an original that will not be written.
- Blocking or warning in a moved session's original works on a default install. The
  protection hooks always pass the settings and state folders; naming the default
  folders explicitly made hopsesh look for this machine's identity in the wrong place,
  so the hook let every prompt through. A flag naming the default folder now changes
  nothing.
- An original that once had a separate copy is blocked again when it is moved. The move
  and the earlier copy were judged ambiguous, so no notice reached the agent's hook and
  the original was not blocked, while hopsesh showed it blocked.
- Opening a moved session in the Codex app shows its command without an empty
  `cd ''` in front.
- `hopsesh notices status` (and install and remove) run through the `hopsesh` command link
  recognise the hooks the app installed, instead of reporting them absent and installing
  a second set.

## [0.4.3] - 2026-10-11

### Changed

- The Sessions protection warning is one card: a short checklist (the hopsesh command,
  then each agent), one "Set up protection" button that installs the command and every
  hook, "Approve in Codex…" only when Codex's approval is the last step, and "Not now".
- Agents are named without account labels ("Codex", not "Codex · Codex default ·
  you@example.com"); the account appears only when an agent has several. A moved original's
  row says where it went in a few words, and its details say it once.

### Fixed

- The desktop app no longer burns CPU and rewrites its session catalog while idle. The
  catalog stored each session's full lineage revision graph (tens of megabytes on a long
  session) and rewrote it several times per refresh, about 20 MB/s of disk writes. It now
  keeps only what browsing shows (78 MB → 0.4 MB on a busy machine), writes nothing when a
  refresh finds no change, gives back the space once, and keeps its journal small.
- Refreshes no longer re-read and re-hash every moved session's whole transcript (hundreds
  of megabytes for a long Codex session) when nothing in that session changed, or rewrite
  each session's movement record. In the background the menu bar's list refreshes every
  five minutes instead of every minute.
- Refreshing unchanged sessions is nearly free: lineage files, native fork checks, each
  conversation family's comparison and each folder's git state are reused until a file
  they come from changes (by size and modification time), so a refresh opens nothing that
  did not change. When one copy of a moved session grows, only that copy is read again.
- An idle app writes nothing: the discovery lease is an OS file lock instead of a
  database row, and the catalog is not rewritten for check times or row order alone.
- The app no longer rescans for every write another agent makes to its session: changes
  refresh this machine at most every 5 seconds while you look at hopsesh (its window
  focused or the menu bar list open) and every 5 minutes otherwise, and a change no
  longer deletes cached summaries from the catalog.
- While nobody looks at hopsesh it stops watching session files altogether (each file
  event cost the app tens of wakeups, and agents write their sessions many times a
  second): an idle app now wakes about twice a second instead of over a hundred times.
  Looking at it again re-arms the watch and refreshes.
- A large native Codex fork no longer costs minutes of CPU and gigabytes of memory at
  every start: fork verification streams both rollouts instead of reading them whole,
  a lineage too large to record is refused before it is built, and finding the newest
  revisions of a long history is linear instead of quadratic.
- The desktop app keeps its memory near what it uses (a soft limit of 384 MiB, which
  `GOMEMLIMIT` overrides) instead of letting one large session read leave hundreds of
  megabytes resident.
- CI holds the app's idle resource use to budgets on Linux and macOS (`idle resources`):
  nobody looking means no rescans, no session reads, no writes, under 1% CPU and few
  wakeups, while another agent keeps writing its session and a large native fork is
  verified at the start.
- Two front ends opening the catalog at the same moment no longer leave one of them
  without it.

- A moved original's status no longer runs under the row's action button, and counts read
  "1 transfer", not "1 transfers".

## [0.4.2] - 2026-10-10

### Added

- The original of a moved session is blocked until you move it back (default), or only
  advised, or left alone (Settings › General, `original` in `config.toml`). Block mode
  refuses new prompts through the agent's hook and explains why; moving back clears it.
  "Remove block…" in the app, `U` in the TUI or `hopsesh unblock <session>` releases one
  original, with a warning that continuing there makes the copies diverge.
- Clear moved / original indicators: `◆ Moved out`, `● Moved copy`, `↩ Returned`,
  `! Diverged` with where the session went or came from, in the list, inspector, TUI and
  `hopsesh ls`/`show`. The old `movement_notices` setting is replaced by `original`.
- Codex hook trust: hopsesh asks Codex whether it trusts the hopsesh hooks and says when
  they are waiting for your approval in Codex (`/hooks`), instead of assuming installed
  hooks run. It never approves hooks for you.
- Installing the skill or the hooks from the app requires the hopsesh command, which the
  app offers to install first; a broken command link is reported.
- Settings › History (and `hopsesh history`): a lower context budget for transfers,
  "recent turns only" for older history, and memory/record/archive/file limits. Reaching a
  limit stops before anything is written and names the setting; history is never
  silently truncated. `pull --context-budget/--older` and the plan override them once.

### Changed

- Session titles are no longer changed to show movement; hopsesh shows it in its own
  views. A move, continuation, push or hand-off leaves the source's title as it was, and
  the destination gets the session's own title (no "(from …)" suffix). The list, TUI and
  app derive "moved to", "prepared in" and "continued in" from lineage. The `mark_moved`
  setting, `--no-mark`, the "Label the source session title" toggles and the deferred
  labels for open sessions are gone; an old `mark_moved` line in `config.toml` is ignored.
  Labels written by earlier versions are still read so they don't show as part of a
  title, and a return still clears them. For module authors: the `Marker` capability,
  `agent.Mark`, `MarkTitle` and `ParseMarkTitle` are removed; `Summary.LegacyLabel` and
  `StripLegacyLabel` read old labels.

### Fixed

- GUI “Check now” fetches the latest release immediately, even when daily automatic
  checks are off. Manual checks show progress and failures instead of reporting a
  cached or unavailable result as the newest version.
- A new Claude Code session's context uses the account's current model (from its most
  recent sessions) instead of a 64K fallback; Codex uses the window it reports itself.
- Transfers use the whole context budget: space the older-history extract leaves goes to
  more recent turns verbatim. The plan no longer repeats the carry-over summary as a
  warning.

- Open originals have a clear return status card and guided exit instructions,
  with an explicit check-and-review action instead of silently switching apps.
  Move menus omit empty sections and explain the blocker without internal IDs.
- Claude/Codex round trips reuse the exact original session across runtime profiles
  and first login observations, appending only missing portable work while preserving
  original records, IDs and historical bindings. Independent work and live writers
  still block; adapters without portable append retain a same-branch copy fallback.
- Claude return capacity uses native request usage and documented model windows
  instead of forcing long sessions into a new copy through a 64K byte fallback.
  Context overrides are rechecked, and genuinely full destinations still roll over.

## [0.4.1] - 2026-10-10

### Added

- Saved session metadata appears immediately in GUI, Quick access, TUI and
  `hopsesh ls --cached`, with progressive discovery, independent source retries,
  private summary caching and reconciled local file notifications.
- Session account labels and grouping across GUI, TUI and CLI. Account groups
  include retained source copies after a move and keep same-email profiles separate.

### Fixed

- GUI and TUI background scans keep independent settings snapshots, preventing
  cloud settings changes from corrupting catalog keys or crashing active scans.
- Claude/Codex sign-in detection, Codex initialization ordering, and account
  refresh when the vendor sign-in terminal exits. Remote discovery retains public
  owner-machine identity metadata and explains SSH/Keychain check limitations.
- Background refreshes preserve selected conversations, focus, menus and scroll;
  early summaries retain provisional repository metadata during enrichment.
  Large session lists render bounded rows while preserving keyboard navigation.
- Scanning one machine does not rescan every peer. Remote reconciliation runs
  independently of local updates; Tailscale CLI failures are visible and peers
  without MagicDNS remain discoverable.

### Security

- Build with Go 1.27.2, which fixes the standard-library vulnerabilities reported
  against the previous pinned toolchain.

## [0.4.0] - 2026-10-08

- Imported conversations now end with a clearly attributed Hopsesh import notice, rather
  than a fabricated agent promise to start working. GUI, CLI and TUI explain when the
  destination still needs your first message; opening the desktop app only shows the chat.

hopsesh now works with the coding agents' clouds: it hands a session to Claude Code on the
web, Codex cloud, the GitHub Copilot cloud agent, Jules, Devin or Amp, brings their sessions
home, and hands one cloud's session on to another, always through the vendors' own
command-line tools, signed in as you. The desktop app gets a terminal of its own, the
hopsesh Terminal window, and sessions you open elsewhere go to a tab of iTerm2 or your other
terminal app. Codex cloud, Copilot, Jules, Devin and Amp support is experimental: Copilot,
Jules, Devin and Amp have been tested against stand-ins of their tools only, and Codex cloud
works only with older Codex cloud environments, because the `codex` command can't see
environments made in today's Codex cloud. The configuration format changed: after upgrading,
start fresh and add your machines again.

### Added

- **Terminal panels in the main window.** Choose Separate window, Bottom panel or
  Right panel in Settings → Terminal. Resize, maximize, hide, dock and detach the
  terminal while preserving its programs, screen, scrollback and input state.
  A failed move keeps the original terminal view usable.
- **Conversation families.** Group sessions and terminal tabs by verified forks and
  transfers in the GUI, TUI and CLI. Name and collapse families, distinguish branches
  from copies, and associate existing shells without changing conversation lineage.
  Native Codex forks require inherited-history evidence; unverified sessions stay separate.

- Choose System, Light or Dark in Settings → General → Appearance. The saved choice
  updates Hopsesh, Quick access and open terminal tabs immediately; System follows
  live OS changes. macOS native window chrome follows the same choice.

- Durable movement notices and branch-aware return destinations. Transfers report
  preparation until new agent work is observed; forks keep the original available.
  Notices can be disabled without losing lineage or returns. Receipts now require
  `lineage/5` and peers protocol 5; older versions are refused without migration.
  See [movement and return](docs/movement-return.md).


- **Menu bar and system tray Quick access.** Choose the supported Dock/taskbar/tray
  placement in Settings → Desktop, independently of login startup and window-close
  behavior. Search sessions, preview conversations, open exact session details and focus
  existing terminal tabs from the compact window. Linux detects tray support and keeps
  normal app access when the host is unavailable. See [Desktop presence](docs/desktop-presence.md).
- **Cloud sessions.** `hopsesh clouds` lists the clouds hopsesh can reach: Claude Code cloud
  (`claude-cloud`), Codex cloud (`codex-cloud`), the GitHub Copilot cloud agent
  (`copilot-cloud`), Jules (`jules`), Devin (`devin`) and Amp (`amp`). Each is off until you
  allow it (`hopsesh clouds allow <cloud>`, `clouds deny` to turn it off again), and
  `hopsesh clouds test` checks its login and the commands hopsesh uses, read-only. hopsesh
  reaches a cloud only through the vendor's own tool (`claude`, `codex`, `gh`, `jules`,
  `devin`, `amp`), run on this machine and signed in as you: it never reads a login or calls
  a vendor's servers, and the cloud sessions it starts run on your plan. `hopsesh ls --cloud`
  (or `hopsesh ls <cloud>:`) lists cloud sessions, with the local sessions Claude Code's
  Remote Control mirrors.
- **Hand a session off to a cloud:** `hopsesh handoff <session> --to <cloud>` (`hopsesh plan
  <session> --to <cloud>` shows the plan first) starts a cloud session that continues one on
  this machine or on another of yours. No cloud takes a conversation, so the cloud agent
  gets a briefing of about 2,000 tokens as its first prompt (likely secrets masked; you can
  read and edit it) and the code on a branch. A clean branch already on GitHub goes as it
  is; otherwise hopsesh pushes a `hopsesh/handoff/<date>-<id>` branch with a snapshot of the
  unpushed commits and changed files, leaving your checkout, index and branch as they were.
  Untracked files go only when you name them (`--untracked`); credential-like files (`.env*`,
  SSH keys, `*.pem`, `*.key`, …), Git LFS files and files over 50 MB never go.
  `--history-file` also commits the conversation as `.hopsesh/handoff.md`, and `--bundle`
  lets Claude Code upload a repository that isn't on GitHub. The session here is marked, and
  `hopsesh undo` deletes the branch (while the cloud hasn't pushed to it) and the mark; the
  cloud session stays in the vendor's list for you to archive there.
- **Claude Code cloud, both ways.** Claude Code starts a cloud session, and copies one home,
  only in a terminal you can answer, so hopsesh runs both steps where you see them: in your
  terminal from the command line, in the terminal UI (which hands over its terminal and
  comes back), or in the app's hopsesh Terminal window (or your own terminal app). A
  hand-off runs `claude --cloud "<briefing>"` in a hand-off folder hopsesh keeps for each
  repository and reads the session's link Claude Code prints, or asks you to paste it. The
  first time, Claude Code asks whether you trust that folder: you answer it, once per
  repository, and hopsesh never answers it or changes Claude Code's settings to skip it.
  `hopsesh pull claude-cloud:<id>` (or the session's link) makes a new worktree of its
  repository and runs `claude --teleport` there (`--run`, or the command to paste). Claude
  Code saves its copy only after you send a message in it: send one (even "ok") and
  hopsesh picks the copy up, checks it against the briefing when hopsesh
  started that cloud session (otherwise it says how many messages came), keeps the cloud's
  `claude/…` branch as `hopsesh/from/claude-cloud/…` and records it all for undo. `--in
  codex` continues it in Codex, and `--code-only` brings the branch alone. An agent running
  hopsesh has no terminal to answer in, so the plan says you have to run these steps
  yourself.
- **Codex cloud, both ways (experimental).** It works with older Codex cloud environments
  only: the `codex` command can't see environments made in today's Codex cloud, and hopsesh
  says so. `hopsesh handoff <session> --to codex-cloud --env
  <environment>` starts a task with the briefing and the code on a branch, or with a few
  changes as a starting diff on a branch already pushed (`--starting-diff`); `--attempts`
  asks for several attempts. The plan suggests the environments your recent tasks used, and
  hopsesh remembers your pick for the repository (`hopsesh clouds env codex-cloud`).
  `hopsesh pull codex-cloud:<id>` brings a task back: its diff committed on
  `hopsesh/from/codex-cloud/<id>` in a new worktree, and its title and outcome written as a
  new Codex session there (`--in claude` writes a Claude Code session). Only the first
  attempt comes back. hopsesh needs your `codex` signed in with ChatGPT and never reads its
  login.
- **Copilot, Jules, Devin and Amp (experimental).** Hand a session off with `--to
  copilot-cloud`, `jules`, `devin` or `amp`, list their sessions, and bring their code into a
  new worktree: Copilot's and Devin's pull request branch, or Jules's patch committed on
  `hopsesh/from/jules/<id>`. Copilot's session log and Amp's thread come home as text,
  written as a new session of the agent the session was handed off from (else Claude Code;
  `--in` picks another). Jules's and Devin's messages and an Amp orb's code stay in their
  clouds. Jules, Devin and Amp can't be told which branch to start from, so the briefing
  asks the cloud agent to check the handoff branch out first, and the plan says so. Most of
  these tools' output is undocumented: hopsesh reads it defensively and has been tested
  against stand-ins of them only, not against the real services.
- **Cloud to cloud:** `hopsesh handoff <cloud>:<id> --to <other cloud>` brings a cloud
  session here first, as `hopsesh pull` does, keeps that copy, and hands it off from here. A
  Claude Code cloud session goes on to Codex cloud from its own `claude/…` branch as it is;
  a Codex cloud task's diff is committed here and pushed on a handoff branch. The plan shows
  both legs and what the trip loses, and one `hopsesh undo` takes both back. `hopsesh clouds
  continue <hop>` goes on with a hop whose first leg ran in another terminal.
- **Add a cloud's work to the original session:** `hopsesh pull <cloud>:<id> --append` adds
  what came back to the session it was handed off from, when that session is as you left
  it. Its own turns stay byte for byte, and undo cuts the addition off again.
- **Branch clean-up:** `hopsesh clouds cleanup` lists the handoff branches hopsesh pushed and
  the clouds' own branches it brought home (`claude/…`, `copilot/…`), asks each remote,
  read-only, whether their work is in its default branch (by history, or a merged pull
  request where `gh` is installed), and deletes the merged ones only when you confirm, each
  only while it is where hopsesh saw it. Undo pushes them back. `delete_branch = "on-undo"`
  or `"never"` under `[clouds.<name>]` keeps them.
- **Clouds in the app:** a **Clouds** group in the sidebar; **Move → Hand off to ‹cloud›…**
  on every session, local or in a cloud (a cloud hopsesh can't use is listed with the reason);
  the hand-off sheet with the editable briefing, the branch, what stays on this machine and
  the options; the steps as they run, and a done screen with the link and Undo; **Bring to
  this Mac…** and **Get the code…** on cloud sessions; **Paste a cloud link** and **Find in Claude
  Code**; a card per cloud under **Machines** with Turn on, Test, the Codex cloud environment
  per repository and **Sign in**, which runs `claude auth login`, `codex login
  --device-auth` or `gh auth login --web` in a tab that records nothing; and **Activity →
  Look for merged branches**. In the terminal UI: clouds in the header and as rows, `enter`
  brings one here, `c` hands a session off, `e` picks the Codex cloud environment and `S`
  the starting diff.
- The skill handles "hand this off to Claude Code cloud" (or to any of the other clouds): the
  agent shows the plan and asks first. For Claude Code cloud it gives you the command to run
  in your own terminal. With `--add-rules`, `clouds` and `clouds test` run without asking,
  while `handoff`, `clouds cleanup` and `clouds continue` always ask.
- **The hopsesh Terminal window:** the app has a terminal of its own, a window with tabs.
  **Resume in hopsesh Terminal** runs a session in a tab, and so do Claude Code's hand-off
  and bring-back steps, cloud sign-ins and **Open a shell in its folder**. hopsesh starts the command and you do all
  the typing: it never writes into a program or answers a question for you. Each tab shows
  whether its program runs, waits for you or has exited (with its code), and has **Open in
  my terminal**, which ends the tab and runs the same command in your terminal app after
  asking. Banners say when Claude Code asks whether it trusts the hand-off folder (you
  answer it in the tab) and, when bringing a session back, to send one message, then that
  the copy is saved; the done screen says when the tab ended before Claude Code saved a copy.
  Copy, find and clear, links that open only after you confirm the whole address,
  Shift+Return for a new line in Claude Code, a screen reader mode, and colours that follow
  the app's light or dark look. Ctrl+` moves between the terminal and your sessions. It
  uses xterm.js 6.0.0 (MIT), shipped inside the app.
- Sessions running in a tab show **In a tab** and **Waiting for you** and count in **Needs
  you**; the sidebar and the title bar show the terminal and how many tabs wait. A session
  runs in one tab at most: Resume shows its tab instead. On macOS a tab you can't see that
  waits for you raises a notification (at most one every 10 seconds) and a Dock badge; on
  Windows the terminal's taskbar button flashes. Quitting hopsesh while programs run in its
  tabs asks first and lists them, and closing the window hides it while they run (**Keep
  tabs when the window closes**).
- **Settings → Terminal:** where sessions, hand-offs and bring-backs open (**In this
  window**, the default, or **In my terminal**; a session's Resume menu picks another place,
  remembered for that agent), your terminal app, the
  font, its size, scrollback (5,000 lines by default), keeping tabs when the window closes,
  notifications, the screen reader mode and, on Windows, the bundled console host. The
  choices are saved under `[terminal]` in the configuration. What a tab shows is kept in
  memory only, never written to disk or a log.
- On Windows the app and its installer carry Microsoft's ConPTY (`conpty.dll` and
  `OpenConsole.exe`, MIT) in a `conpty` folder, which the tabs use instead of the older one
  built into Windows. Tabs never run batch files, so for an npm command shim (such as
  `codex.cmd`) a tab runs the program behind it directly, and so do the command line and
  the terminal UI.
- **Your terminal app:** sessions, teleports and hand-off steps that hopsesh opens outside
  its own window go to a new tab in iTerm2's front window when iTerm2 is installed (else a
  Terminal window; Windows Terminal on Windows). The tab runs hopsesh's own launcher with an
  id, never a title or a prompt. In iTerm2 the tab gets a badge with the session's title,
  agent and machine, and `user.hopsesh_title`, `user.hopsesh_agent` and
  `user.hopsesh_machine` variables for your own title or status bar; it keeps the tab open
  with the exit code shown when the agent ends.
- `hopsesh open <session>` resumes a session on this machine in your terminal app
  (`--terminal <id>` picks one, `--here` runs it in this terminal). `hopsesh terminals` lists
  the terminal apps, chooses one (`--use`) and sets where the app resumes sessions
  (`--resume`). `hopsesh pull --run --terminal <id>` starts the moved session in a new tab.
- **A running session is shown, not started twice:** **Show in ‹terminal app›** in the app
  and `hopsesh open` bring its iTerm2 or Terminal tab forward, found from the agent's own
  process and the terminal it runs on, never from what the tab shows. Resuming a session
  that already runs is refused.
- When macOS denies hopsesh control of iTerm2, the launch opens in Terminal and the app says
  so; when Terminal is denied too, you get the command to copy. hopsesh only opens tabs and
  brings them forward, from a fixed list of AppleScript lines: it never types into or reads
  a tab, and never changes iTerm2's settings or installs its Claude Code integration.
- **iTerm2's Python API, when you have turned it on yourself:** hand-off steps open in a
  split beside the session you are in, the app learns at once when a step's tab is closed
  and shows how a session you opened there ended ("exited N", or "closed" when the tab was
  closed first), and finding and focusing a session's tab go through the API. hopsesh's
  client can open, split, find and focus tabs and set its own labels; it has no request
  that types into a session or reads its screen. With the API off, or on any error, hopsesh
  uses AppleScript, and it never asks again after you said no.
- `hopsesh agents --json` includes each module's spec: its programs, data folders, the
  secrets it never opens, instruction files, features, desktop apps, and its clouds with
  their fidelity, needs and the upstream changes the drift check watches.
- Each release has a test bundle, `hopsesh-testbundle-<version>.tar.gz` (with a `.sha256`,
  in `checksums.txt` and with build provenance): the stand-in agents for six platforms, the
  agents' fixtures, the modules' specs and scrubbed payloads other projects contribute, so a
  project that ships hopsesh can test against exactly that version. See
  `testbundle/README.md`.
- For module authors (the SDK is v0 and changes with the app): cloud capabilities
  (`CloudLister`, `CloudSender`, `CloudStepReader`, `CloudFetcher`, `CloudAdopter`,
  `CloudLinker`, `CloudTester`, `CloudFollower`, `CloudArchiver`), clouds declared in
  `Spec.Clouds` (with the cloud's sign-in command and `BriefBranch` for a cloud that can't
  name its starting branch), cloud-only modules (`agent.NoLocal`), `Spec.TerminalEnv` for
  variables a module's programs get in the app's tabs, `agent.LinksIn` and `agent.LinkOn`,
  which read links on an exact host only, and the cloud conformance kit
  (`agenttest.RunCloud`, `agenttest.RunCloudWith`).

- **The sessions screen, redesigned.** The sidebar lists places: Needs you, All sessions,
  This Mac and your other machines, and the clouds that are on. The list groups by
  repository, location, agent, status or last active (or not at all), sorts within the
  groups, has comfortable and compact rows (compact on its own for 150 sessions or more, or
  when the list is narrower than 600px), and its groups collapse (⌥-click for all). The
  Filter menu (⇧⌘F: status, location, agent, repository, last active, has; is / is not)
  shows as chips, beside a text filter (⌘F) and the Display popover (⌘J, also in the View
  menu); all of it but the text is kept in `[list]` and `[list.filter]`. The sidebar and
  the details panel can be resized and hidden (dividers, the title bar's buttons, the View
  menu: ⌃⌘S and ⌥⌘I, Ctrl+B and Ctrl+I on Windows), kept in `[window]`; on macOS the title
  bar is 52px and the sidebar button sits where AppKit puts its own.
- **One set of actions:** Resume in ‹place›, Show in ‹place›, Bring to this Mac…, Send to
  ‹machine›…, Continue with ‹agent›…, Hand off to ‹cloud›…. The details panel puts them in
  one row: the main action as a split button whose menu lists the other places (the one
  you pick becomes that agent's default, `[agents.<id>] place`), Move ▾ (an action that
  can't run now stays, with its reason) and ⋯ (Rename…, which writes the title into the
  agent's own data and can be undone, reveal the file, copy the resume command or id).
- **What a session is and where it is open:** the details panel shows the end of the
  conversation (the last two exchanges, a line for each turn's tool calls, Load earlier,
  Open transcript), read on its machine and never during a scan; markdown is rendered
  locally, raw HTML stays inert and images never load (Settings → General → Show
  conversation previews turns it off). Rows and the panel show where a session is open:
  hopsesh tabs, iTerm2, Terminal, Windows Terminal, an editor, tmux, ssh or the Claude app,
  from the agents' own registries and the process table every few seconds while the
  window is in front (Apple Events only when you click Show); two processes on one session
  say "Open twice". Titles never need a model: the title given, the name the Claude app
  gives, the agent's own, the first prompt or reply, else "Untitled · folder (branch)".
- **More in the app:** setup is one line on All sessions; the list refreshes this machine
  every minute while the window is in front; in the palette, Enter shows a session in the
  list and ⌘Enter runs its action; cloud sessions carry a cloud badge; "In the cloud" leaves
  out Remote Control mirrors, which run on their machine; added machines are scanned
  straight away, with Retry when a scan fails; Move offers only the clouds that are on.
- **Account profiles:** name and tag independent Claude Code and Codex accounts (Settings →
  Accounts, `a` in the terminal UI, `hopsesh accounts`, one store), find their folders here
  and on allowed machines, and sign in with the vendor's own command. A transfer plan names
  its destination profile, and plans refuse edited profiles or a login that changed. A
  return across profiles becomes a portable copy and leaves the original as it was; if both
  copies changed, hopsesh offers a separate branch and never merges. See
  [Accounts](docs/accounts.md).
- **Codex sessions open in the Codex app** with the exact thread selected (the Resume menu,
  `hopsesh open <session> --app`); an account in a custom folder opens in a terminal,
  because the app's links can't select it.
- Module SDK: `Previewer` (`preview`) and `Renamer` (`rename`), `PreviewText` and
  `BuildPreview`; `LiveInfo.Procs` lists every process that has a session open, and
  `LiveInfo.Name` the name the running agent gives it.
- A cloud hand-off's tab runs in the background and comes forward when Claude Code asks
  something or the step fails. Tabs whose program ended well close on their own (Settings →
  Terminal → Close a tab when its program ends).

### Changed

- **Upgrading from 0.3: add your machines again.** The configuration format is now schema 4,
  with `[clouds.<name>]` and `[terminal]`. A configuration file from 0.3 is refused, never
  converted: the app offers to set it aside and start fresh (the old file stays next to the
  new one as `config.toml.old-<date>`), and the command line names the file to move aside.
  Then add and allow your machines again. Your sessions are not affected. A configuration
  file written by a newer hopsesh is reported as newer: update hopsesh.
- Lineage manifests (the `.hopsesh.json` file beside each session hopsesh moved) have a new
  format (`lineage/4`) that records cloud copies, account profiles and forks. Manifests written by 0.3 are not read: a session
  moved with 0.3 is treated as if hopsesh had not moved it before. Update hopsesh on every
  machine where you run it, so they read each other's manifests.
- The peer protocol is now 4: a push between hopsesh 0.3 and 0.4 stops at hello and names
  the machine to update to 0.4.0 or later.
- The app now resumes sessions in its hopsesh Terminal window by default. To open them in
  your terminal app as before, choose **In my terminal** in Settings → Terminal, or pick
  the place from a session's Resume menu. The command line still runs sessions in your terminal.
- The macOS app's Automation permission text names your terminal app (iTerm2 or Terminal)
  and says hopsesh only opens tabs and brings a session's tab forward.
- The macOS app's self-update opens the new disk image with `diskutil image attach` on
  macOS 27, which deprecates `hdiutil attach`, and with `hdiutil` on earlier systems.

### Fixed

- Keep bounded transfers readable: quote original conversation records and compaction
  summaries, preserve message formatting, fence tool output and retain the current
  user request separately. Very small context allowances block conversion instead of
  silently dropping the request; full portable archives remain available.
- Use the same detected-agent names under local and remote machine sidebar rows,
  including installed agents with no sessions; keep connection failures explicit.
- Wait for native window readiness before changing desktop placement or focusing
  early reopen and Quick access requests, preventing a Windows WebView2 startup crash.

- Preserve transfer-review scroll position when options change, explain unavailable
  account emails without repeating profile labels, match the close-behavior explanation
  to the selected setting, and label missing journey origins instead of showing `/`.

- Make window-close behavior default to keeping Hopsesh running in the background,
  independently of menu-bar or tray placement on macOS, Windows and Linux. Preserve
  explicit Quit preferences and reopen the hidden window when launching Hopsesh again.
- Show selectable instruction files and text previews in transfer review, distinguish
  account profiles from verified identity, explain live-source snapshots and deferred
  moved labels, and place a remembered launch choice beside Continue. Single-account
  destinations display their identity without a redundant Default selector.

- Use the main window’s agent icons in Quick access. Put this machine first in
  Accounts and give remote setup notices the same collapsible machine grouping.

- Explain remote account setup prerequisites on the Accounts screen instead of
  silently omitting connected machines without a Hopsesh identity. Replace the
  sun-shaped Settings icon with a recognizable gear.

- Show pending actions, screen loading, retryable read failures, and terminal
  connection status throughout the GUI and Quick access. Keep previous sessions
  visible during refresh, lock pending saves, prevent repeated session launches,
  ignore obsolete navigation/plan responses, and stop reporting failed copies as
  successful. Add delayed/failing-response browser scenarios to the CI GUI matrix.

- Show a startup screen immediately while the bridge and first scan load. Report
  module/initialization failures with a reload action; keep shortcuts from operating
  on an uninitialized inventory and offer recovery when startup is unusually slow.

- Open the selected Claude Code session in Desktop instead of only activating the
  app. Use the supported CLI for saved sessions, with a temporary PTY and visible
  errors; focus a currently owned Desktop session only on a verified app build.
  Gate unsupported versions/platforms/profiles. Replace the tray arrows with the
  official Hopsesh arch and dots, rendered as a macOS template image.

- Avoid false divergence on portable returns when the first account observation rotates
  a profile binding. Verify the original's native history while keeping native append
  restrictions and independent-work conflict checks intact.

- Prevent oversized working contexts in Claude/Codex conversions, vendor imports, cloud
  returns and repeated round trips. Count final briefings and existing active context;
  preserve portable text in journaled archives with bounded retrieval. Full destinations
  can roll over to a new native session on the same logical branch. Recovery is available
  in the GUI, TUI and CLI; originals remain available. See [context safety](docs/context-safety.md).
- Keep Codex sessions with large first messages visible. Report imported history and
  preparation status accurately; enforce edited cloud briefing limits and record cloud
  return conversion losses.


- Windows UI validation waits for the actual main window and uses the remote-session
  continuation label. Screenshot failures now fail CI and retain their own reports.
- The install script (`curl … | sh`) failed on macOS in a terminal with a UTF-8 locale
  ("arch…: unbound variable"): macOS's /bin/sh read the "…" after `$arch` as part of the
  name.
- With hopsesh's settings or state in other folders (`HOPSESH_CONFIG_DIR`,
  `HOPSESH_STATE_DIR`), a session or step opened in iTerm2 or Terminal couldn't find its
  launch: the terminal app doesn't pass on hopsesh's environment. hopsesh now passes the
  folders to the tab itself.
- A Claude Code session resumed in a terminal that a Claude Code session had started
  (directly or through the terminal app) inherited its CLAUDE_CODE_CHILD_SESSION marker,
  and Claude Code then saved nothing of it. hopsesh now removes Claude Code's session
  markers before it resumes a session.
- Reading a Windows machine with many sessions could stall for 30 seconds and then fail:
  the long script hopsesh sent there over standard input sometimes never arrived. Such a
  script is now uploaded over SFTP, run from the file and removed.
- One session folder that git could not read quickly, such as a folder in iCloud Drive or
  OneDrive whose files are not downloaded, made every scan wait for it, and with it
  `hopsesh ls`, `plan` and `pull`, sometimes for minutes. Each git call hopsesh makes to read
  a folder now gets 20 seconds to answer (30 seconds on another machine over SSH), on macOS,
  Linux and Windows; a folder that is slow but answers is still read in full. A folder where
  git does not answer in time is reported as such, not as one without a repository: moving
  that session stops and says why, and the other sessions are not affected. `pull`, `plan`,
  `push` and `show` now ask git only about the folders of the session they name.
- Two operations started in the same millisecond could share an undo journal, so one's undo
  record overwrote the other's.

## [0.3.1] - 2026-10-04

Sessions from Windows machines now come over with their repository, the installers are
friendlier, and a move stops instead of guessing when the other machine's checkout cannot
be read.

### Changed
- The macOS disk image opens on a window: drag hopsesh to Applications.
- The Windows installer has a welcome page that says what it will do, a progress page, and
  a finish page that opens hopsesh and links to the getting-started guide. The licence page
  is gone; the LICENSE file is still installed.

### Fixed
- A Windows machine with more than a few dozen sessions lost its git details: the
  script that reads them, passed on the command line, outgrew cmd.exe's 8191-character
  limit. Long PowerShell scripts now go through standard input, and sessions from that
  machine come over with their repository again.
- When hopsesh cannot read the session's git checkout on the other machine (a dropped
  connection, say), it now tries once more and then stops and says so. Before, it took
  the folder for one without a repository: where the same path existed here (the same
  home folder on both machines), the session arrived without its branch or unpushed work.
- A Codex session that went to another machine and came back no longer keeps its "moved"
  mark in Codex's own list: the mark is the thread's name in Codex's shared index, which
  outlived the copy it marked.
- Unpushed commits and never-pushed worktree branches now come along from Windows machines
  too, through a git bundle (git over ssh does not work against Windows' OpenSSH, which
  runs commands through cmd.exe); before, hopsesh asked you to push them first.
- Moving or continuing a session from a Windows machine now rewrites its paths when its
  folder is a git repository: git reports `C:/Users/…`, the agents record `C:\Users\…`,
  and the two never matched, so the copy kept the other machine's paths.
- A session that ran in an agent worktree whose branch was never pushed now comes over
  with its branch, fetched straight from the other machine like unpushed commits on the
  checked-out branch (before, hopsesh stopped with "branch … exists neither locally nor on
  origin").

## [0.3.0] - 2026-10-03

hopsesh now works with more than one coding agent: Claude Code and Codex, each a module
behind a small SDK, and continues a session in the other agent. The desktop app comes to
Windows, and both apps update themselves. The configuration format changed; an older file
is refused and set aside (the app offers this), and machines are added again.

### Added
- The desktop app on Windows (amd64 and arm64): a per-user installer (no administrator
  rights) with a Start menu entry, the hopsesh command on your PATH and an uninstaller.
  Passwords can be remembered in Windows Credential Manager, sessions open in Windows
  Terminal (or PowerShell), and the window uses Ctrl shortcuts. Not code-signed yet, so
  Windows SmartScreen asks before the first run.
- Both apps update themselves: Settings → Updates → Install and restart, after the same
  checks as `hopsesh update` (release signature and checksum; on macOS also the same
  Apple developer and notarization). `hopsesh update` run from inside an app updates
  the whole app.
- Codex sessions: listing, live state, moving between machines (paths rewritten,
  encrypted content untouched), marks in Codex's own list, and Codex lists what hopsesh
  installs right away.
- Continuing a session in another agent, on another machine or the same one:
  `pull --in codex` / `--in claude`. The conversation arrives as text history (oldest steps
  summarised when long) or only a briefing (`--fidelity note`), with exact shell calls
  replayed natively where the target can (`--native`), or through Codex's own importer
  (`--via import`). Every plan shows a loss report and the briefing the other agent gets;
  `--note-file` adds a handoff note and `--carry-rules` your instructions for every project.
- Round trips across agents: going back adds only the new work to the original session,
  whose earlier turns (and their signed reasoning) stay byte for byte. Continuing on
  another machine also keeps the source agent's own copy there for that purpose.
- Lineage beside each session (`<session>.hopsesh.json`) that travels with it, so any
  machine knows a session's copies and hops.
- `hopsesh push <session> <machine>` sends a session to another machine's hopsesh, which
  receives it only after `hopsesh receive on` there; one `undo` reverses both sides.
- Codex: hopsesh tells whether Codex is working or idle, can quit an idle Codex session
  open here (`--stop-local`), and knows which account a machine's Codex is signed in to
  (from Codex itself; `auth.json` is never read). Moving a Codex session to another
  account drops the encrypted reasoning and compaction that only the old one can use.
- Sending to and from Windows machines with `push`.
- Windows: paths a session names by their 8.3 short form (`C:\Users\LIHUA~1\…`) move
  with their folder; hopsesh starts on a machine whose user name is in Japanese or Chinese
  through its short path; machines with Git for Windows on their PATH are recognised as
  Windows.
- The app can send a session on this machine to another one ("Send to…").
- `hopsesh agents` lists the supported agents and what each can do; `ls --agent` filters.
- The skill is written to every installed agent (Claude Code and Codex) as identical
  files, with per-copy drift detection and approval rules for each agent.
- A redesigned app: scopes (Needs you, each machine, each agent), sessions with their
  state and copies, a details pane with the session's history, the plan as a sheet with
  a summary and one-click fixes, a result page with the loss report, an Activity page
  with undo, a Machines page (receiving, login, host keys, discovery), tabbed settings,
  a ⌘K palette and keyboard control.
- Agents are pictured by their installed desktop app's icon (read on this machine; turn it
  off in Settings), else a mark the module draws, else their initials. Modules declare both
  in `Spec.Icon`.
- `[agents.<id>] import = true` sends continuations into that agent through its own
  importer by default.
- `HOPSESH_MACHINE` sets the name this machine has in marks and lineage.

### Changed
- `--desktop` is now `--app` (open in the agent's desktop app, where it has one).
- Undoing a mark or a line in an agent's shared index removes only hopsesh's own bytes,
  so lines written afterwards stay.
- `undo` refuses when a session it would change was used since (that work would be
  lost), including a session that came back from another agent and was continued; `undo
  --force`, or "Undo anyway" in the app, does it anyway.

### Removed
- The optional remote helper (`hosts helper`, `hopsesh agent`) and `hopsesh import`.
- The `live_policy` and top-level `remote_control` settings (remote control is now per
  agent).

### Fixed
- On Windows, `hopsesh trust` (and adding a machine in the app) works with servers whose
  host keys Windows' `ssh-keyscan` cannot read, such as Ubuntu 24.04's OpenSSH: the key is
  then read through one ssh connection and still shown for confirmation.
- Continuing a session in another agent on the same machine uses the session's own
  checkout wherever it is, instead of asking to clone it into the repos folder.
- A session is recognised as already being in a folder reached through a symlink (such as
  macOS's `/var`), instead of being moved onto itself.
- The terminal UI no longer carries out a plan you pressed `y` on while a changed one was
  still being worked out.

[0.12.4]: https://github.com/roeehrl/hopsesh/releases/tag/v0.12.4
[0.12.3]: https://github.com/roeehrl/hopsesh/releases/tag/v0.12.3
[0.12.2]: https://github.com/roeehrl/hopsesh/releases/tag/v0.12.2
[0.12.1]: https://github.com/roeehrl/hopsesh/releases/tag/v0.12.1
[0.12.0]: https://github.com/roeehrl/hopsesh/releases/tag/v0.12.0
[0.11.0]: https://github.com/roeehrl/hopsesh/releases/tag/v0.11.0
[0.10.0]: https://github.com/roeehrl/hopsesh/releases/tag/v0.10.0
[0.9.1]: https://github.com/roeehrl/hopsesh/releases/tag/v0.9.1
[0.9.0]: https://github.com/roeehrl/hopsesh/releases/tag/v0.9.0
[0.8.0]: https://github.com/roeehrl/hopsesh/releases/tag/v0.8.0
[0.7.0]: https://github.com/roeehrl/hopsesh/releases/tag/v0.7.0
[0.6.4]: https://github.com/roeehrl/hopsesh/releases/tag/v0.6.4
[0.6.3]: https://github.com/roeehrl/hopsesh/releases/tag/v0.6.3
[0.6.2]: https://github.com/roeehrl/hopsesh/releases/tag/v0.6.2
[0.6.1]: https://github.com/roeehrl/hopsesh/releases/tag/v0.6.1
[0.5.0]: https://github.com/roeehrl/hopsesh/releases/tag/v0.5.0
[0.4.5]: https://github.com/roeehrl/hopsesh/releases/tag/v0.4.5
[0.4.4]: https://github.com/roeehrl/hopsesh/releases/tag/v0.4.4
[0.4.3]: https://github.com/roeehrl/hopsesh/releases/tag/v0.4.3
[0.4.2]: https://github.com/roeehrl/hopsesh/releases/tag/v0.4.2
[0.4.1]: https://github.com/roeehrl/hopsesh/releases/tag/v0.4.1
[0.4.0]: https://github.com/roeehrl/hopsesh/releases/tag/v0.4.0
[0.3.1]: https://github.com/roeehrl/hopsesh/releases/tag/v0.3.1
[0.3.0]: https://github.com/roeehrl/hopsesh/releases/tag/v0.3.0
