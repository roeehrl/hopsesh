# hopsesh reference (version 0.12.0)

## Read-only commands

| Command | Does |
|---|---|
| `hopsesh ls --json [--host M] [--agent A] [--repo R] [--live] [--no-git] [--limit N] [--tree] [--with-forks] [--lineage]` | list sessions (with `--tree`: child sub-sessions, subagents, shared notes, and with `--with-forks`: native/desktop forks); each lineage has its hops and revision counts, `--lineage` adds every revision (large) |
| `hopsesh show <ref> --json [--lineage]` | one session's details and lineage (`--lineage`: every revision and state) |
| `hopsesh plan <ref> --json [--in A] [flags]` | what pulling it would do; never writes |
| `hopsesh agents --json` | the agents hopsesh supports and what is installed here |
| `hopsesh hosts --json` | known machines and whether each is allowed |
| `hopsesh hosts status [machine] --json [--refresh]` | what hopsesh can do on each machine: its version against the newest, receiving, command, each agent's hook and skill, with the fix for each (exit 3 when one needs something) |
| `hopsesh installs --json` | every hopsesh on this machine (the app, commands, packages, hopsesh's own copy): version, owner, which one the machine runs |
| `hopsesh clouds --json` | the agents' clouds, whether each is allowed, and their state |
| `hopsesh clouds test [cloud]` | check a cloud's login and flags, read-only |
| `hopsesh plan <ref> --to <cloud> --json [flags]` | what handing it off to a cloud would do; never writes |
| `hopsesh doctor [machine] --json` | SSH, host trust, agents, skill |
| `hopsesh version` | the installed version |

## Needs the user's yes first

`hopsesh pull <ref> --json --yes [flags]` moves the session here or continues it in another
agent. `hopsesh push <ref> <machine> --json --yes [flags]` sends a session on this machine to
another machine whose hopsesh receives sessions (same flags, `--dry-run` to plan; `--to` is a
folder there). `hopsesh handoff <ref> --to <cloud> --json --yes [flags]` starts a cloud session
that continues it (a briefing and a branch); for `claude-cloud` only the user can run it, in
their own terminal (Claude Code starts the session there and may ask them a question).
`hopsesh clouds cleanup --list --json` lists the branches hand-offs left on the remotes and
which are merged, and `hopsesh clouds cleanup --yes` deletes the merged ones (undo pushes them
back); the approval rule covers both. `hopsesh clouds continue <hop>` takes a hop whose first
leg waited for a terminal on to the next cloud. `hopsesh cd <ref> <dir> --json --yes [--other-repo] [--stop-local]` continues a session on this
machine in another folder, keeping the session (`--dry-run` plans; an open Claude Code or OpenCode
session changes folder when the user types `/cd <dir>` in it, which hopsesh waits for, up to `--wait`).
`hopsesh installs --align --yes` brings the other copies of hopsesh on this machine to this
version (the app with its own updater). `hopsesh undo <id>` reverses a pull, a push, a folder change or
a hand-off (a cloud session itself stays in the cloud).
`hopsesh cleanup <ref> --dry-run --json` plans removing the old copies of a session the user
continues elsewhere (every agent and allowed machine, with subagents and forks, and failed
pulls' leftovers; it never writes), and `hopsesh cleanup <ref> --json --yes` archives them
(`hopsesh undo <result.journal>` brings them back); `--delete` deletes them for good instead.
Copies open in their agent and the copy continued are never touched; copies with work the one
continued lacks are skipped, and taking them anyway is the user's call. When the copy continued
was deleted in its agent (Claude Desktop deletes the transcript and leaves hopsesh's lineage
files), `cleanup` still finds its family from those files: name the deleted copy or its
original. The files left behind are offered as `gone` items, and the original, now the only
copy, is skipped unless the user forces it. `hopsesh lineage retry <journal> --json` writes the lineage
acknowledgements a move reported as pending; `--skip-conflicts` drops the ones whose session went
another way since.

## handoff flags

| Flag | Meaning |
|---|---|
| `--to <cloud>` | the cloud (`claude-cloud`, `codex-cloud`, `copilot-cloud`, `jules`, `devin`, `amp`) |
| `--env <id or name>` | `codex-cloud`: the environment the task runs in (only the one the user picks; the repository's remembered one is the default) |
| `--attempts <1-4>` | `codex-cloud`: that many attempts at once (only when the user asks) |
| `--starting-diff` | `codex-cloud`: the changes go with the task instead of on a new branch (the session's branch must be on the remote as it is) |
| `--untracked <path or glob>` | carry this untracked file (repeat it); credential-like files never go |
| `--bundle` | the agent uploads the repository instead of hopsesh pushing a branch (a repository not on GitHub; results can't be pushed back) |
| `--history-file` | also commit the conversation as `.hopsesh/handoff.md` (only when the user asks: anyone who can see the branch can read it) |
| `--note-file <path>` | a handoff note for the briefing |
| `--brief-file <path>` | the briefing the user wrote, instead of hopsesh's |
| `--carry-rules` | add the user's instructions for every project to the briefing (only when the user asks) |
| `--cleanup after-merge\|on-undo\|never` | when hopsesh deletes the handoff branch |

## plan and pull flags

| Flag | Meaning |
|---|---|
| `--in <claude|codex|opencode|antigravity|grok>` | continue in this agent (default: the session's own agent) |
| `--fidelity history\|note` | another agent gets the whole conversation as text (default), or only a briefing |
| `--native` | another agent that can replays exact tool calls as its own (experimental) |
| `--note-file <path>` | a handoff note for the other agent's briefing |
| `--via import` | let the other agent's own importer convert the session (Codex reads Claude Code sessions); hopsesh still adds its briefing |
| `--carry-rules` | add the user's instructions for every project of the session's agent to the briefing (only when the user asks) |
| `--go` | start the continued session with "Continue." |
| `--clone` | clone the repository into the repos folder if it is not here |
| `--to <dir>` | continue in this directory instead of matching the repository |
| `--worktree auto\|create\|main` | recreate the session's worktree (auto), always use one, or the main checkout |
| `--rc` | turn the agent's remote control on, where it has one |
| `--notify` | protect the original until the session moves back: blocked or warned, per the user's setting (default on; `--notify=false` leaves it alone) |
| `--redact` | redact likely secrets in the copy |
| `--stop-local` | quit a copy of this session, or an open sub-session, open here first (in a terminal hopsesh can stop) |
| `--restart-app` | when an agent's desktop app here has the session or a sub-session open (Antigravity on a Mac): quit the app, transfer, and open it again, also when the transfer fails; ask the user first |
| `--keep-both` / `--replace` | when both copies changed: keep both / replace the copy here |
| `--no-sync` | leave the checkout alone (default: fetch, and fast-forward when clean) |
| `--push` | push the source branch's unpushed commits first |
| `--with-children` | include child sub-sessions, subagents, and teammates when moving or continuing (default true) |
| `--root-only` | transfer only the root session without child sub-sessions or subagents |
| `--with-forks` | include linked native and desktop user forks in a session tree transfer |
| `--skip-live` | skip currently open child sub-sessions instead of blocking the transfer |
| `--children <list>` | only include these child sub-sessions or forks (id, prefix, name, or title) |
| `--include-missing-cwd` | also bring finished subagents and sub-sessions whose working directory no longer exists (a removed worktree), working in the root session's folder; by default such subagents are skipped with a warning and other sub-sessions block |

## JSON

`plan --json` prints the plan: `kind` (`move` or `continue`), `key`, `title`, `agent`,
`source`, `target.cwd`, `repo`, `sync`, `conflict`, `warnings`, `blockers`, when a session
tree transfers `graph`, and for another agent `continue` (`relation`, `report`, `briefing`).
`pull --json --yes` prints `{"plan": …, "result": …, "command": "…"}`; the result has `journal`
(for undo), `syncNote`, `graph` (when a session tree was written),
`pushed`, `pushError`, `warnings`. `handoff --json --yes` prints
`{"plan": …, "result": …, "handoff": …}` (and `error` when a step failed); `handoff` has
`session`, `url`, `branch`, `env`, `noun`, `steps`, `stayed`, `failed`, `message`, `manual`,
`pasted` (the user gave the session's link by hand) and `noFollowUp`. A pull from a cloud prints `{"plan": …, "result": …, "brought": …}`; `brought`
has `outcome`, `message`, `branch`, `worktree`, `command`, `written` (hopsesh wrote the
session from what the cloud gave back) and `loss`. `hopsesh clouds env codex-cloud --json`
lists each repository's Codex cloud environment.

## Permissions and the sandbox

hopsesh reads other machines over SSH and writes into the agents' data folders, which agent
sandboxes usually block. `hopsesh skill install --add-rules` adds approval rules for each agent:
the read-only commands run without asking (and, in Codex, outside its sandbox), while `pull`,
`push`, `handoff`, `undo`, `cleanup`, `lineage`, `clouds cleanup` and `clouds continue` always ask. In OpenCode the
rules work through hopsesh's plugin, which `hopsesh notices install` adds. In Antigravity and Grok Build they
work through hopsesh's hook, which `hopsesh notices install` adds too.
