# Accounts and desktop opening

Accounts are named **runtime profiles** for Claude Code, Codex and OpenCode. (Antigravity, which
hopsesh supports experimentally, has none yet: it signs in per user, and hopsesh does not show
who; see [Antigravity](antigravity.md#limits).) Each pins an independent
vendor state directory to a persistent machine identity. Names and tags are labels: several
profiles can share the Personal tag, have different emails, or have identical display names.
Selection uses the profile ID, never an email or label.

## The Accounts screen

**Settings → Accounts** (or the sidebar) shows, across every machine:

- **Your accounts**, by email: the plans they are on, which tool on which machine is signed in
  to each, and how many sessions each ran. An account seen only in session records (signed in
  nowhere hopsesh can check) is shown apart, until it is signed in somewhere.
- **Where you're signed in**: machines × tools (Claude Code in the terminal, Claude desktop,
  Codex in the terminal, the Codex app, OpenCode in the terminal, OpenCode desktop), each cell with the tool's version and who it is signed
  in as in each folder. Claude desktop keeps its own sign-in, apart from the terminal's, and
  both write to `~/.claude`; when they are different accounts, the screen says so. The Codex
  app shares the sign-in of the folder it uses. A Mac reached over SSH alone can't show its
  sign-ins (the Keychain is locked to SSH): set up hopsesh there ([Machines](machines.md)).
- **Folders**: where each tool keeps its sessions on each machine (`default` is the tool's own
  `~/.claude`, `~/.codex` or `~/.local/share/opencode`), which tools use it, the sessions each account ran in it, and
  **New session…** to start one there as its account.

**Check all machines** rechecks every sign-in; each folder has its own check.

## Adding an account

**Add an account…** makes a new folder for Claude Code, Codex or OpenCode on this machine or on any
machine with hopsesh running, `~/.hopsesh/accounts/<agent>/<name>`, and signs it in. On
another machine the sign-in runs there in a tab here: open its link in your browser on this
machine (Codex prints a device code), or choose to sign in at that machine's screen. Your other
sign-ins are not touched, and nothing is copied between machines.

- A Codex folder keeps its sign-in the way your default Codex folder does
  (`cli_auth_credentials_store`), so its sessions match their account exactly.
- **Add the `claude-<name>` command** (on by default) adds a small command to `~/.local/bin`
  there that runs the agent in that folder, for using it outside hopsesh. Forgetting the
  account removes it (on another machine, when hopsesh there is reached); a command of that name that hopsesh didn't add is never replaced.
  A folder without one (added without it, or adopted) gets it later with **Add command** on
  its row, or `hopsesh accounts command <profile-id>`; `--remove` (or **Remove** next to the
  command) takes it away again. If the command went missing, for example after restoring a
  machine from a backup without `~/.local/bin`, the folder's row, `hopsesh accounts list` and
  `hopsesh doctor` say so, and **Add it again** puts it back under the same name. Moving a
  folder out of hopsesh's state folder updates its command. Commands are for macOS and
  Linux; on another machine, hopsesh there needs to be 0.9.1 or newer.
- Claude desktop always uses `~/.claude`, so sessions in an added folder open in a terminal.
- An OpenCode folder holds its own `data`, `state` and `config` folders, and its background
  service gets a port of its own (two services can't share one); the folder's row shows it.
  It signs in with `opencode auth login --standalone` run in the folder. Only `cli.json`'s
  display settings are copied from the default folder, never `opencode.json` (it may hold
  provider keys). OpenCode desktop uses only the default folder. See
  [OpenCode › Accounts](opencode.md#accounts).

Afterwards hopsesh reads back which account the folder got. To use another account, add a
folder for it rather than signing an existing folder in again: two folders for one account only
split its history.

Folders made by earlier versions live in hopsesh's state folder, where resetting hopsesh would
delete them; the Accounts screen offers to move them to `~/.hopsesh/accounts` (sessions and
sign-ins move with them).

Folders that already exist can be adopted with `hopsesh accounts add <agent> <name> --root
<path>` (add `--command` for its command too). Rename, tag and forget folders from the screen; forgetting leaves the folder and its
sign-in in place.

### Which account ran a session

A profile is a folder: its sign-in only says who is signed in to that root **now**. A root
that was signed in to another account before also holds that account's sessions, so a
session is labelled with the accounts recorded running it, never with its folder's sign-in:

- **Claude Code** stamps the organisation at every launch and resume (a `credential_org`
  record, since 2.1.281) and, with Remote Control, the owning user (`bridge-session`).
- **Codex** records the account and user that created a session (`creator_account_id`,
  `creator_user_id`, since 0.157), never updated on resume.
- **OpenCode** signs in per provider, not per person, and records no account in a session:
  hopsesh shows which providers each folder is signed in to (from `opencode auth list`,
  never a key or a label), and an OpenCode session shows no account.
- **Hopsesh** records the account a session's root is signed in to each time the agent starts
  it or takes a prompt, through its hook, in `~/.local/state/hopsesh/owners/` (per folder).
  This covers Codex resumes, older versions and sessions without Remote Control from then on.
  Inside Claude desktop it records desktop's own account, never the terminal's. The record
  moves with a session, and machines running hopsesh share theirs.

Hopsesh matches a recorded account to the profile signed in to it for the email. A run that
names its user matches only that user; one that names only a shared organisation (Team or
Enterprise) names no one. A recorded account no profile is signed in to now shows as
"another account"; a session that changed accounts says so in its tooltip; a session without
any record shows no account. Account filters and grouping use a stable fingerprint of the
recorded account, so they do not change when a profile signs in to another account.

To match these records, Hopsesh reads the public identity next to each login on its machine
(on another machine, hopsesh running there reads it):
`oauthAccount` in Claude Code's `.claude.json` (account, organisation and email; Claude Code
keeps its tokens in the Keychain or `.credentials.json`, which are never read), and the account
and user IDs in Codex's `auth.json` (`tokens.account_id` and the ID token's claims, decoded,
never verified or used; the tokens themselves are discarded unread), and Claude desktop's last
known account id (`lastKnownAccountUuid` in its `config.json`, taken alone: never its token
caches) with the organisation folders of its session index. A Codex folder that keeps its
sign-in in the keyring has no readable ids; it is matched by email to a verified sign-in of the
same account. Only fingerprints of these IDs are stored or sent to your other machines.

### Continuing under another account

- **Claude Code** resumes a session under another account: the API ignores reasoning signed
  for the other organisation, and the conversation continues. A session already in its place
  continues there (**Continue here** in the move review). Details shows "Continues as …" when
  its folder is signed in to another account than the one that ran it.
- **Codex** fails to resume a session under another account (its encrypted reasoning is bound
  to the one that produced it). Hopsesh refuses that resume and, through **Move** to the same
  place, continues a cleaned copy instead, keeping the original.
- A session with no record of its account counts as another account when it holds such
  reasoning.
- **OpenCode**: a session taken into another OpenCode folder continues there as a new session
  with its conversation (OpenCode's import), and the original stays as it was.

In the TUI, `a` opens Accounts; `1`/`2`/`3` adds Claude/Codex/OpenCode, `n` renames, `t` edits tags, `/`
filters, `u` selects untagged profiles, `g` cycles grouping, and the arrow keys collapse/expand
groups. `d` forgets a registration after confirming its name; `l` signs in and `r` scans. The setup asks for a name, tags, an optional existing
root and its machine. `A` on a selected session chooses a destination account and opens a plan.

```sh
hopsesh accounts scan
hopsesh accounts list --json
hopsesh accounts add claude "First personal" --tag Personal,Research
hopsesh accounts add claude "Second personal" --tag Personal
hopsesh accounts add codex "Client A" --tag Work
hopsesh accounts add opencode Work --tag Work
hopsesh accounts login <profile-id> --run
hopsesh accounts edit <profile-id> --name "Research" --tag Personal,Research
hopsesh accounts forget <profile-id>
```

Remote discovery requires an initialized Hopsesh machine identity. SSH alone can read
sessions, but does not initialize remote account tracking. On the remote machine, install
Hopsesh if needed and run `hopsesh accounts scan --machine local`, then click **Scan
accounts** on the controlling machine. The GUI shows an account setup notice for reachable
machines without that identity; scanning never silently installs or initializes remote software.

`forget` removes only Hopsesh's registration. Vendor files, login and credentials remain.
A known default root is rediscovered on the next scan. A remote custom root must first be
registered by Hopsesh on its own machine. Scanning imports its stable registration ID and
public observations; it does not write remote files or start a remote login. Local names
and tags stay local. Offline machines retain their last observation, explicitly marked stale.
There is no background account daemon. Normal session scans reuse login metadata for up to
five minutes; Scan accounts forces a public status check. Apply and launch recheck the login.

## Move and return

Choose **Move → Move to another account…**, select the destination profile, review what
carries over and apply. Other-agent transfers also have a destination account selector.
The plan identifies both profiles. An unqualified target uses the known default profile;
it never silently chooses among custom accounts.

The GUI shows the observed email or account label, with the runtime profile beneath it.
A single destination is a static identity card; multiple destinations use a profile
selector without an extra duplicate Default option. The arrow beside **Continue** chooses
the agent desktop app, Hopsesh Terminal or the configured external terminal. The choice is
remembered per agent and used when applying the transfer. Unsupported desktop destinations
explain their restriction and fall back to the terminal preference.

### Instruction review

Expand **Source instructions** to inspect paths, scope and file text, then select individual
files. Hopsesh discovers the module's declared global instruction files in the selected
source profile and declared instruction files directly in the session's project directory.
It does not resolve imports, parent-directory rules, skills, settings or automatic memory.
Remote transfers package these same declared files for review. Arbitrary submitted paths
are rejected, and a selected file that disappears or becomes unreadable blocks the plan.

Selected text is quoted in the handoff briefing; destination instruction files are never
created or overwritten. Each file is bounded to 8,000 bytes, and the final briefing can
shorten it further to fit the context budget. Review **What the agent is told** for the
final text. On a round trip, earlier quoted text may remain conversation history, but the
original instruction files stay in place and edits are not synchronized back. Review the
current source files on every transfer. The CLI's `--carry-rules` retains its global-only
meaning; individual file selection is available in the GUI.

This explicit selection follows the vendors' distinction between conversation context and
persistent instructions: [Claude memory](https://code.claude.com/docs/en/memory) and
[Codex AGENTS.md](https://developers.openai.com/codex/guides/agents-md). The launch control
uses a default action with adjacent alternatives, following
[split-button guidance](https://www.nngroup.com/articles/split-buttons/).

### Review notices

Cross-agent moves create portable conversation history and leave private vendor state out.
Moving between runtime profiles does not prove that different people own the two logins;
matching account labels also cannot establish permission to reuse private native state.
An active source is transferred as a snapshot: later messages are not synchronized, and
hopsesh does not stop that process or change its title.

The weekly drift workflow checks current published agent versions against the tested
versions, commands and schemas. It does not certify live resume behavior on every release.
Codex native writing therefore remains experimental, with untested versions identified
separately. See [drift detection](drift.md).

### CLI examples

```sh
hopsesh plan claude@<source-profile-id>/<session-id> --in codex --target-profile <target-profile-id>
hopsesh pull claude@<source-profile-id>/<session-id> --in codex --target-profile <target-profile-id> --yes
hopsesh push codex@<source-profile-id>/<session-id> laptop --in claude --target-profile <remote-profile-id> --yes
```

The source key also accepts a machine alias, for example
`laptop:claude@<source-profile-id>/<session-id>`. IDs come from `accounts list` and `ls --json`.

Current public vendor status cannot reliably distinguish every user/workspace combination.
Matching emails, organizations or plans therefore **do not permit native append across profiles**.
Account transfers write visible conversation history to a fresh native session ID, retain causal
lineage and preserve the original protected state. Signed reasoning, encrypted compaction and
other private runtime state are not replayed. The plan reports conversion losses. A return uses
a new portable copy when identity continuity is unverified, including repeated A → B → A trips.
Independent work in both copies requires a separate branch (`--keep-both`); it is never merged
silently. Operation receipts make retries idempotent; forks keep separate branch counters.

Journey counts stops by machine, agent, profile and observed login binding. It also reports direct
machine transfers and machine round trips separately: changing accounts twice on one computer
is not machine travel. Login changes create new replica segments; previous work retains its
authorship when native anchors verify the inherited history.

Cloud-provider account selection is separate. Bring a cloud session to its default local profile
first, then use an account transfer. Cloud returns preserve that pinned profile through adoption.

## Desktop app

For a local Codex session in the default `~/.codex` store, use the Resume menu's **Codex app**
option, TUI `D`, or:

```sh
hopsesh open codex@<profile-id>/<session-id> --app
```

Hopsesh checks the installed app/protocol handler and opens `codex://threads/<thread-id>`.
The URI selects the exact existing thread. It does not launch a terminal or send a message.
`codex app <path>` is a workspace launcher and is not used as a session-resume command.
[OpenAI deep-link documentation](https://learn.chatgpt.com/docs/reference/commands#deep-links).

The documented link cannot select `CODEX_HOME`, another login, a fork or a first prompt.
Custom profile roots use an integrated or external terminal; the desktop option explains why
it is unavailable. Hopsesh does not change the desktop app's current account. A successful
OS launcher exit confirms dispatch, not that the vendor has loaded or indexed the conversation.

## Vendor limits and verification

- Claude subscriptions support `CLAUDE_CONFIG_DIR` isolation. Multiple Claude Console logins
  without API keys cannot be isolated this way; Hopsesh reports this limitation. See
  [Claude Code authentication](https://code.claude.com/docs/en/authentication).
- Codex profiles pin `CODEX_HOME` and `CODEX_SQLITE_HOME`. New profiles request the OS keyring;
  no silent plaintext fallback is configured. If the vendor cannot use a keyring, its login
  must report the failure. Existing roots retain their own configuration.
- Hopsesh clears inherited credential/provider/root overrides for scoped launches; credentials
  belong in the vendor's configured storage. It uses public login status (`account/read` with
  `refreshToken:false` for Codex) and, on this machine only, the identity fields described in
  [Which account ran a session](#which-account-ran-a-session). It never uses, stores or
  transports tokens or other credentials.
- Account/binding observations have limited confidence. A vendor-hidden change cannot be
  detected from an unchanged public response. Portable copies avoid relying on that distinction.
- Automated fixtures test root isolation, changed plans, repeated routes, cloud adoption,
  forks/lineage, CLI/GUI/TUI and desktop launch dispatch. Paid real two-account sign-ins and
  vendor desktop indexing remain separate live acceptance checks; synthetic tests do not prove them.

Storage is `accounts.json` in Hopsesh's state directory, guarded by a cross-process lock and
atomic replacement. Lineage uses `lineage/5` and peers require protocol 5. Old receipt formats
are refused rather than silently assigned to a default account. The optional presence daemon
is a separate future-release proposal, not required or installed by Accounts.

### Opening a local session in Claude Desktop

Hopsesh uses the [documented Claude Code launcher](https://code.claude.com/docs/en/desktop)
`claude --desktop --resume <session-id>` for a saved local session. This requires
Claude Code 2.1.285 or newer, macOS or Windows x64, Claude Desktop, and a subscription
login. Claude checks installation, login and competing live sessions. API-key and
third-party-provider logins are not supported by this launcher. Hopsesh waits for
its result in a temporary terminal, reports errors, and leaves no terminal tab.
The TUI preserves terminal input/output for the same command.

An already-running Desktop session needs a different focus path: the CLI rejects it
as in use. For a live session identified as belonging to Desktop on macOS, Hopsesh
uses Desktop's own resume URL with that session's current CLI ID, after rechecking
live ownership and verifying the public app bundle and version (2.19675.1 or newer).
This is an observed implementation contract, not a documented public focus API;
the upstream drift check covers it. Older/unverified builds and other platforms
report that exact focus is unavailable. The
[upstream duplicate-session issue](https://github.com/anthropics/claude-code/issues/80773)
is why Hopsesh does not send historical IDs or blindly import to focus a chat.

Both actions require the default account profile and native `.claude` root. They do
not switch Desktop accounts, copy credentials, or send a message. Desktop can still
ask for folder trust or sign-in. A successful launcher handoff alone does not prove
that Desktop completed an import; any Desktop-side prompt must be completed there.
