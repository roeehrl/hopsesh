# Antigravity (experimental)

hopsesh lists, moves and continues [Google Antigravity](https://antigravity.google)
conversations as it does Claude Code, Codex and OpenCode sessions: between your machines,
into Claude Code, Codex or OpenCode and back, and to Claude Code's and Codex's clouds. It
covers Antigravity's command line, `agy`, and lists the desktop app's conversations too.
Antigravity support is **experimental**: it is tested against a stand-in `agy` in every pull
request and against the latest real `agy` every night, and it becomes stable after two weeks
of green nightly runs and a manual check on real machines. Please report what you find.

hopsesh is not affiliated with Google, the makers of Antigravity.

## What you need

- **`agy` 1.5 or newer**, or **the Antigravity desktop app 2.40 or newer**. hopsesh is tested
  with `agy` 1.5. When neither is new enough, hopsesh reports an unsupported version.
- Newer versions are not refused by their number. hopsesh checks each conversation's format
  instead (its database version, its step format and the fields hopsesh reads): a
  conversation in a format it does not know is listed with an "unsupported format" note and
  is only read, never renamed, moved or written.
- The protection hook (below) needs `agy` 1.5.27 or newer.
- On another machine, only an SSH server, as for the other agents, and `sqlite3` or `python3`
  there (a Mac has both): hopsesh reads Antigravity's databases with them. A Windows machine
  needs hopsesh instead, newer than 0.12.0, which reads them there. Without these hopsesh
  cannot read Antigravity's conversations on that machine, and says so.

Antigravity keeps its conversations in `~/.gemini`: `agy`'s in `antigravity-cli/`, the desktop
app's in `antigravity/` (and the Antigravity IDE's in `antigravity-ide/`, when there is one),
one SQLite database per conversation. hopsesh counts Antigravity as installed once one of
these folders is there (`~/.gemini` alone is Gemini CLI's too). It finds `agy` on your PATH and
in `~/.local/bin`, and the desktop app in `/Applications` or `~/Applications` (on a Mac only).
If you run `agy` with its own `--gemini_dir`, set `HOPSESH_ANTIGRAVITY_GEMINI_DIR` to the same
folder; hopsesh then passes it to `agy` when it resumes a conversation. `hopsesh agents` shows
what it found, and Settings › Agents names the desktop app and its version.

`agy` is accepted wherever you type an agent's name: `--in agy`, `ls --agent agy`,
`notices --agent agy`. A session reference uses the id: `antigravity/<conversation id>`.

To set it up on a machine:

```sh
hopsesh agents                          # Antigravity, its agy version and the desktop app
hopsesh notices install --agent agy     # protect the copy a move leaves here (below)
hopsesh skill install --add-rules       # the hopsesh skill, and approval rules through the hook
```

## What "experimental" means

- In every pull request, hopsesh's tests run against a stand-in `agy` that plays `agy` 1.5.30
  on made-up conversations: listing, preview, rename, live state, moves, undo, forks,
  continuing both ways and protection.
- Every night, CI installs the latest `agy` from Google's release server, checks that hopsesh
  reads its version, compares the stand-in's answers with it, and checks hopsesh's own partial
  schema of Antigravity's format against the one built into that `agy`. With a Gemini API key
  configured, it also resumes a moved conversation and one hopsesh wrote, with a short model
  turn each. A weekly check watches Antigravity's releases and documentation for changes.
- By hand, on `agy` 1.5.30 in a sandbox: a moved conversation resumes in its new folder and
  the model sees that folder, a fork opens and works, a conversation hopsesh wrote resumes and
  the model answers from its history, and the hook denies tool calls.

It becomes stable after two weeks of green nightly runs and a manual check on real machines
(list, preview and rename; a move and back; continuing in and out; protection; an app
conversation; undo).

## Listing, moving and continuing

```sh
hopsesh ls --agent agy                                # Antigravity's conversations here and on your machines
hopsesh plan studio:antigravity/8d0c41f2 --json       # what moving one here would do
hopsesh pull studio:antigravity/8d0c41f2              # move it here, in Antigravity
hopsesh pull studio:claude/7f3c2a1e --in agy          # continue a Claude Code session in Antigravity
hopsesh pull antigravity/8d0c41f2 --in codex          # continue an Antigravity conversation in Codex
```

- **Listing.** A conversation's subagent conversations are counted with it, not listed apart.
  A conversation's size is its number of messages (prompts and replies), not bytes. Its
  title is the one you gave it, else Antigravity's, else its first prompt.
- **The desktop app's conversations** are left out unless you show them (Settings › Agents ›
  Show Antigravity app conversations). Then they are listed with an `app` chip and can be
  previewed, moved and continued in another agent, but **not opened by hopsesh**: the app
  has no link that opens a given conversation, so hopsesh says to open it in the app. `agy`
  and the app keep separate stores and neither shows the other's conversations, so a moved
  app conversation goes into the app's store on the new machine. hopsesh reads them in the
  same format as `agy`'s; this has been checked with made-up conversations only.
- **Live state.** A conversation is open while a program holds its presence lock
  (`presence/<id>.lock`). hopsesh asks which processes have that file open (`lsof`, or
  `/proc/locks` on Linux) and never takes the lock itself. Where it cannot tell, the
  conversation's state is unknown, and hopsesh does not write it. Antigravity's own cache
  says whether an open conversation is working or idle.
- **Open in the desktop app.** The app keeps every conversation you have looked at open
  (its language server holds the presence lock), so "open" there often means only loaded. A
  transfer reads a conversation in one read transaction and never writes the copy it takes
  from: whatever the app writes to it later (its next save, a new turn) stays with the copy
  left behind, which hopsesh's hook guards. So a sub-session or fork the app has loaded and
  idle moves as it is now, with a warning. One that is working, whose state can't be told, or
  that `agy` (a terminal, or `agy remote-control serve`) also has open still stops the
  transfer. Writing *to* a conversation the app has open is never done: a copy here that the
  app has open is not replaced.
- **`--restart-app`** (on a Mac): when the app, or `agy remote-control serve`, has the
  conversation or one of its sub-sessions open, hopsesh quits the app as you would
  (`quit app "Antigravity"`), stops a `remote-control serve` that holds it, waits up to 30
  seconds for them to go (else stops with nothing transferred), reads again what is open,
  transfers, and opens the app again (`open -a Antigravity`), also when the transfer fails.
  The Remote Control server is not started again by hopsesh (launchd does, when it is set to).
  A conversation an `agy` in a terminal has open is not freed this way: quit it, or pass
  `--stop-local` for one in a hopsesh tab.
- **Rename** writes the title into the conversation's annotation, where Antigravity keeps a
  title you gave it, and only while no program has the conversation open. hopsesh shows the
  new title at once; `agy` shows it only for a conversation it has not listed yet (such as one
  just moved here), because its own list cache keeps the title it had.
- **Moves** copy the conversation with its subagents' conversations, its `brain/` folder (full
  tool outputs, transcripts, plans) and its annotation. hopsesh reads every row in one read
  transaction, rewrites the paths for the new machine (inside the protobuf steps, the tool
  arguments and the `brain/` files) and makes the conversation's database here. It never
  writes a database Antigravity already has: a conversation id that is already here with
  other content, or one a program has open, stops the move. Likely secrets are counted, and
  `--redact` masks them, as for the other agents; a secret in bytes hopsesh cannot mask (a
  binary file in `brain/`, say) stops a `--redact` move instead of being left.
- **Both copies changed:** the move stops until you choose `--keep-both`, which brings the
  incoming copy in as a separate conversation under new ids, as for the other agents.
- **Undo** deletes the conversation hopsesh made. It refuses while `agy` or the app has it
  open: close it first. It also refuses when you have used the conversation since, unless you
  force it.
- **Continuing** in another agent reads the conversation into hopsesh's neutral form and
  writes it in the other agent's format, with the plan's loss report and briefing, as for
  the other agents. An Antigravity conversation can also be handed off to Claude Code's or
  Codex's cloud.
- **Into Antigravity**, hopsesh writes a new `agy` conversation. Gemini models need a
  signature on every tool call in the history, which hopsesh cannot make, so earlier tool
  calls and their results come as text in the replies (the same loss Codex has for another
  agent's tool calls), and `--native` has no effect. The conversation is titled from the
  session, and `agy -r` resumes it.

### Resuming

hopsesh resumes a conversation with `agy -r <id>` in its folder (`hopsesh open`, the app's
Resume and hopsesh's own terminal tabs). `agy -r` takes no first message, so `--go` sends
none. hopsesh runs `agy` only for that and for `agy --version`: it never runs `agy` to read,
because every `agy` start writes to `~/.gemini`.

hopsesh cannot stop a running `agy`, and never signals the desktop app or its language
server. When the copy here is open, a move asks you to quit it first.

`agy remote-control` runs a background daemon whose conversation index scans
`conversations/*.db` only on startup, so sessions hopsesh transfers while it is running
will not appear in Remote Control until that daemon restarts. hopsesh checks
`agy remote-control status` after writing or moving a conversation and prints a warning
with the restart command rather than restarting the daemon and disconnecting active
Remote Control sessions.

### Another folder, same conversation

`hopsesh cd` is refused for Antigravity: a conversation's folder is in many of its records and
in `agy`'s list cache. hopsesh tells you how to carry on there with `agy` itself:

```sh
agy -r <id> --add-dir <dir>
```

`hopsesh pull <ref> --to <dir>` for a conversation already on this machine is refused the same
way.

## Session trees

When an Antigravity conversation invokes subagents (including `InvokeSubagent` steps in `agy`
1.5.31+), hopsesh keeps them grouped under their root session rather than cluttering the top
level:

- **Discovery and listing:** root sessions show their sub-session count (`ls --tree` shows
  child sub-sessions, `side-session` / workspace links, and shared `brain/` notes; add
  `--with-forks` for native or desktop user forks).
- **Moves and cross-agent transfers:** child sub-sessions and shared notes (artifacts and
  scratch files in `brain/`) transfer with the root by default into Claude Code, Codex, or
  OpenCode, and round trips delta-append new child turns where supported or create linked
  children. Pass `--root-only` to transfer only the root, `--skip-live` to skip open
  children, or `--children` to choose a subset. Finished subagents whose working directory
  no longer exists (a worktree removed after they finished) are skipped with a warning in the
  plan; `--include-missing-cwd` brings them too, working in the root session's folder. A
  sub-session or fork that the desktop app only has loaded, idle, does not stop the transfer:
  it moves as it is now (see below).

## Protecting the copy left behind

For Claude Code and Codex, hopsesh's hooks refuse a prompt in the copy a move left behind.
In Antigravity, hopsesh's hook lets the prompt through and refuses every tool call instead:

```sh
hopsesh notices install --agent agy   # or Settings › Machines › Set up
hopsesh notices status
hopsesh notices remove --agent agy
```

- The hook is one set named `hopsesh` in `~/.gemini/config/hooks.json`, the file `agy` and the
  desktop app share. hopsesh adds, updates and removes only that set and leaves your other
  sets as they are; it removes the set only while it is exactly hopsesh's. If you set its
  `"enabled"` to `false`, hopsesh keeps that and reports the hook as off.
- Install it on every machine you move Antigravity conversations from, since it guards the
  copy left there. Without it, a move's plan says the original can't be protected
  (`cannotProtect` in `--json`).
- In a conversation whose copy hopsesh moved or continued elsewhere, your prompt goes
  through, but a hopsesh system message tells the model where the conversation went, and
  **every tool call is denied** with hopsesh's reason. A subagent's tool calls are judged by
  the conversation that started it. So the old copy cannot edit files or run commands; it
  can still answer in text.
- Antigravity runs hooks without asking you to approve them, so Settings reads "Installed ·
  Antigravity runs it without asking". When the hook does not answer within 5 seconds,
  Antigravity lets the call through.
- The desktop app reads the same `hooks.json`, by Antigravity's documentation; this has not
  been checked with the app yet.
- The hook is not offered on Windows yet, nor where only the desktop app is installed (there
  is no `agy` to tell its version).
- `hopsesh unblock <session>` lifts the block from one original, as for the other agents.

`hopsesh skill install --add-rules` also writes approval rules for the hook to apply
(`~/.gemini/hopsesh/antigravity/rules.json`): a `run_command` that is exactly one of hopsesh's
read-only commands runs without asking (`allow`), and one that contains a move or another
command that always asks gets `force_ask`, Antigravity's "always ask the user" (under
`agy -p`, where nobody can be asked, the command is refused). Without the hook, the rules do
nothing. `hopsesh skill install` puts the hopsesh skill in `~/.agents/skills`, which `agy`
and the desktop app read (Codex and OpenCode share the same copy).

## Where hopsesh keeps its own files

hopsesh's own files for Antigravity are in `~/.gemini/hopsesh/antigravity/`:

- `sessions/<id>.jsonl`: hopsesh's copy of a conversation it moved or wrote here (the
  database's rows, from which it made the database);
- `sessions/<id>.jsonl.hopsesh.json`: a conversation's copies and hops (its lineage), for the
  conversations hopsesh moved, wrote or left behind;
- `rules.json`: the approval rules above.

Besides these, a move or a continuation writes the conversation's own files (its database in
`conversations/`, its `brain/` folder and its annotation) and nothing else in Antigravity's
stores. Protection writes the `hopsesh` set in `config/hooks.json`.

## What does not carry

A **move** brings the conversation, its subagents' conversations, its `brain/` files and its
annotation (with the title). It does not bring `agy`'s list cache (`agy` rebuilds it at its
next start), its prompt history, its last-conversation entry for `--continue`, the git
worktrees Antigravity's subagents made inside `brain/`, or a project's settings: a
conversation of an Antigravity project that is not set up on the new machine moves into the
default project there. The plan says so.

**Into Antigravity** from another agent: tool calls and their results arrive as text,
reasoning from another vendor is left out, and so are signatures, encrypted content, images
(unless they are text), cost and token history, and which model wrote each reply.

**Out of Antigravity**: prompts, replies, tool calls and their results (with a tool's whole
output from `brain/` when the database holds it shortened) and each subagent's last answer as
its call's result. Antigravity's bookkeeping steps (checkpoints, system messages, settings,
rules) are left out, and so is a compacted conversation's summary.

## Troubleshooting

- **"unsupported format; hopsesh only reads this conversation"**: a newer `agy` wrote the
  conversation in a format hopsesh does not know yet. It stays listed, and is only read until
  hopsesh knows that format. Please report it, with your `agy --version`.
- **"unsupported version"**: update `agy` (`agy update`) or the desktop app.
- **A moved conversation shows as "(untitled)" in `agy conversations list`**: `agy` lists
  titles from its cache, which it rebuilds when it next starts (resume any conversation, or
  start `agy`). The title is in the conversation's annotation, which `agy` reads then.
- **A rename shows in hopsesh but not in `agy`**: `agy` keeps the title it has cached for a
  conversation it has listed before.
- **"a program has the Antigravity conversation … open (or hopsesh cannot tell)"**: quit the
  `agy` or close the app that has it open. On another machine, hopsesh needs `lsof` there (or
  Linux's `/proc/locks`) to tell.
- **"reading Antigravity's conversations needs SQLite on that machine"**: install `sqlite3` or
  `python3` there.
- **"… on a Windows machine needs hopsesh there, up to date"**: install or update hopsesh on
  the Windows machine (newer than 0.12.0).
- **The protection hook is not offered**: `hopsesh notices status` says why: `agy` older than
  1.5.27, Windows, or no `agy` beside the desktop app. When it reads "off", your
  `hooks.json` sets `"enabled": false` in the `hopsesh` set.
- **"this conversation is the Antigravity app's: open it there"**: open the desktop app and
  find the conversation by its title.
- **`hopsesh cd` is refused**: run `agy -r <id> --add-dir <dir>` in the conversation's folder.

## Limits

- **A return into Antigravity makes a new conversation.** hopsesh does not add steps to a
  conversation `agy` has, so where it would add only the new work to an earlier copy (as it
  does for Claude Code and Codex), it writes a new conversation that continues it, and the
  earlier one stays as it is. The plan says so.
- No account folders or profiles in this round: Antigravity signs in per user (in the macOS
  Keychain), and hopsesh does not show who is signed in.
- Antigravity's own cloud (`agy --remote-agent`, remote projects) is not supported: no
  hand-off into it, and no listing of its agents.
- "Keep the old session running too" (a fork on resume) is not offered: `agy` cannot fork a
  conversation. `--keep-both` makes a separate copy instead.
- Subagents' conversations are not listed on their own: they move with the conversation that
  started them.
- A conversation hopsesh wrote into Antigravity shows no last prompt in hopsesh's list.
- On Windows, protection is not offered yet, live state uses a momentary check of the
  presence lock, and nothing has been checked with a real `agy`.
- The desktop app is recognised only on a Mac.

## What hopsesh never does with Antigravity

- It never touches your sign-in: not the Keychain entry, not
  `~/.gemini/antigravity-unified-session`, not the app's `daemon/` files, `mcp_config.json`, or
  Gemini CLI's `oauth_creds.json`, `google_accounts.json` and `.env` in the same folder.
- It never writes Antigravity's summaries cache (`conversation_summaries.db`), and never reads
  its full-text index. It never writes `history.jsonl`, `cache/last_conversations.json`,
  `config/projects/` or your settings.
- It never writes a conversation database that exists or that a program has open. It reads
  them read only, through SQLite; reading a closed one can leave SQLite's empty `-wal` and
  `-shm` side files beside it, which `agy` works with.
- It never runs `agy` except for `agy --version` and the `agy -r` you open, never starts the
  desktop app, and never calls a model.
