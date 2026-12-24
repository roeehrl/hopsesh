<div align="center">

<img src="docs/assets/logo.svg" width="96" height="96" alt="hopsesh logo">

# hopsesh

**Move a Claude Code, Codex, OpenCode or Antigravity session to another computer, continue it in another agent, or hand it to the cloud, and bring it back.**

<p><a href="README.md">English</a> | <a href="README.zh-CN.md">简体中文</a> | <a href="README.ja.md">日本語</a></p>

[![Release](https://img.shields.io/github/v/release/roeehrl/hopsesh)](https://github.com/roeehrl/hopsesh/releases/latest)
[![CI](https://github.com/roeehrl/hopsesh/actions/workflows/ci.yml/badge.svg)](https://github.com/roeehrl/hopsesh/actions/workflows/ci.yml)
[![OpenSSF Scorecard](https://api.scorecard.dev/projects/github.com/roeehrl/hopsesh/badge)](https://scorecard.dev/viewer/?uri=github.com/roeehrl/hopsesh)
[![Go Reference](https://pkg.go.dev/badge/github.com/roeehrl/hopsesh.svg)](https://pkg.go.dev/github.com/roeehrl/hopsesh)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue)](LICENSE)
![macOS · Linux · Windows](https://img.shields.io/badge/platforms-macOS%20%C2%B7%20Linux%20%C2%B7%20Windows-0b6b62)

[Install](#install) · [Quick start](#quick-start) · [Another agent](#continue-in-another-agent) · [OpenCode](#opencode-experimental) · [Antigravity](#antigravity-experimental) · [Round trips](#round-trips) · [Push](#send-a-session-to-another-machine) · [Cloud sessions](#cloud-sessions) · [Ask your agent](#use-it-from-your-agent) · [On your phone](#on-your-phone) · [Why not…?](#why-not) · [FAQ](#faq)

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/hero-dark.gif">
  <img src="docs/assets/hero-light.gif" alt="The hopsesh macOS app lists Claude Code and Codex sessions from two machines grouped by repository; a Claude Code session is continued in Codex after a plan shows what carries over, what changes and what's left out" width="880">
</picture>

<sub>The macOS app, recorded with made-up machines and sessions (<a href="demo/README.md">demo/</a>).</sub>

Guides: [move a Claude Code session to another computer](https://codonic.dev/guides/move-claude-code-session-to-another-computer) · [continue it in Codex](https://codonic.dev/guides/continue-claude-code-session-in-codex) · [after moving a project folder](https://codonic.dev/guides/claude-code-history-after-moving-project-folder)

</div>

You started something in Claude Code on your desktop, and now you're on your laptop, or you
want Codex, OpenCode or Antigravity to take over. hopsesh shows every session of every agent
on all your machines and brings the one you pick here: in the same agent, or continued in
another one, with the repository, worktree and paths fixed up. Then it gives you the command
to continue.

- **Finds your machines** from Tailscale and `~/.ssh/config`, and connects only to the ones you
  allow, with your own `ssh`, keys and agent. Reading needs nothing installed there; machines
  without SSH keys can log in with a password.
- **Sets itself up on your other machines when you ask**: `hopsesh hosts setup studio` (or
  Machines › Set up hopsesh) copies this hopsesh there and starts it in your login session at
  each login. Then hopsesh sees who is signed in there (a Mac's Keychain included), protects
  originals left there, and runs sessions there that you work in here. See
  [Machines](docs/machines.md).
- **Lists every session of every agent** (Claude Code, Codex and, experimentally,
  [OpenCode](docs/opencode.md) and [Antigravity](docs/antigravity.md)) by repository:
  machine, agent, path, branch, worktree, last prompt, last activity, whether it's running,
  and where else it has been.
- **Moves a session safely**: finds the repo here or clones it, recreates the worktree, brings
  the code to the session's commit, rewrites paths, and shows a plan first. `hopsesh undo`
  reverses it.
- **Continues it in another agent**: `--in codex`, `--in claude`, `--in opencode` or `--in agy`,
  on another machine or this one. The plan shows exactly what carries over and what doesn't,
  plus the briefing the other agent gets.
- **Tracks round trips and forks**: verified compatible returns can add only new work.
  Across account profiles, hopsesh creates a portable conversation and preserves the original
  protected state. If both copies changed, it offers a separate branch; it never silently merges.
- **Works with the agents' clouds**: hands a session to Claude Code on the web or Codex
  cloud (and, experimentally, Copilot, Jules, Devin or Amp), brings their sessions home, and
  hands one cloud's session on to another, all through the vendors' own commands, signed in
  as you.
- **Works from inside your agent**: ask Claude Code, Codex, OpenCode or Antigravity "bring my
  laptop session here" and it plans with hopsesh, then moves only after you say yes.
- **Multiple accounts**: see who each tool (Claude Code, Claude desktop, Codex, the Codex app,
  OpenCode, OpenCode desktop) is signed in as on every machine, add account folders on any
  machine with hopsesh, start a session as one, and continue any session as another. Claude
  Code and Codex sessions show the account that ran them (OpenCode records none; Antigravity
  has no account folders yet). See [Accounts](docs/accounts.md).
- **Open a Codex conversation in its desktop app** from the Resume menu, with the exact
  thread selected. Custom account roots use a terminal because desktop links cannot select them.
- **CLI, TUI and a desktop app for macOS and Windows** on one engine, with `--json` output
  everywhere it matters. The app has a terminal of its own and also opens sessions in iTerm2,
  Terminal or Windows Terminal. The apps update themselves.

> Status: alpha. It works end to end on macOS and Linux, and the Windows app and installer are
> tested in CI on Windows Server 2025, including the real window. OpenCode and Antigravity
> support are experimental (what that means: [OpenCode](docs/opencode.md),
> [Antigravity](docs/antigravity.md)). hopsesh is an independent project, not affiliated with
> Anthropic, OpenAI, Anomaly (OpenCode) or Google (Antigravity).

## Install

macOS and Linux:

```sh
curl -fsSL https://raw.githubusercontent.com/roeehrl/hopsesh/main/scripts/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/roeehrl/hopsesh/main/scripts/install.ps1 | iex
```

Both check the download against the release's `checksums.txt` and its signature, and
`hopsesh update` installs later releases with the same checks.

With a package manager:

```sh
brew install roeehrl/tap/hopsesh            # macOS and Linux: the command
brew install --cask roeehrl/tap/hopsesh-app # macOS: the app
scoop bucket add roeehrl https://github.com/roeehrl/scoop-bucket; scoop install hopsesh   # Windows
```

A copy a package manager installed is updated by it (`brew upgrade`, `scoop update hopsesh`).

- **macOS app:** [download the signed, notarized `.dmg`](https://github.com/roeehrl/hopsesh/releases/latest/download/hopsesh-macos-universal.dmg)
  (macOS 13+, Apple silicon and Intel).
- **Windows app:** [download the installer](https://github.com/roeehrl/hopsesh/releases/latest/download/hopsesh-windows-amd64-setup.exe)
  (Windows 10/11; [arm64](https://github.com/roeehrl/hopsesh/releases/latest/download/hopsesh-windows-arm64-setup.exe)).
  It installs for your user only, no administrator rights, and adds the `hopsesh` command to
  your PATH. The installer isn't code-signed yet, so Windows SmartScreen says "Windows
  protected your PC": click **More info**, then **Run anyway**. A portable `.zip` of the app
  is on the [release page](https://github.com/roeehrl/hopsesh/releases/latest).
  On Windows 11 with **Smart App Control** turned on (mostly on new PCs), Windows blocks
  programs that aren't code-signed, with no "Run anyway" option. hopsesh isn't code-signed
  yet, so it won't run on those PCs until it is.
- **Linux packages:** `.deb`, `.rpm` and `.apk` for amd64 and arm64 are on the
  [release page](https://github.com/roeehrl/hopsesh/releases/latest), for example
  `sudo apt install ./hopsesh_<version>_linux_amd64.deb`.
- **From source** (Go 1.26+): `go install github.com/roeehrl/hopsesh/cmd/hopsesh@latest`

The other machines need only an SSH server (Remote Login on macOS, OpenSSH on Windows) and
their sessions. To continue in another agent, that agent must be installed here.

**Upgrading from 0.3?** 0.4 stores its settings in a new format and doesn't read the old
file: the app offers to set it aside and start fresh (the old file stays next to the new
one), and the command line names the file to move aside. Then add and allow your machines
again; your sessions are not affected. Update hopsesh on each machine where you run it.

## Quick start

```sh
hopsesh hosts                 # machines found in Tailscale and ~/.ssh/config (connects to nothing)
hopsesh hosts allow studio    # let hopsesh connect to one
hopsesh trust studio          # confirm its SSH host key
hopsesh                       # browse sessions and move one here
```

<img src="docs/assets/demo.gif" alt="The hopsesh terminal UI lists Claude Code and Codex sessions on two machines grouped by repository, then brings a Claude Code session to this machine and prints the resume command" width="880">

<sub>Recorded with <a href="https://github.com/charmbracelet/vhs">VHS</a> from <a href="demo/hopsesh.tape">demo/hopsesh.tape</a>.</sub>

A session is named `[<machine>:][<agent>/]<id-or-title>`. Leave out the machine to take the
newest copy anywhere, and leave out the agent when the title or id is unambiguous.

```sh
hopsesh agents                                 # supported agents and what's installed here
hopsesh ls --agent codex --json                # sessions of one agent, grouped by repo
hopsesh plan studio:"fix flaky tests"          # read-only preview of a move
hopsesh pull studio:"fix flaky tests"          # plan, confirm, move, print the command
hopsesh pull studio:claude/7f3c2a1e --in codex # continue a Claude Code session in Codex
hopsesh pull opencode/ses_3f1a2b --in claude   # continue an OpenCode session in Claude Code
hopsesh pull studio:claude/7f3c2a1e --in agy   # continue a Claude Code session in Antigravity
hopsesh pull 7f3c2a1e                          # no machine name: bring back the newest copy
hopsesh push 7f3c2a1e laptop                   # send it to a machine that runs hopsesh
hopsesh cd 7f3c2a1e ~/git/app-2                # same session, another checkout here
hopsesh hosts add nas alice@192.168.1.20 --password   # a machine without SSH keys
hopsesh doctor studio                          # agents, SSH, host trust and the skill
hopsesh hosts status                           # hopsesh, receiving, hooks and skill on each machine
hopsesh undo                                   # undo the newest move (--list shows more)
hopsesh cleanup 7f3c2a1e --dry-run             # the old copies of a session you continue elsewhere
```

### Shell completion

The `completion` command generates scripts for Bash, Zsh, Fish and PowerShell. With `hopsesh`
on your PATH, run the line for your current shell to enable completion in this session:

| Shell | Setup |
| --- | --- |
| Bash | `source <(hopsesh completion bash)` (requires Bash completion support) |
| Zsh | `autoload -Uz compinit && compinit && source <(hopsesh completion zsh)` |
| Fish | `hopsesh completion fish \| source` |
| PowerShell | `hopsesh completion powershell \| Out-String \| Invoke-Expression` |

To load it in new sessions, add the corresponding line to your shell startup file
(`~/.bashrc`, `~/.zshrc`, `~/.config/fish/config.fish`, or `$PROFILE`).
For installation options and prerequisites, run `hopsesh completion <shell> --help`.

### The app

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/app-dark.png">
  <img src="docs/assets/app-light.png" alt="The hopsesh app listing Claude Code and Codex sessions from two machines, grouped by repository, with live state and the last prompt" width="900">
</picture>

Same engine, with a plan sheet for each move: repository, worktree mode, what gets
rewritten, and what's left behind on the other machine. Sessions are grouped by repository,
machine, agent, status or age, with filters you can see as chips. Each session has one row of
actions: **Resume in ‹place›** (or **Show in ‹place›** while it runs, or **Bring to this
Mac…**), **Move** (**Continue with ‹agent›…** with a preview of the conversion, **Send to
‹machine›…**, **Hand off to ‹cloud›…**) and **⋯**, beside the end of its conversation and
where it is open now. Sending plans on the other machine, carries it out, and one Undo
reverses both sides. Settings has per-agent options, the terminal (below) and a **Receive
sessions** switch. It can also put the `hopsesh` command on your PATH (no administrator password) and
install the skill into your agents.

The app is the same on macOS and Windows; on Windows it says "this PC", uses Ctrl where macOS
uses ⌘, opens sessions in its own terminal window (or, if you choose, Windows Terminal or
PowerShell) and keeps passwords in Windows Credential Manager. It updates itself:
**Settings → Updates → Install and restart** checks the release's signature and checksum
(on macOS also the Apple developer and notarization), installs it and reopens.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/windows-app-dark.png">
  <img src="docs/assets/windows-app-light.png" alt="The hopsesh app on Windows listing Claude Code and Codex sessions from this PC and from studio, a Linux machine, grouped by repository" width="900">
</picture>

### The hopsesh Terminal

The app has a terminal of its own: the **hopsesh Terminal**, with tabs, docked below or beside
your sessions or in a window of its own. **Resume in
hopsesh Terminal** runs a session there, and so do the steps Claude Code needs a terminal for
(a hand-off to its cloud, bringing a session back), cloud sign-ins and **Open a shell in its
folder**. hopsesh starts the
command; you do all the typing, and it never answers a question for you, Claude Code's trust
question included. Each tab shows whether its program runs, waits for you or ended (with its
exit code), and keeps **Open in my terminal**, which ends it and runs the same command in your
own terminal app. A session runs in one tab at most, and the sessions list shows which ones
run in a tab and wait for you. Ctrl+` moves between the terminal and your sessions. Quitting
hopsesh ends the programs in its tabs, so it asks first, names the agents still in the middle
of a turn and offers to quit once they are idle. The next time it starts, it offers to resume
the sessions its tabs ran, each in a tab again (after an update, it does so by itself). For
work that must outlive the app, use your terminal app.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/terminal-dark.png">
  <img src="docs/assets/terminal-light.png" alt="The hopsesh Terminal docked below the sessions list: a tab where Claude Code asks whether it trusts hopsesh's hand-off folder, with a note that hopsesh never answers for you, and a second tab running a resumed session" width="900">
</picture>

Settings → Terminal chooses where the terminal sits (bottom panel, right panel or separate
window), where sessions and steps open (**In this window** or **In my
terminal**; a session's Resume menu picks another place, remembered for that agent), your terminal app, the font, its size and how much scrollback each tab keeps
(in memory only). Programs in a tab can never read your clipboard, links open only after you
confirm the whole address, and nothing a tab shows is written to disk or a log. Sign-in and
shell tabs are recorded nowhere: hopsesh doesn't watch, match or keep what appears in them.

### Your terminal app

Sessions, teleports and hand-off steps you open outside the app go to your own terminal
app: on macOS a new tab in iTerm2's front window when iTerm2 is installed (else a Terminal
window), on Windows Windows Terminal. `hopsesh open <session>` does the same from the command line (`--here` runs it in
this terminal), and `hopsesh terminals` lists the apps and picks one (`--use terminal-app`).
In iTerm2 the tab gets a badge with the session's title, agent and machine (and
`user.hopsesh_*` variables for your own title or status bar); hopsesh leaves the tab's
title to the agent.

A session that's already running is shown, not opened twice: the app's **Show in iTerm2**
or **Show in Terminal** and `hopsesh open` bring its tab forward. hopsesh finds the tab
from the agent's own process and the terminal it runs on (for Codex, from hopsesh's record of
the launch), never from anything the tab shows. It never types into a tab or reads one, and
never changes iTerm2's settings: it doesn't turn on the Python API or install iTerm2's
Claude Code integration.

## Continue in another agent

```sh
hopsesh plan studio:"fix flaky tests" --in codex   # see what carries over, change nothing
hopsesh pull studio:"fix flaky tests" --in codex   # then do it
```

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/plan-dark.png">
  <img src="docs/assets/plan-light.png" alt="The plan for continuing a Claude Code session in Codex: carried over, changed and left out, the briefing Codex gets, and how the repository and code will be matched" width="900">
</picture>

hopsesh converts the conversation into the other agent's own session format, on another
machine or this one:

- **`--fidelity history`** (the default) brings the conversation as text. Tool activity is
  labelled as the previous agent's, long outputs are shortened, and the oldest steps are
  summarised when the history is long.
- **`--fidelity note`** brings only a briefing.
- **`--native`** (experimental) replays exact shell calls as the target agent's own, where it
  can.
- **`--via import`** lets Codex's own importer convert a Claude Code session; hopsesh adds its
  briefing and keeps it undoable.
- **Session trees:** child sub-sessions, subagents, teammates, and shared notes transfer with
  the root by default across Claude Code, Codex, OpenCode, and Antigravity (`ls --tree`
  inspects them without cluttering the flat list; `--root-only`, `--with-forks`, `--skip-live`,
  and `--children` select subsets, round trips delta-append matching children, and
  `unblock --tree` unblocks a whole tree). The plan checks each child's working directory:
  finished subagents whose folder is gone (a removed worktree) are left out with a warning
  naming each, and `--include-missing-cwd` brings them anyway, working in the root's folder.

Every plan shows a **loss report** (what was kept, what was shortened or summarised, which paths
were mapped; reasoning from the other vendor is never carried). It also shows the **briefing**
the other agent gets: where the session came from, what to verify first (git status, the
commit at transfer time), the open plan, and instruction files only the previous agent read.
`--note-file` adds your own handoff note, `--carry-rules` adds your instructions for every
project, and `--go` starts the session with "Continue." Nothing is sent to a model unless you
start it. Details: [docs/design.md §8](docs/design.md#8-continuing-in-another-agent).

## OpenCode (experimental)

hopsesh lists, moves and continues [OpenCode](https://opencode.ai) 2.x sessions too: between
your machines, into Claude Code or Codex and back, and into OpenCode account folders.
OpenCode keeps every session in one database and shares one background service between its
terminal UI and desktop app, so hopsesh works through OpenCode's own commands:

- **It never writes or copies OpenCode's database.** It reads a fixed list of tables, read
  only; a move is OpenCode's own export and import, and undo is OpenCode's delete.
- **hopsesh's own commands never start, stop or restart OpenCode's background service**
  (with it stopped they run with `--standalone`). Opening a session runs OpenCode itself,
  which starts the service if it is stopped, as opening OpenCode does; the command uses an
  `opencode` of the running service's version (yours, or the desktop app's), and hopsesh asks
  first when there is none, since that would restart it.
- **The copy left behind is protected by a plugin** (`hopsesh notices install`): prompts there
  go through, but every tool call fails with hopsesh's reason.
- **A return into OpenCode makes a new session**, because OpenCode can't add to a session it
  has. A move leaves out OpenCode's `/undo` snapshots, archived state and fork link.

It needs OpenCode 2.1.0 or newer (2.2.7 for the plugin). Experimental means it is tested
against stand-ins of OpenCode and, every night, against a real OpenCode without a model; it
becomes stable after two green weeks of those runs and a manual check on real machines.
Setup, accounts, the plugin and every limit: [docs/opencode.md](docs/opencode.md).

## Antigravity (experimental)

hopsesh lists, moves and continues [Google Antigravity](https://antigravity.google)
conversations too: those of `agy`, its command line (1.5 or newer), and, once you show them,
those of its desktop app (2.40 or newer). They go between your machines, into Claude Code,
Codex or OpenCode and back, and to Claude Code's or Codex's cloud; `agy` works as the agent's
name (`--in agy`). Antigravity keeps each conversation in a SQLite database of its own in
`~/.gemini`, so:

- **hopsesh never writes a conversation database Antigravity has.** It reads them read only;
  a move or a continuation makes a new database here, only for a conversation that isn't here
  and that no program has open. It never writes Antigravity's list cache and never touches
  its sign-in.
- **The copy left behind is protected by a hook** (`hopsesh notices install`, a `hopsesh` set
  in `~/.gemini/config/hooks.json`): prompts there go through, but every tool call is denied
  with hopsesh's reason.
- **Into Antigravity, tool calls arrive as text**, because Gemini models need a signature on
  each tool call that hopsesh can't make, and a return makes a new conversation.
- **The desktop app's conversations open only in the app**, which has no link that opens one.
  `hopsesh cd` is refused: resume with `agy -r <id> --add-dir <dir>` instead.

Experimental means it is tested against a stand-in `agy` in every pull request and, every
night, against the latest `agy` from Google; it becomes stable after two green weeks of those
runs and a manual check on real machines. Antigravity has no account folders yet, and its own
cloud isn't supported. Setup, protection and every limit:
[docs/antigravity.md](docs/antigravity.md).


## Round trips

Move a session to your laptop, or into Codex, work on it, and bring it back later:

- **Titles stay as they are.** hopsesh never renames a session to show where it went: the
  copy left behind and the new copy keep the session's title. hopsesh's own list, TUI and
  app show the movement instead (`◆ Moved out · moved to Codex on <machine>`, `● Moved
  copy`, `↩ Returned`).
- **The original waits for you.** By default the copy left behind refuses new prompts until
  you move the session back, so the two never drift apart and moving back is a clean
  return. Choose "Shows a warning" or "Is left alone" in Settings, or remove the block from
  one original with a warning (`hopsesh unblock`). Codex asks you to approve hopsesh's hook
  once (`/hooks`); hopsesh tells you when it is waiting. In OpenCode a plugin does it, and in
  Antigravity a hook: prompts go through, and every tool call fails until you move the session
  back.
- **One row per session.** Listings combine the copies of a session across machines and
  agents. `hopsesh pull <id-or-title>` without a machine name brings back the newest one,
  into the folder it came from.
- **Coming back to the original agent adds only the new work.** The original session's own
  turns, including Claude Code's signed reasoning, stay byte for byte. Into OpenCode and
  Antigravity, where hopsesh can't add to a session, a return makes a new session instead.
- **It never merges.** If both copies changed, the move stops until you choose `--keep-both`
  (a separate session) or `--replace` (the copy here is set aside; `hopsesh undo` brings it
  back).
- **The code follows.** hopsesh fetches the session's commit, straight from the other machine
  if it was never pushed, and fast-forwards a clean checkout. It never merges, rebases or
  stashes; otherwise it says exactly what's missing.
- **The history travels with the session.** A small `<session>.hopsesh.json` beside it (for
  OpenCode and Antigravity, which keep sessions in databases, in hopsesh's own folder) records
  its copies and hops, so the next move works from any machine.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/round-trip-dark.png">
  <img src="docs/assets/round-trip-light.png" alt="After continuing Find the codeword in Codex: the original is marked Moved out and blocked until it moves back, with Open moved copy and Remove block, while the list shows the newest copy is in Codex" width="900">
</picture>

### Cleaning up old copies

Once you continue a session in one place, `hopsesh cleanup <id-or-title>` finds its other
copies, on every machine you allowed and in every agent (with their subagents and forks, and
the leftovers of pulls that did not finish), and shows a plan. Only copies the one you
continue grows from are offered; a newer copy, the one you continue, and any copy open in its
agent or desktop app are never touched. The copies are archived, which `hopsesh undo
<journal>` reverses; `--delete` removes them for good. A copy whose transcript was deleted
(Claude Desktop leaves hopsesh's lineage files behind) is found from those files, and can be
named too. In the app: **⋯ → Clean up old copies…**.

```sh
hopsesh cleanup 7f3c2a1e --dry-run --json      # the plan, nothing changed
hopsesh cleanup 7f3c2a1e                       # archive after confirming (--yes: no question)
hopsesh cleanup 7f3c2a1e --delete              # delete for good instead
```

If a move reported a pending lineage acknowledgement, `hopsesh lineage retry <journal>`
writes it (`--json` for scripts).

Details: [docs/design.md §10](docs/design.md#10-round-trips-and-lineage) and
[§12](docs/design.md#12-code-follows-the-conversation).

## Send a session to another machine

`pull` needs only SSH on the other machine. When that machine runs hopsesh too, you can also
send a session from here:

```sh
hopsesh receive on               # on the machine that receives (off by default)
hopsesh push 7f3c2a1e laptop     # on the machine that has the session
```

The receiver plans with its own agents and settings against a read-only copy of that
session's files; it can't read or run anything else on the sender. Nothing changes until you
confirm, and `hopsesh undo` on the sender reverses both machines. The two machines agree on
the newest protocol both speak; one that is too old is offered an update. Details:
[docs/design.md §11](docs/design.md#11-peers-working-with-hopsesh-on-the-other-machine).

A session started in a folder that holds several repositories (`~/git/course` with
`course-core` and `course-sdk`, rather than a repository itself) continues in the same folder
on the other machine. Each repository in it is found there (in that folder first, then your
repos folder and the usual places) or cloned into it: `pull --clone`, `c` in the TUI,
or **Clone … for me** in the app. The plan lists each repository and what it leaves behind
(unpushed commits, uncommitted files), and paths in the conversation point at each one. Other
folders in it, such as worktrees, are not brought.

With hopsesh running in the login session there (`hopsesh hosts setup laptop`), a session can
also continue right where it is, in a terminal on that machine that you use here:

```sh
hopsesh terminals run studio --resume 7f3c2a1e   # continue it on studio, work in it here
hopsesh terminals run studio --dir ~/git/app     # a new session there
hopsesh doctor --all-machines                     # hopsesh, hooks and skill on every machine
```

### What each machine can do

`hopsesh hosts status` checks every machine: whether hopsesh is installed and its version
against the newest on your machines, whether it runs in your login session and receives
sessions, whether its command is on PATH, and the hook and skill in each agent folder, named by
who is signed in there (`Claude Code · you@example.com`). It prints the command that fixes each
check and exits 3 when a machine needs something. In the app, **Settings › Machines** is the
one place for all of it: select a machine to see the same checks, with **Up next** listing only
what is left, each with its fix (one **Set up** covers every agent folder's hooks and skill).
Beside every machine is hopsesh's mark: green and filled when it
receives sessions, gray and hollow when hopsesh is installed but doesn't receive, none without
hopsesh, and ↑ when a newer hopsesh is on another machine.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/machines-dark.png">
  <img src="docs/assets/machines-light.png" alt="Settings › Machines in the hopsesh app: This Mac and studio are all set and receive sessions; laptop is selected, marked gray and hollow with an up arrow, and its Up next lists updating hopsesh from 0.6.3 to 0.6.4, turning on receiving, and setting up the skill in one of its three agent folders; nas has no hopsesh and is reached over SSH only" width="900">
</picture>

## Another folder, same session

`hopsesh cd <session> <dir>` continues a session in another folder on its machine (another
worktree or clone of its repository) and keeps it the same session: same id, every message,
tool call and reasoning block as the agent wrote them. In the app it's **Change folder…** in a
session's ⋯ menu. Each agent does it its own way:

- **Claude Code:** what its own `/cd` does. The transcript and its side folder move to the new
  folder's project folder and get a `relocated` record. When the session is open, hopsesh
  tells you to type `/cd <dir>` in it and waits until Claude Code has moved it.
- **Codex:** Codex itself resumes the thread in the new folder (as `codex resume -C` does, with
  no turn) and records it. Codex's own `/cd` starts a new thread, so an open Codex session is
  quit first (`--stop-local`) or left alone.
- **OpenCode:** OpenCode moves the session itself, at the end of a step, which needs its
  background service running; hopsesh waits until it has. With the service stopped, hopsesh
  tells you to type `/cd <dir>` in the session.
- **Antigravity:** not done. hopsesh tells you to resume the conversation with
  `agy -r <id> --add-dir <dir>` instead.

A folder outside the session's repository needs `--other-repo`. `hopsesh undo` reverses it.

On another machine, `hopsesh cd studio:7f3c2a1e ~/git/app-2` has hopsesh there make the change
(set it up with `hopsesh hosts setup studio`; it must receive sessions), and `hopsesh undo`
here reverses it there. `hopsesh pull <session> --to <dir>` for a session that is already here,
in its own agent, changes its folder the same way instead of making a copy.

## Cloud sessions

hopsesh works with the agents' own clouds: Claude Code on the web and Codex cloud, and,
experimentally, the GitHub Copilot cloud agent, Jules, Devin and Amp. It hands a session on
this machine (or on another of yours) to a cloud, brings a cloud session home into Claude
Code or Codex, and hands one cloud's session on to another vendor's cloud through this
machine. An OpenCode session can be handed off too (OpenCode has no cloud of its own), and
the cloud's work comes back into OpenCode as a new session. An Antigravity conversation can
be handed off the same way; Antigravity's own cloud isn't supported. It doesn't replace the
vendors' own commands; it runs them (`claude --cloud`, `claude --teleport`, `codex cloud`, `gh agent-task`, `jules remote`, `devin`, `amp`), here,
signed in as you, and adds what they don't do: a session from another of your machines or
the other vendor's agent, a briefing and a loss report, the branches, lineage and undo. The
cloud sessions it starts are yours, on your plan, and hopsesh never reads a login or calls a
vendor's servers. Each cloud is off until you allow it.

```sh
hopsesh clouds                                        # the clouds, and what a read-only look found
hopsesh clouds allow claude-cloud                     # each is off until you allow it
hopsesh clouds test claude-cloud                      # read-only: the login and the commands hopsesh uses
hopsesh plan claude/<id> --to codex-cloud --env acme-api   # what goes and what stays; changes nothing
hopsesh handoff claude/<id> --to codex-cloud --env acme-api
hopsesh ls --cloud                                    # cloud sessions hopsesh knows of
hopsesh pull claude-cloud:session_01… --run           # bring one home (or paste its link); --in codex
hopsesh handoff claude-cloud:session_01… --to codex-cloud --env acme-api   # cloud to cloud
hopsesh clouds cleanup                                # branches whose work is merged, deleted when you say so
```

In the app: **Clouds** in the sidebar, **Move → Hand off to ‹cloud›…** on a session (on a
cloud session too), **Bring to this Mac…** on a cloud session, and a card per cloud under
**Machines** (Turn on, Test and **Sign in**, which runs the vendor's own login command in a
terminal tab that records nothing). In the terminal UI, `c`
hands off and `enter` brings a cloud session here.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/handoff-dark.png">
  <img src="docs/assets/handoff-light.png" alt="Handing a Claude Code session to Claude Code cloud: the plan shows what carries over, what changes and what stays, the briefing the cloud agent gets, the branch hopsesh pushes, and the files that stay on this Mac" width="900">
</picture>

### What goes up: a briefing and the code

No vendor's cloud takes a conversation, so a cloud session starts from a **briefing**: about
2,000 tokens on what was done, what is open and your latest requests, written by hopsesh
(never by a model), with likely secrets masked. Tool calls, tool output and hidden reasoning
stay here. The plan shows the briefing, and you can edit it.

The code goes on a branch the cloud clones. A branch that is clean and already on GitHub
goes as it is (so does a cloud's own branch that a session was brought home on). Otherwise
hopsesh pushes a `hopsesh/handoff/<date>-<id>` branch with a snapshot of the unpushed commits
and changed files, without touching your checkout, index or branch. Codex cloud can take a
few changes on an already pushed branch as a starting diff instead (`--starting-diff`), and
Claude Code can take a repository that isn't on GitHub as its own upload (`--bundle`; the
cloud then can't push its work back). Jules, Devin and Amp can't be told which branch to
start from, so their briefing asks the cloud agent to check it out first.

### What comes back

| Cloud | Status | Through | The conversation comes back | The code comes back |
|---|---|---|---|---|
| Claude Code cloud | Supported | `claude --teleport`, in a terminal | Whole, as Claude Code's own copy | Its `claude/…` branch, kept here as `hopsesh/from/claude-cloud/…` |
| Codex cloud (legacy tasks) | Supported with Codex before 0.175 | `codex cloud status`, `codex cloud diff` | The task's title and what came of it, written as a session | Its diff, committed on `hopsesh/from/codex-cloud/<id>` |
| Codex cloud (threads) | Hand-off only, Codex 0.175 and newer | Nothing: Codex 0.175 removed `codex cloud` and `codex apply` | Stays in Codex cloud | Stays in Codex cloud (have it push a branch, then pull that) |
| GitHub Copilot cloud agent | Experimental | `gh agent-task view --log` | Its session log, as text | Its pull request's branch |
| Amp | Experimental | `amp threads markdown` | Its thread, as text | Stays in the orb |
| Jules | Experimental | `jules remote pull` | Stays in Jules | Its patch, committed on `hopsesh/from/jules/<id>` |
| Devin | Experimental | `devin list` | Stays in Devin | Its pull request's branch |

**Experimental** means unverified: hopsesh drives these four through their vendors' command
lines, whose output is mostly undocumented, and has been tested against stand-ins of them
only, not against the real services. Expect rough edges, and please report what you find.

The code always comes into a new worktree beside your checkout, which stays as it is. Text
is written as a new session of the agent it was handed off from (else Claude Code; `--in
codex` picks Codex), or, with `--append`, added to the session it was handed off from when
that is as you left it. Codex 0.175 removed `codex cloud` and `codex apply`. With Codex 0.175
or newer, hopsesh starts a Codex cloud thread with `codex exec --cloud --env <environment>`
(the briefing names the branch to check out, since that command can't pick one, and it takes
no starting diff or extra attempts), but it can't list the thread or bring it back: open it
with `codex agents --cloud`, `codex resume --cloud <thread id>`, the Codex app or chatgpt.com,
have it push its work to a branch, and pull that branch. With Codex before 0.175, only older
Codex cloud environments work: that codex can't use environments made in today's Codex cloud
(chatgpt.com). Codex cloud runs every task
in an **environment** you made on the web: name it with `--env`; the plan suggests the ones
your recent tasks used, and hopsesh remembers your pick for the repository (`hopsesh clouds
env codex-cloud`).

### Claude Code's steps in your terminal

Claude Code starts a cloud session, and copies one home, only in a terminal you can answer,
so both steps run in one you see: a tab of the app's hopsesh Terminal window (or your own
terminal app, if you chose it in Settings → Terminal), or the terminal UI's own terminal,
which it hands over and comes back to. Starting one runs `claude --cloud "<briefing>"` in hopsesh's
hand-off folder for the repository. The first time, Claude Code asks whether you trust that
folder: you answer it, once per repository, and hopsesh never answers it or changes Claude
Code's settings to skip it. hopsesh only reads the session's link Claude Code prints, and asks
you to paste it if it sees none. Bringing one home runs `claude --teleport <id>` in a new
worktree. **Claude Code saves its copy only after you send a message in it**: send one (even
"ok") and hopsesh picks the copy up; keep working in it if you like. It checks the copy against the
briefing hopsesh sent, when hopsesh started that cloud session; otherwise it says how many
messages came, since Claude Code gives no count to check them against.

### Cloud to cloud

A cloud session can go on to another vendor's cloud. No cloud hands one to another, so
hopsesh brings it here first (the copy stays here, whole for Claude Code), then hands that
copy off: `hopsesh handoff claude-cloud:<id> --to codex-cloud` starts the Codex cloud task
from the `claude/…` branch as it is, and `hopsesh handoff codex-cloud:<id> --to claude-cloud`
commits the task's diff here and pushes it on a handoff branch for Claude Code. The plan
shows both legs and what the trip loses; the copy's lineage records both; one undo takes
both back.

### Undo and branch clean-up

`hopsesh undo` takes back what a hand-off did here: the handoff branch (only while the cloud
hasn't pushed to it, and not when you chose to keep it) and its record of the hand-off. The
cloud session itself stays in the vendor's list, for you to archive there: no vendor's
command line can archive one. Undoing a bring-back removes the worktree, the copy and the
branches it made. Once a hand-off's work is merged into the default branch,
`hopsesh clouds cleanup` (or **Activity → Look for merged branches** in the app) offers to
delete the handoff branch and the cloud's own `claude/…` or `copilot/…` branch: it asks the
remote, read-only, and deletes only what you confirm, each only while it is where hopsesh
saw it. Undo pushes them back. `delete_branch = "never"` or `"on-undo"` under
`[clouds.<name>]` keeps them.

### Privacy

- A cloud gets the briefing and the branch, nothing else. Credential-like files (`.env*`,
  `*.tfvars`, `id_rsa*` and other SSH keys, `*.pem`, `*.key`, `*.p12`, `.npmrc`), Git LFS
  files and files over 50 MB never go, whatever you pick. Untracked files go only when you
  name them (`--untracked docs/plan.md`).
- The conversation itself goes on the branch only if you ask (`--history-file`, which
  commits `.hopsesh/handoff.md`): anyone who can see the branch can read it.
- Secret masking is best effort, not a guarantee; the plan shows what it masked.
- What a cloud session holds is kept under that vendor's terms. Much of these commands'
  output is undocumented: hopsesh reads it defensively. It is tested against stand-ins of
  every tool; parts of Claude Code cloud and Codex cloud were also checked against the real
  tools by hand, the experimental clouds not yet.

## Use it from your agent

```sh
hopsesh skill install              # your agent asks before each hopsesh command
hopsesh skill install --add-rules  # read-only hopsesh commands run without asking
```

Or add the skill from inside your agent, as a plugin (it still needs the `hopsesh` command
above; `hopsesh skill install` makes the plugin unnecessary):

```sh
/plugin marketplace add roeehrl/hopsesh      # Claude Code, then /plugin install hopsesh@hopsesh
codex plugin marketplace add roeehrl/hopsesh # Codex
npx skills add roeehrl/hopsesh               # any agent that reads Agent Skills
```

The skill goes into every installed agent as identical files (Claude Code and Codex; OpenCode
and Antigravity read the copy in `~/.agents/skills`, which they share with Codex). Then ask
things like "bring my laptop session here", "continue this in OpenCode" or "which sessions
are running on the studio?". The agent plans first and **moves only after you say yes**.
`--add-rules` (in OpenCode, through hopsesh's plugin; in Antigravity, through hopsesh's hook)
lets the read-only commands (`ls`, `show`, `plan`, `agents`, `clouds`, `doctor`, …)
run without asking, while `pull`, `push`, `handoff`, `followup` and `undo` **always ask**, even
in auto mode. "Hand this off to Claude Code cloud" (or to Codex cloud, Copilot, Jules, Devin
or Amp) works the same way: the agent shows the plan and what stays behind, asks you for the
environment Codex cloud needs, then hands it off after your yes (to Claude Code cloud, it
gives you the command to run in your own terminal, where Claude Code starts the session). The skill
never starts another agent and never handles passwords: for a machine that logs in with a
password, the agent asks you to run `hopsesh hosts setup-key` yourself. `hopsesh skill remove`
takes it out again. Details: [docs/design.md §13](docs/design.md#13-the-hopsesh-skill-for-every-agent)
and [§14](docs/design.md#14-the-command-line-tool-from-the-app).

### MCP server

`hopsesh mcp` serves the same commands to an agent as MCP tools, on standard input and
output: one tool per command (`hopsesh_ls`, `hopsesh_plan`, `hopsesh_pull`, …), with the
command's flags as parameters and its JSON as the answer. Everything the command line
does, the tools do.

```sh
hopsesh mcp install    # add it to every installed agent (and account folder), or update it
hopsesh mcp status     # where it is installed
hopsesh mcp remove     # take it out again
```

`install` writes one entry named `hopsesh` into the MCP settings of Claude Code, Codex and
Grok Build and leaves the rest of the file byte for byte (a backup is kept beside it). For
OpenCode and Antigravity, whose settings file may hold keys hopsesh never reads, it runs
the agent's own `mcp add` command. Start a new session in the agent afterwards. With the
skill installed too, your agent uses the MCP tools when it has them, offers to install them
when it does not, and falls back to the command line otherwise.

**It shows its work in the app.** When the hopsesh app is open, your agent brings its window
to what it just did (the session it moved, the change in Activity, a settings page) while
it works through the tools, and points at it: an outline, an arrow, a short note, as on a
whiteboard. The marks take no clicks, are never saved, and go with Esc. It never clicks for you, never brings the app to the front and
never moves a window you are typing in; a bar in the window says which agent is connected,
and "What it did" lists everything it asked of the window. Activity shows what its tools
are doing now and what they just finished, and when the app is in the background a
notification tells you a result is ready. You choose how much is shown (nothing, results,
checkpoints, every step) in Settings › General or in the bar. With the app closed it gives you
a `hopsesh://show/…` link instead, which opens the app there.

Reading runs at once. Anything that changes something **asks you first**: through the
agent's own question where it can show one, otherwise the agent shows you the plan and
calls again after your yes. A command that needs you at a terminal (a password, a sign-in)
opens in a tab of the hopsesh app's Terminal when the app is running, otherwise in a window
of your terminal app, so a password never passes through the agent. It needs neither the
app nor `hopsesh serve`. Details:
[docs/design.md §9](docs/design.md#9-interfaces).

## On your phone

[MyCNC](https://codonic.dev/apps/mycnc/) is hopsesh's companion: approvals, terminals and the
desktop of your Macs from iPhone, iPad or Mac. It needs MyCNC Host on the Mac (macOS 14 or
later) and, like hopsesh, connects over your own network (LAN, Tailscale or ZeroTier), with
no relay and no account. On a Mac with MyCNC Host, a running session's details offer **Follow on your
phone**, and Settings › Machines says whether MyCNC Host runs there. hopsesh only links to
MyCNC; it never installs it.

Other programs on the same machine can use hopsesh's [client API](docs/client-api.md). They
can list every session and machine and watch for changes, then plan, apply and undo moves.
A `hopsesh://session/<machine id>/<agent>/<session>` link opens a session in the hopsesh
app.

## How it works

1. **Discovery** reads `tailscale status --json` and your `~/.ssh/config`. It connects to
   nothing until you allow a machine.
2. **Listing** connects with your system `ssh` (strict host-key checking, ControlMaster) and
   shows saved session metadata immediately, then discovers each source in the background.
   Unchanged Claude/Codex transcripts reuse parsed summaries; newly found rows appear before
   enrichment finishes. One batched `git` probe per machine adds branch, worktree and
   unpushed/uncommitted counts. Failed scans retain saved rows with unknown live status.
   `hopsesh ls --cached` reads saved results without SSH or agent commands. See
   [session discovery](docs/session-discovery.md) for refresh and cache behavior.
3. **Moving** builds a plan, then copies the session's files into a staging folder (for
   OpenCode, OpenCode's own export of it; for Antigravity, the conversation's rows, read in one
   transaction). It rewrites paths in one pass, so ids, signatures and encrypted content are
   never touched. It checks the result, installs it where the agent looks for it (OpenCode
   imports it; for Antigravity, hopsesh makes a new database), and keeps an undo journal.
4. **Continuing in another agent** reads the session into a neutral form (a chain of
   content-hashed steps), then writes it in the other agent's format with the loss report
   and briefing.

Each agent is a module behind a small SDK, so adding one doesn't touch the core. The details,
including the file-format traps hopsesh handles, are in [docs/design.md](docs/design.md).

### How it treats your data

- **Your machines only.** Sessions travel over your own SSH. There's no hopsesh server, no
  relay and no telemetry. A session goes to a vendor's cloud only when you hand it off. The app can check GitHub once a day for new versions, only
  if you say yes.
- **Read-only until you say go.** Each machine needs your permission, and every move is shown
  as a plan first.
- **Never moves credentials.** Logins, keys, live sockets and account data stay where they
  are; each machine stays signed in on its own. A machine's SSH password is kept in
  the macOS Keychain or Windows Credential Manager, or asked for each time, and never written
  to hopsesh's files or a command line.
- **Transcripts can hold secrets.** hopsesh scans for likely secrets while moving and can
  redact the copy (`--redact`). Every remote action goes to a local audit log.
- **Only your agents talk to their models.** hopsesh never calls the Anthropic or OpenAI API,
  or any other model's.
- **Clouds only through your agents.** A vendor's cloud is reached only through that agent's
  own command, signed in as you, and only once you allow it; hopsesh never reads its login
  or calls its servers. A hand-off sends a briefing (secrets masked, best effort) and a
  branch; credential-like files never go, and the snapshot commit names nothing but an
  opaque id.

## Why not…?

- **Codex's own import of Claude Code sessions?** It converts on one machine. hopsesh uses it
  when you ask (`--via import`) and adds machines, the repository, a loss report, a briefing
  and a way home that keeps the original session intact.
- **Claude Code's session list on every device?** A session you open from another device
  still runs on the machine it started on, with that machine's files. hopsesh moves it: it
  continues where you are, in your copy of the repository, and can come back.
- **The Codex app's hand-off to an SSH host?** It moves a Codex chat and its Git state to a
  connected host with a saved project. hopsesh does that for Claude Code, Codex, OpenCode and
  Antigravity alike, between any of your machines, into another agent, and to and from the
  clouds.
- **Remote Control?** Remote Control lets you drive a session that keeps running where it
  is. hopsesh moves the session, so it continues on the machine you're at, with that
  machine's files and tools. It can turn Remote Control on for the moved session.
- **Copying the `.jsonl` and running `claude --resume`?** It works only if every path is the
  same on both machines, the project folder name matches Claude Code's naming rules, and
  there's no second copy of the session. hopsesh handles those cases, plus the repository,
  worktree, side files and undo.
- **Syncing all of `~/.claude` between machines?** Sync tools copy everything, all the time.
  hopsesh moves the one session you pick, when you pick it, and fixes it up for the new
  machine.

Related projects, with different trade-offs:
- [parcels](https://github.com/0xSero/parcels) ships a repository together with a live agent
  session over Tailscale.
- [go-claude-teleport](https://github.com/mithro/go-claude-teleport) moves a session, its git
  worktree and its tmux window over SSH.
- [claude-nomad](https://github.com/funkadelic/claude-nomad) syncs your setup and history
  with path remapping.
- [chronicle](https://github.com/geekmuse/chronicle) syncs history through git.
- [sessport](https://www.npmjs.com/package/sessport) converts sessions between agents on one
  machine.

## FAQ

<details>
<summary><b>Does anything leave my machines?</b></summary>

Only what you hand off to a cloud. Sessions go directly between your machines over SSH.
hopsesh has no server and no telemetry, and it never calls the Anthropic or OpenAI API, or any
other model's. A hand-off sends a briefing and a branch to the cloud you chose, through that
vendor's own command, signed in as you (see [Cloud sessions](#cloud-sessions)).
</details>

<details>
<summary><b>Do I need Tailscale?</b></summary>

No. Any machine you can `ssh` to works, including aliases, ProxyJump and ProxyCommand from
your `~/.ssh/config`. Tailscale just makes machines easy to find. When an alias's LAN name
doesn't resolve, hopsesh falls back to the machine's Tailscale name.
</details>

<details>
<summary><b>One of my machines logs in with a password, not an SSH key</b></summary>

Add it with `hopsesh hosts add <name> <destination> --password`, or switch an
existing one with `hopsesh hosts auth <machine> password`. In the app, use the "Login" button
on the Machines screen, or tick "This machine logs in with a password" when adding it.

hopsesh asks for the password when it connects:
- **On macOS and Windows** it remembers it in the Keychain or Windows Credential Manager by
  default (`--keychain=false` to be asked each time).
- **Otherwise** it asks with a hidden prompt in the terminal, or a dialog in the app.
- **In scripts**, `--password-stdin` reads it from standard input.

It's never written to hopsesh's files or put on a command line.

Better still, `hopsesh hosts setup-key <machine>` (in the app: "Set up key login") logs in once
with the password and adds your SSH key there. It then checks that key login works, switches
the machine to keys and forgets the password. This works for macOS and Linux machines.
`hopsesh hosts` shows each machine's login method. Details:
[docs/design.md §16](docs/design.md#16-password-login).
</details>

<details>
<summary><b>Does the other machine need hopsesh installed?</b></summary>

No. `pull` only needs an SSH server there. hopsesh on the other machine is needed only to
`push` from here to there (it must also run `hopsesh receive on`).
</details>

<details>
<summary><b>What gets lost when a session continues in another agent?</b></summary>

The plan tells you before anything is written. Usually the conversation arrives as text, tool
calls appear as the previous agent's activity, long outputs are shortened, and reasoning
from the other vendor is left out. When you bring the session back, only the new work is
added to the original, so nothing in the original is lost. Into OpenCode and Antigravity,
where hopsesh can't add to a session, the return is a new session, and the original stays as
it was. Into Antigravity, tool calls always arrive as text.
</details>

<details>
<summary><b>What if the session is still running on the other machine?</b></summary>

hopsesh copies it as it is and hands it off: later messages in the copy left behind stay
there, and the original is blocked until you move back. hopsesh refuses to
replace a session that's open on this machine, unless `--stop-local` quits it first. For
Codex that works only between turns, because Codex has no graceful way to stop mid-turn: if
it's working, hopsesh asks you to let it finish. An OpenCode session is not moved while a
turn runs (`--stop-local` interrupts it through OpenCode), nor while a turn cut off when
OpenCode's background service stopped waits to resume. hopsesh can't stop `agy`, so an
Antigravity conversation open here is not replaced until you quit it (or close the app);
`--restart-app` quits the Antigravity desktop app (and an `agy remote-control serve` that
holds the conversation), transfers, and opens the app again, also when the transfer fails.
`--stop-local` also quits open sub-sessions here that hopsesh can stop. A sub-session the
desktop app only has loaded, idle, doesn't stop a tree transfer: it moves as it is now.
Listings show running sessions as "live working" or "live idle".
</details>

<details>
<summary><b>I moved a session and kept using the old copy too. What happens?</b></summary>

Moving it again stops and explains: both copies changed, and hopsesh never merges them. Choose
`--keep-both` to bring the incoming copy in as a separate session, or `--replace` to set the
copy here aside (`hopsesh undo` restores it).
</details>

<details>
<summary><b>Different usernames, home folders or operating systems?</b></summary>

That's the point. Paths are rewritten for the new machine, including JSON-escaped Windows
paths, and separators are converted between Windows and macOS/Linux. Paths it can't map are
left as they are and listed in the plan.
</details>

<details>
<summary><b>Different accounts on the two machines?</b></summary>

hopsesh asks each agent which account it's signed in to: `claude auth status` for Claude Code,
and Codex itself for Codex (its `auth.json` is never read). If the accounts differ, it leaves
out what only the original account can use: Claude Code's signed thinking blocks, and Codex's
encrypted reasoning and compaction records. These are removed whole, never edited, and the
conversation itself stays.

OpenCode signs in per provider, not per person: hopsesh shows which providers each OpenCode
folder is signed in to (`opencode auth list`, never a key), and a session taken into another
OpenCode folder continues there as a new session. Antigravity has no account folders yet,
and hopsesh doesn't show who is signed in to it.
</details>

<details>
<summary><b>Why does macOS ask about "devices on your local network"?</b></summary>

macOS 15 and later ask before an app may reach machines on your LAN. The hopsesh app asks
when it first connects to such a machine, explains why, and if you chose Don't Allow, links to
System Settings → Privacy & Security → Local Network. Tailscale connections aren't affected,
and the command-line tool run from Terminal never needs this permission.
</details>

<details>
<summary><b>Why does macOS ask whether hopsesh may control iTerm2 or Terminal?</b></summary>

Opening a tab in another app, or bringing one forward, takes macOS's Automation permission,
asked once per app. hopsesh uses it only to open tabs that run its own launch command and to
select a session's tab. If you choose Don't Allow for iTerm2, hopsesh opens Terminal
instead; if Terminal is refused too, it gives you the command to copy. You can change it
later in System Settings → Privacy & Security → Automation.
</details>

<details>
<summary><b>Does hopsesh use iTerm2's Python API?</b></summary>

Only if you have turned it on yourself (iTerm2 → Settings → General → Magic → Enable Python
API); hopsesh never turns it on and never changes iTerm2's or Claude Code's settings. With it
on, a hand-off step opens in a split beside the session you are in, the app learns at once
when you close a step's tab, and "Show" finds a running session's tab directly. It asks iTerm2 for an API cookie once per
connection (macOS asks you once whether hopsesh may control iTerm2) and keeps it in memory
only. hopsesh's client cannot type into a session, inject output or read what is on screen:
those requests are not in it. With the API off, hopsesh uses AppleScript as before.
</details>

<details>
<summary><b>How do I undo a move?</b></summary>

`hopsesh undo` reverses the newest move or continuation, and `hopsesh undo <id>` a specific
one. It removes new files, restores replaced ones, cuts off appended records and brings back
set-aside copies, on other machines too. `hopsesh undo --list` shows what can be undone.
</details>

## Contributing

Contributions are welcome. Issues labelled
[good first issue](https://github.com/roeehrl/hopsesh/contribute) are a good place to start.
You don't need two machines: `demo/record.sh shell` starts two made-up machines in Docker and
drops you on one with hopsesh ready (see [demo/README.md](demo/README.md)).

See [CONTRIBUTING.md](CONTRIBUTING.md) for the 60-second dev setup, and use
[Discussions](https://github.com/roeehrl/hopsesh/discussions) for questions and ideas.
Report security issues privately as described in [SECURITY.md](SECURITY.md).

### Add your agent

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/agents-dark.png">
  <img src="docs/assets/agents-light.png" alt="Settings, Agents: Claude Code and Codex with the capabilities each module provides" width="720">
</picture>

Every agent is a module behind a small SDK (`sdk/agent`): implement listing, bundling,
planning and resuming, add the capabilities your agent supports, and run the conformance
kit. Claude Code and Codex keep sessions in files, OpenCode in a database it owns, and
Antigravity in one database per conversation: the four are the templates. See
[Add an agent module](CONTRIBUTING.md#add-an-agent-module).

## License

[Apache License 2.0](LICENSE). "Claude" and "Claude Code" are trademarks of Anthropic, PBC;
"Codex" and "OpenAI" are trademarks of OpenAI; "OpenCode" names Anomaly's open-source coding
agent; "Google", "Antigravity" and "Gemini" are trademarks of Google LLC. hopsesh is not
affiliated with, endorsed by or sponsored by Anthropic, OpenAI, Anomaly or Google.
