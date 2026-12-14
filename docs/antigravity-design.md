# Plan: first-class Google Antigravity support in hopsesh

**Status: built (PRs 0–8), shipping as `Experimental` (D10).** The decisions in §0 were
accepted as recommended, except D9, which the user widened (the table shows the decision as
taken). The text below is the plan as approved; where a PR built something differently, its
"Left by PR N" note in §8 says how and why, and what it left. The user documentation is
[antigravity.md](antigravity.md). Still to come: the switch to `Stable` once D10's condition
is met, and the optional PR 9 (D6).

Baseline: hopsesh `main` @ 15cef7d (0.9.1). On the machine the plan was written on:
- Antigravity CLI `agy` 1.5.30 (`~/.local/bin/agy`, Go, arm64);
- the Antigravity desktop app 2.40.0 (`/Applications/Antigravity.app`, `com.google.antigravity`).

The facts in §2 come from a read-only investigation of that machine on 2026-12-14. One `agy`
conversation existed; the desktop app had none. Facts marked **UNVERIFIED** are inferred from
the binary's strings, its built-in documentation or its changelog, and are checked in the sandbox
(§7) before the PR that depends on them merges.

---

## 0. Decisions needed from you

Each has a recommendation.

| # | Decision | Recommendation |
|---|---|---|
| D1 | **Surfaces.** The CLI (`~/.gemini/antigravity-cli/`) and the desktop app (`~/.gemini/antigravity/`) keep separate conversation stores in the same format, and neither shows the other's conversations. `agy`'s own import from the app *moves* a conversation and deletes the source. Should hopsesh treat them as one agent with two stores, and resume app conversations in the app? | One agent, `antigravity`, listing both stores with a Kind per surface. Resume CLI conversations with `agy -r <id>`. Resume app conversations in the app if an `antigravity://` link that opens a conversation is confirmed in the sandbox; otherwise "Open Antigravity" plus the conversation's title. Never use `agy`'s import, because it deletes the source. **As built (PR 7):** the app 2.40 has no link that opens a conversation (V9), so an app conversation says to open it there. |
| D2 | **Schema.** The steps are protobuf blobs. `agy` embeds Google's 410 `.proto` descriptors, which give every field name. Shipping those descriptors (extracted from a proprietary binary) in hopsesh is a licensing risk. Instead, hopsesh can carry its own partial schema: the field numbers it reads and rewrites, with every other byte kept as is. | hopsesh's own partial schema (`protowire`, about 60 fields), unknown fields preserved byte for byte. The extracted descriptors are used only by a developer tool that checks the partial schema against each new `agy` release (the drift check). They are never committed. |
| D3 | **Writing conversation files.** Antigravity has no import or export command or API. A move or a continue-into-Antigravity can only work by writing files into the target's store: a new `conversations/<id>.db`, `brain/<id>/` and `annotations/<id>.pbtxt`. The summaries index (`conversation_summaries.db`) is a cache that `agy` rebuilds from the `.db` files at startup. | Write only new files for a conversation id that is not on the target. Refuse when that id's presence lock is held. Never write `conversation_summaries.db`, `jetbox_summaries_proto.pb`, `history.jsonl` or `cache/last_conversations.json`. Accept that the title shows as "(untitled)" until `agy` rebuilds its index, unless the sandbox shows that an annotation title or a rebuild fixes it (§7, V3). |
| D4 | **Continue from Claude Code, Codex or OpenCode into Antigravity.** Gemini models need a thought signature on every function call in the history. hopsesh cannot produce one, so a converted history cannot contain native tool calls. | Write a new Antigravity conversation in which earlier tool calls and their results become text in the assistant's turns. This is the same loss Codex already has for foreign tool calls. This ships only if the sandbox shows that `agy -r` resumes such a conversation and the model answers (V5). Otherwise fall back to a new conversation seeded with hopsesh's transfer document (`agy -i "<prompt>"`, the document in the conversation's `brain/` folder). |
| D5 | **Live detection.** A running conversation holds an exclusive `flock` on `presence/<id>.lock`. A non-blocking probe that takes the lock and releases it at once could, in a window of microseconds, make an `agy` that is starting that conversation fail. | Look for an open handle on the lock file first (`lsof` on macOS and Linux; on Windows, opening the file without sharing). Use the momentary `flock` probe only where that is unavailable. Treat "can't tell" as live for writes, and as "maybe live" in listings. |
| D6 | **Accounts and profiles.** Sign-in lives in the macOS keychain (go-keyring), per macOS user, not per data folder. A second data folder (`agy --gemini_dir`) may therefore share the sign-in (UNVERIFIED). | Ship one account, with no profiles, in this round. Add profiles in an optional PR 9 only if the sandbox shows that a second `--gemini_dir` keeps its own sign-in (V7). The account probe reports only "signed in" or "not signed in", from `agy usage` if it prints no secrets (V8), else not at all. |
| D7 | **Protection hooks.** Antigravity reads hooks from `~/.gemini/config/hooks.json`, a map from a hook-set name to its events, shared by the CLI and the app. The other option is a plugin under `~/.gemini/config/plugins/hopsesh/`, which needs `config.json`'s `plugins.hopsesh.enabled` set. | One `"hopsesh"` entry in `hooks.json`. hopsesh adds, updates and removes only that key and leaves the others as they are, as it does with Claude's `settings.json`. User hooks fail open, so hopsesh's hook blocks by printing `{"decision":"deny"}` and exiting 0. It also returns `allow` for the user's hopsesh allow-rules. |
| D8 | **Test fixtures.** Most fixtures can be built by hopsesh's own encoder. Checking that `agy` really resumes a written conversation needs real `agy` runs in a sandbox (`--gemini_dir` in the scratchpad), and each run is a model turn on your Google account (a few short prompts, under 20 turns in total). An app-conversation sample needs one turn in the desktop app. | Yes to sandbox `agy` runs with short prompts. For the app sample, you run one short turn in the app and hopsesh copies the files into the scratchpad. No real conversation of yours is committed; committed fixtures are synthesized or scrubbed sandbox ones. |
| D9 | **Version range.** The format changes between releases: `step_format`, a legacy `.pb` store, a "DB trajectory V2" switch, and new step types (the changelog notes "unknown step type" errors when older conversations are resumed). | **Decided:** `agy` 1.5 and later, and the app 2.40 and later, with no upper bound. Older versions are "unsupported". Newer versions are not refused by number; the format itself is gated instead: a conversation DB `user_version` other than 1, a `step_format` other than 0, or a field that the partial schema knows changing type makes that conversation read-only, with an "unsupported format" note, never moved or written. CI's drift check installs the latest `agy` and runs the format and resume checks against it, so a later release that breaks hopsesh is caught there, before users report it (§6, PR 7). **As built (PR 7):** the weekly drift probe and the nightly job install the latest `agy` from Google's release server (SHA-512 checked, no sign-in) and run `agydrift` and the stand-in comparison; the nightly's turn checks need a Gemini API key secret. |
| D10 | **Stability.** | Ship as `Experimental`. Move to `Stable` after two green weeks of the nightly real-agent job and a pass of the manual checklist (§7.4), as for OpenCode. |
| D11 | **Antigravity's own cloud** (`agy --remote-agent`, remote projects). | Not in this round: no hand-off into it and no listing of remote agents. |

---

## 1. Summary and parity table

**Summary.** Antigravity keeps **one SQLite file per conversation**, so it fits hopsesh's
file-bundle model better than OpenCode's shared database did. The infrastructure built for
OpenCode is reused: N agents in the app, CLI, TUI and GUI; the read-only SQL host; virtual bundle
files; session stamps; the vendor-session journal. The new work:

1. **A protobuf layer** (`agents/antigravity/pb`). It covers decode, encode and path rewrite over
   hopsesh's partial schema (D2) and keeps unknown fields byte for byte. It is the riskiest part
   and the one the drift check watches.
2. **The module `agents/antigravity`**:
   - **Listing** reads the summaries cache, plus each `.db` that is missing from it.
   - **Moves** carry a consistent snapshot of the `.db`, the conversation's `brain/` folder and its
     annotations.
   - **Writing** creates only new files, never an open one (D3).
   - **Resume** uses `agy -r`.
   - **Protection** is a `hooks.json` entry (D7).
3. **Cross-agent conversion** (§4): an Antigravity → IR reader, and a writer from IR into a new
   Antigravity conversation (D4).

**Parity table.** "Full" means the same as the best of Claude Code, Codex and OpenCode. "Partial"
means it works with a stated loss. "N/P" means not possible; "✗" means intentionally not done.

| hopsesh capability | Claude / Codex / OpenCode | Antigravity (planned) | Why / how |
|---|---|---|---|
| List sessions (local + remote) | Full | **Full** | `conversation_summaries.db` (title, preview, workspace, status, parent), plus a decode of `trajectory_metadata_blob` for any `.db` missing from it. Subagent conversations (`parent_conversation_id`, `nesting_depth > 0`) are counted, not listed. Remote: read the summaries DB with `sqlite3`, else `python3 -I`; the `.db` files are only copied for a move. |
| Preview / last prompt / title | Full | **Full** | Decoded `USER_INPUT` and `PLANNER_RESPONSE` steps. The title comes from the summaries DB, else the annotation, else Untitled. The typed prompt is extracted from the wrapper Antigravity adds around it (V2). |
| Rename | Full | **Partial** | `annotations/<id>.pbtxt` `title:"…"`, the user-title mechanism. Written only while the conversation is not live. hopsesh shows it; `agy` shows it only for a conversation it has not indexed yet, because its cache's title wins (V3, §2.3). |
| Live / busy detection | Full | **Full** | The presence lock (D5), plus the summaries `status`/`not_fully_idle` columns. |
| Stop | Partial–Full | **Partial** | Only an `agy` that hopsesh started (an owned tab). The app's language server is never signalled. |
| Move to another machine | Full | **Full** | Snapshot of the `.db` in one read transaction (§3.3, as built in PR 3), `brain/<id>/`, the annotation, and child subagent conversations; the target's `.db` is made from it. Paths rewritten (§3.5). Not carried: the summaries row (rebuilt by `agy`), `history.jsonl`, `--continue`'s last-conversation entry, and a custom project's `config/projects/<id>.json` (the conversation is moved to `default-cli-project` when the project is unknown on the target). |
| Path rewrite | Full | **Full** | Protobuf-aware (§3.5): workspace `file://` URIs, `dynamic_workspace_uris`, terminal `cwd`, `full_output_uri` into `brain/`, path-valued tool arguments, `skills_paths`, permission grants, git roots. The JSON transcript files in `brain/` are rewritten with the existing JSON rewriter. |
| Repo / worktree setup | Full | **Full** | Generic core. Subagent worktrees live in `brain/<id>/.system_generated/worktrees` and are not set up again on the target. |
| Change dir in place (`cd`) | Full | **✗ (refused, PR 3)** | Refused with the hint `agy -r <id> --add-dir <dir>`: the folder is in many rows and in `agy`'s list cache, and an in-place rewrite of a `.db` `agy` may open was not judged safe (Left by PR 3). There is no in-session `/cd`. |
| Resume / continue command | Full | **Full** | `agy -r <id>` in the workspace folder; for app conversations, see D1. |
| Fork on resume | Full / Partial | **Partial** | `agy` has no fork flag. hopsesh forks by copying the conversation under a new id (and new child ids), recorded in its lineage sidecar. `agy` sees an unrelated conversation. As built in PR 3, a fork is the core's copy kept beside the original (`--keep-both`, or a pull the core forks); `ResumeOptions.Fork` stays refused. |
| Protection (stale-copy guard) | Full / Partial | **Full** | `hooks.json` `"hopsesh"` entry (D7): `PreToolUse` denies tool calls in a stale copy; `SessionStart` and `PreInvocation` add the notice. |
| Skill install | Full | **Full (no extra install)** | Antigravity already reads `~/.agents/skills`, and hopsesh's skill was loaded on the investigated machine. |
| Allow-rules for hopsesh commands | Full | **Full** | The same hook returns `allow` or `ask` for `run_command` calls that match the user's rules. |
| Accounts / multiple profiles | Full / Partial | **✗ in this round** | D6. |
| Account probe | Full / Partial | **Partial** | D6. |
| Capacity / usage | Full | **Full (context) / Partial (plan)** | Model from `gen_metadata.chat_model.response_model`. Window from a table of Gemini models in the module (refreshed by the drift check). Usage from `CortexStepMetadata.model_usage`. Plan from `agy usage` only if V8 passes. |
| Desktop app awareness | Full / Partial | **Partial** | Detect `/Applications/Antigravity.app` (macOS) and its install folders on Windows and Linux; list its store (D1). As built in PR 6: on a Mac only; Settings › Agents names the app and its version, and presence knows its processes. |
| Lineage / forks / undo | Full | **Full** | Lineage sidecar in hopsesh's state (as for OpenCode). Undo deletes the files hopsesh wrote, guarded by a stamp (as built: the steps' count, last `idx`, payload bytes and statuses), so work done since is never deleted, and it refuses while `agy` has the conversation open. |
| Cloud hand-off from Antigravity | Full | **Full (to Claude / Codex clouds)** | Reader → IR → the existing cloud drivers. Built in PR 5 (tested to Claude Code cloud with the stand-ins). |
| Antigravity's own cloud | — | **✗** | D11. |
| Continue Claude/Codex/OpenCode → Antigravity | Full | **Partial** | D4: tool calls become text. Built in PR 5 (a new conversation, text only); V5 passed on a real agy (§7.3). |
| Continue Antigravity → Claude/Codex/OpenCode | — | **Full** | The reader lifts steps to IR (§4). Built in PR 5. |
| Return into an existing Antigravity conversation | Full / Partial | **✗ in this round** | Appending steps to an existing conversation DB is the riskiest write. A return creates a new linked conversation, as OpenCode's does. |
| Peer push | Full | **Full** | Bundle files are ordinary files once snapshotted (the conversation files hopsesh makes, its brain files and annotation). |
| GUI / TUI / CLI / client API | Full | **Full** | Agent `antigravity`, short name `agy` accepted in commands (`--in agy`). Built in PR 6 (`Spec.Aliases`; the client API takes the id). |

---

## 2. Antigravity facts the design relies on

### 2.1 Folders

All under `~/.gemini/` (moved by `HOME`, or by `agy`'s hidden `--gemini_dir=<abs>` flag):

| Folder | Owner | Holds |
|---|---|---|
| `antigravity-cli/` | `agy` | Conversations, `brain/`, `annotations/`, `presence/`, the summaries cache, `history.jsonl`, `cache/`, `settings.json` (`trustedWorkspaces`), logs |
| `antigravity/` | Desktop app (its language server runs with `--app_data_dir antigravity`) | The same layout; also `daemon/hub_<port>.json`, which holds a CSRF token and is never read |
| `antigravity-ide/` | The IDE (not installed here) | The same layout (from the built-in docs; treated as a third store when present) |
| `config/` | Shared by all | `projects/<id>.json`, `config.json`, `hooks.json`, `mcp_config.json`, `plugins/`, global rules |

`~/.gemini/antigravity-unified-session` is a sign-in flag file. It is never read or copied.
`~/Library/Application Support/Antigravity/` holds only Chromium profile state and is never read.

### 2.2 One conversation

- **`conversations/<id>.db`**: SQLite in WAL mode, `user_version` 1. `<id>` is the `cascade_id`.

  | Table | Content |
  |---|---|
  | `trajectory_meta` | ids, `trajectory_type` (4 = cascade), `source` (17 CLI, 18 app, 16 subagent) |
  | `steps` | `idx`, `step_type`, `status`, `has_subtrajectory`, `step_format`; `step_payload` is a full `gemini_coder.Step`; `metadata`, `error_details`, `permissions`, `task_details` and `render_info` are separate copies of parts of it |
  | `gen_metadata` | One row per model call: model name and usage |
  | `executor_metadata` | One row per turn: config, `dynamic_workspace_uris` |
  | `parent_references` | Subagent parents |
  | `trajectory_metadata_blob` | Row `main`: workspaces, project id, created time, root and parent ids |
  | `battle_mode_infos` | Side-by-side model runs |

- **`brain/<id>/`**:
  - `.system_generated/steps/<n>/output.txt` holds full tool outputs, referenced from the DB by
    absolute `file://` URI.
  - `logs/transcript.jsonl` and `transcript_full.jsonl` (plus chunked copies) are a plain JSON
    transcript; the first is the hooks' `transcriptPath`.
  - `scratch/` and agent artifacts.
- **`annotations/<id>.pbtxt`**: text-proto title, tags, archived and pinned state.
- **`presence/<id>.lock`**: held with an exclusive `flock` while a process has the conversation open.

### 2.3 Index and resume

- `agy conversations list` scans `conversations/*.db`, takes titles from
  `conversation_summaries.db` and status from the presence locks. With only a `.db` copied in, it
  lists the conversation as `(untitled)`.
- At startup `agy` reconciles the summaries cache with the `.db` files (restores, re-caches,
  prunes).
- `agy -r <id>` finds the conversation by its `.db` alone (V1, verified): a `VACUUM INTO`
  snapshot without a WAL, alone in a fresh store, resumes under the same id; `agy` switches it to
  WAL and makes its `brain/` folder itself.
- **What writes:** `agy conversations list` (1.5.30) reads only, and takes titles only from the
  summaries cache. Every real start (a resume, `agy usage`) starts a language server, writes a log
  and reconciles the summaries cache. hopsesh never runs `agy` to read; it reads files. It runs
  `agy` only for `--version` and to resume.
- **Titles (V3):** a start that finds no summaries row for a conversation builds one, titled from
  its annotation. An existing row's title always wins over the annotation, even after a restart.
  So a hopsesh rename shows in hopsesh, and in `agy` only for a conversation `agy` has not
  indexed yet (a moved one, before its first start).
- **The summaries cache** of a new store has only `conversation_summaries`; `conversation_parents`
  and the full-text tables appear some starts later. hopsesh reads the cache without them.

### 2.4 Hooks, rules, skills

- **Hooks:** a `hooks.json` map `{ "<set>": { "enabled": true, "PreToolUse": [{ "matcher": "<regex>",
  "hooks": [{ "type": "command", "command": "…", "timeout": 30 }] }], "SessionStart": […],
  "PreInvocation": […], "Stop": […] } }`.
  - Input is camelCase JSON: `conversationId`, `workspacePaths`, `transcriptPath`, `cwd`,
    `toolCall{name,args}`, `hookEventName`.
  - Output is strict protojson: `{"decision":"allow|deny|ask|force_ask","reason":…}`.
  - User and workspace hooks fail open.
  - Tool names are lowercase (`run_command`, `read_file`, `write_file`, `edit_file`, …).
- **Rules:** `GEMINI.md` / `AGENTS.md` from cwd up to the repo root; `.agents/rules/`;
  `~/.gemini/GEMINI.md`.
- **Skills:** `SKILL.md` folders in `.agents/skills/`, `~/.gemini/…/skills` and `~/.agents/skills`.

### 2.5 Versions

- `agy --version` prints `1.5.30`; `agy update` self-updates. Supported: 1.5 and later; the app
  2.40 and later (D9).
- The app version is in `Info.plist` (`CFBundleShortVersionString`); the app updates with
  electron-updater.
- Format signals:
  - the conversation DB's `user_version`;
  - the summaries DB's `user_version` (3);
  - `steps.step_format`;
  - `CortexStepMetadata.step_generation_version`.

---

## 3. Architecture

### 3.1 Package `agents/antigravity`

It mirrors `agents/opencode`:

| File | Content |
|---|---|
| `spec.go`, `antigravity.go`, `paths.go` | Spec, stores, detection |
| `pb/` | The partial schema, decoder, encoder and rewriter (D2) |
| `store.go` | Snapshot reads and gated writes |
| `summary.go`, `preview.go`, `titles.go` | Listing, preview, rename |
| `live.go` | Presence probe (D5) |
| `capacity.go` | Gemini model table and usage |
| `move.go` | Bundle, PlanMove, Verify |
| `resume.go` | `agy -r` and the app link |
| `fork.go` | Copy under new ids |
| `hooks.go`, `integrate.go` | `hooks.json` entry |
| `reader.go`, `writer.go` | IR conversion |
| `sanitize.go` | Secret rules for Gemini keys (`AIza…`) |
| `testdata/` | Fixtures |

The agent id is `antigravity`, with the CLI alias `agy`. It registers in `agents/all`.

### 3.2 Stores and detection

- A store is `(geminiDir, appDir)`:
  - `geminiDir` is `~/.gemini`, or `HOPSESH_ANTIGRAVITY_GEMINI_DIR` for tests;
  - `appDir` is one of `antigravity-cli`, `antigravity`, `antigravity-ide`.
- **Installed** means `agy` was found on PATH or in `~/.local/bin`, or the desktop app was found.
- **Unsupported:** an `agy` older than 1.5 or an app older than 2.40 is "unsupported version".
  Newer versions are accepted (D9). A conversation whose format is not the known one (conversation
  DB `user_version` ≠ 1, a step with `step_format` ≠ 0, or a known field with another wire type)
  is listed with an "unsupported format" note and is read-only.

### 3.3 Reading safely

- **Local reads** use hopsesh's read-only SQL host on the `.db`:
  - SQLite's own WAL handling gives a consistent read without copying;
  - the host opens with `mode=ro`, never `immutable`, because the WAL is live;
  - the live DB is not written; SQLite may create its `-wal`/`-shm` sidecar files when none
    exist (reading a closed WAL-mode `.db` leaves an empty `-wal` and a 32 KB `-shm`). agy works
    with them, and hopsesh does not delete them: agy could open the DB meanwhile.
- **Snapshots for a move:** `VACUUM INTO` a file in hopsesh's staging folder. The snapshot is a
  single self-contained file without a WAL, and the live DB is not touched. *(As built in PR 3:
  every row of the seven tables is read in one read transaction, which is the same snapshot, into
  hopsesh's own conversation file; see Left by PR 3.)*
- **Remote:**
  - listing reads the remote summaries DB through the existing remote SQL tiers;
  - a move snapshots on the remote with `sqlite3 '.backup'`, else `python3 -I` using the sqlite3
    backup API, and then copies the snapshot.

### 3.4 Writing

All writes are gated:
1. The target id has no `.db` (otherwise it's a conflict, handled the way the core already handles
   one).
2. Its presence lock is not held (D5).

Then:
1. The `.db` is written to a temporary name in `conversations/`, then `fsync`ed and renamed. `agy`
   only picks up `*.db`. Files are written with mode 0600, as `agy` makes them.
2. `brain/` and the annotation are written before the `.db` appears, so `agy` never sees a
   conversation without its outputs.

Undo removes the three, guarded by the stamp (`max(steps.idx)`, file size, mtime). Nothing else in
the store is written.

### 3.5 Path rewrite (`pb.Rewrite`)

As built in PR 1 (`agents/antigravity/pb/rewrite.go`); moves use it from PR 3.

- **The partial schema** (`pb/schema.go`) is Go data: for each message hopsesh reads, the field
  numbers it knows, each with a kind: text, JSON text (a tool call's `arguments_json` and
  `original_arguments_json`), opaque (signatures, never changed), a number, or a message (of a
  message the schema knows, or of fields it does not). Field names are Antigravity's own, so the
  drift check can compare numbers and wire types with each release's descriptors.
- **Prefix-guided.** The rewriter gets the old paths in every form a field may hold them (the
  plain absolute path, its `file://` URI, its JSON-escaped form) and the new ones. Only a
  length-delimited field whose bytes contain an old form is looked at; every other byte, and every
  field without one, is copied as it is, so a message with nothing to map comes back byte for
  byte.
- **Known fields** are rewritten as what they are: text with the core's text rewriter, JSON with
  the core's JSON rewriter (passed in as functions, since a module cannot import the core), a
  message field by field. Opaque fields are never changed. A known field that arrives with another
  wire type than the schema's is `ErrFormat`, never guessed at.
- **Unknown fields** that hold an old path are read as a message when their bytes parse as one
  and rewriting its fields leaves no old path; else as text when they are valid UTF-8; otherwise
  the rewrite fails with the field's path (`gemini_coder.Step.#77`), and nothing is written. A
  group (wire types 3/4) that holds an old path fails too.
- **Lengths** are re-encoded on the way up for every field that changed.
- **Verification.** After the rewrite, every text field is read again: one that still holds an old
  path on path boundaries (once the new paths in it are set aside, for a folder moved into itself)
  fails the whole rewrite.
- The denormalized columns (`steps.metadata` and the others that duplicate parts of
  `step_payload`) are re-derived from the rewritten payload, never rewritten separately (PR 3).
- Tests: decode → encode is identical for every fixture (lengths in long varints, groups, packed
  lists, fixed fields, negative int32s included), and the decoder, readers and rewriter were run
  on the investigation's real blobs (not committed): each round-trips and rewrites without error.

---

## 4. Cross-agent conversion

**Reader (Antigravity → IR):**

| Antigravity step | IR |
|---|---|
| `USER_INPUT` | User message (the typed text, without Antigravity's wrapper) |
| `PLANNER_RESPONSE` | Assistant message. `thinking` → reasoning (kept only for same-vendor targets, as today); `tool_calls` → tool calls |
| `GENERIC` (every built-in tool in 1.5.30, file edits included), `RUN_COMMAND`, `VIEW_FILE`, `FILE_CHANGE`, `CODE_ACTION`, `WRITE_TO_FILE`, `MCP_TOOL` | Tool results. The full output comes from `brain/…/output.txt` when it is truncated in the DB |
| `CHECKPOINT`, `CONVERSATION_HISTORY`, `SYSTEM_MESSAGE`, `CONFIG`, `DIRECTORY_RULES`, `BRAIN_UPDATE` | Skipped, with a count in the projection |
| `INVOKE_SUBAGENT` | A subagent note with the child's final result |

**Writer (IR → Antigravity), D4:**
- It builds a new conversation from hopsesh's encoder:
  - `trajectory_meta` with source 17;
  - `trajectory_metadata_blob` with the target workspace and `default-cli-project`;
  - one `USER_INPUT` per user message;
  - one `PLANNER_RESPONSE` per assistant message, with tool calls and results rendered as text.
- `gen_metadata` and `executor_metadata` stay empty.
- If V5 fails, it falls back to the seeded new conversation.

---

## 5. Protection, rules and skills

- **The hook set:** `{gemini}/config/hooks.json` gets `"hopsesh": {"enabled": true,
  "SessionStart": [h], "PreInvocation": [h], "PreToolUse": [{"matcher": "*", "hooks": [h]}]}`,
  where `h` is `{"type": "command", "command": "<hopsesh> notice-hook --agent antigravity
  --profile '' --rules <rules file>", "timeout": 5}` (as built in PR 4).
  - The hopsesh hook command answers in Antigravity's protojson, through the hook protocol that
    PR 6 of OpenCode generalised.
  - A stale copy gets `deny` with the notice as its reason.
  - Allow-rules return `allow`; ask-rules return `force_ask` (V6: agy's `ask` defers to its own
    review, which let the command run).
- **Who it reaches:** the app reads the same `hooks.json`, so protection covers app conversations
  too.
- **Hook trust:** none. Antigravity has no approval step for global hooks; workspace hooks need a
  trusted workspace and are not used.
- **Skill:** no change; `~/.agents/skills/hopsesh` is already read. The skill template gains
  Antigravity examples.

---

## 6. Cross-cutting changes

- **Registry:** Spec, `specdata.go` binary data (`agy`, `Antigravity.app`), the icon, CLI aliases.
- **Rewrite core:** a hook for binary (protobuf) virtual files, so the move pipeline calls the
  module's rewriter for `.db` files instead of the text rewriter.
- **Capacity:** a Gemini window table, in `agents/antigravity/capacity.go`.
- **Presence:** process rules for `agy` and the app's `language_server --subclient_type hub`.
- **GUI:** agent colour token and chip, and the app awareness line.
- **Drift (D9):** a new `antigravity` target (and `antigravity-desktop`) in
  `internal/devtools/driftmanifest`, so the weekly drift workflow (`.github/workflows/drift.yml`,
  `ci/drift/probe.sh`) installs the latest `agy` on its runner and checks it:
  - `internal/devtools/agydrift` extracts the descriptors from that `agy` binary, in memory only,
    and fails when a field number, wire type or enum value in the partial schema no longer
    matches, or when the conversation DB schema (tables, columns, `user_version`) changed.
  - The stand-in `agy` is compared command by command with the real one (`--version` and
    `conversations list` on a fixture store under a scratch `--gemini_dir`; not `-r`, which can
    start a turn), as is done for OpenCode's stand-in.
  - A format snapshot (`snapshots/antigravity/`) records what the latest release produced, so the
    review sees what changed.
  - A failure goes into the drift issue (label `upstream-drift`) with the version that broke.
  - The nightly real-agent job also runs the resume checks (V1, V4, V5) against the latest `agy`
    when its secret is configured; without it, that part is skipped and says so. As built, the
    secret is a Gemini API key (`AGY_GEMINI_API_KEY`), which agy's docs offer for CI: agy then
    bills the key and never signs in.
  - **Installing `agy` on a runner (answered in PR 7):** `scripts/install-agy.sh` does what
    Google's installer (`antigravity.google/cli/install.sh`) does, without signing in and
    without its last step (`agy install`, shell profiles): the platform's manifest from Google's
    release server names the version, the build's URL in Google's public bucket and its
    SHA-512, which the script checks. A pinned version (1.5.30) is checked against hashes
    recorded in the script. Google publishes no signature.

---

## 7. Testing

### 7.1 Unit

- `pb` round-trip and rewrite on synthesized and scrubbed fixtures.
- Unknown-field preservation.
- Unsupported `step_format` and `user_version`.
- Summaries listing, and a `.db` missing from the summaries.
- Presence probe with a test-held `flock`.
- Hook JSON in both directions.
- `hooks.json` merge that keeps other sets.

### 7.2 Stand-in `agy`

`internal/testkit/fakeagy`:
- `--version`;
- `-r <id>`, which checks that the `.db` decodes and exits;
- `conversations list` over the files.

It is used by scenario txtars for list, preview, move, undo, fork and continue.

### 7.3 Sandbox verification (real `agy`, D8)

Every run uses `--gemini_dir=<scratchpad>/agy-sandbox/.gemini` and never `~/.gemini`. Each item
gates the PR named.

| # | Check | Gates |
|---|---|---|
| V1 | `agy -r` resumes a conversation from a copied `.db` alone, and from `.db` + `brain/` + annotation. **Passed** (1.5.30): a `VACUUM INTO` snapshot resumes under the same id | PR 3 |
| V2 | The USER_INPUT wrapper: how to recover the typed text. **Answered:** the typed text is in `user_response` and the items; the wrapper is only in the prompt sent to the model | PR 1 |
| V3 | A title in `annotations/<id>.pbtxt` shows in `agy`, before and after its summaries rebuild. **Partial:** only when `agy` builds the row; an existing row's title wins (§2.3) | PR 1 (rename), PR 3 |
| V4 | A rewritten conversation (paths moved to another folder) resumes, and the model sees the new folder. **Passed:** folder A appears in `step_payload`, `gen_metadata`, `executor_metadata` and `trajectory_metadata_blob`; rewritten, `agy` resumes in B and the model answers B. Not rewritten, it resumes but the model still answers A, so the rewrite is required. The DB also holds `file://` links into the source store's `brain/`, so the gemini dir is rewritten too. Of the copy columns only `steps.metadata` is set, byte-identical to Step field 5 | PR 3 |
| V5 | A synthesized text-only conversation resumes and the model answers. **Passed** (agy 1.5.30, sandbox `--gemini_dir`): the writer's conversation (2 prompts, 2 replies, one tool call as text, the briefing) was found, its summaries row rebuilt from it (title, preview, 6 steps), and `agy -r <id> -p "What did I ask you first? Answer in five words."` resumed it and answered "List files in this folder.", the first request in the history. Sign-in needs the real `HOME` (the keychain); only the gemini dir is the sandbox's | PR 5 |
| V6 | The hopsesh hook entry is called with the documented input; `deny` blocks; `allow` skips the prompt. **Passed** (1.5.30, 4 runs in `-p`): the input is as documented (plus `rootConversationId`, `lastUserInput`, `modelName`, `artifactDirectoryPath`; `invocationNum` is sent as 0); no output is accepted silently; `deny` refused a `run_command` and the model saw the reason; the notice from `PreInvocation` reached the model on a resumed conversation (`SessionStart` does not run on `agy -r`). `allow` ran the command with no prompt, but in `-p` an undecided command also runs, so the prompt it skips was not seen. `ask` let the command run (agy's review allowed it); `force_ask` refused it in `-p`, so ask rules answer `force_ask` | PR 4 |
| V7 | A second `--gemini_dir` keeps its own sign-in | PR 9 (optional) |
| V8 | `agy usage` prints no secrets. **Passed:** four tab-separated lines (model group, limit, percent left, reset time), no account details; it is a real start, though (§2.3) | PR 2 |
| V9 | An `antigravity://` link opens a given app conversation. **Failed** (app 2.40.0, read from the bundle, no link opened): the app registers `antigravity` (`CFBundleURLSchemes`) and hands links to its window, which knows `antigravity://oauth-success` (a sign-in's return), `antigravity://open?prompt=…&project=…` (the home, with a prompt drafted; behind a feature flag), `antigravity://teleport/ai_studio?…` (an AI Studio import) and `antigravity://customizations/marketplaces/…`, `antigravity://plugin(s)/<id>` (plugin pages). Its conversation route (`/c/<id>`) is internal; no link reaches it. So app conversations say "open it there". **To check by the user:** with the app installed, `open 'antigravity://open?prompt=hello'` opens its home with "hello" drafted, and `open 'antigravity://c/<an app conversation id>'` does not open that conversation | PR 7 |
| V10 | File-edit steps decode, and their paths rewrite. **Passed:** 1.5.30 records an edit as a `write_file` or `edit_file` tool call in a `PLANNER_RESPONSE`, then a `GENERIC` result step (fields 133, 140 with a `FileEdit` Any, and 147); no `FILE_CHANGE` step | PR 3 |

### 7.4 Manual checklist (before `Stable`)

1. List, preview and rename on this Mac.
2. Move a conversation to another machine and back.
3. Continue Claude → Antigravity and Antigravity → Codex.
4. Protection: open a moved-away copy and confirm a tool call is denied.
5. An app conversation is listed and opens in the app.
6. Undo of a move.

---

## 8. Delivery, risks, non-goals

**PR sequence.** Branches are `antigravity/…`, stacked, each with tests, and everything stays
`Experimental` until PR 8.

| PR | Content | Size (prod + tests) |
|---|---|---|
| 0 | This plan | doc |
| 1 | `pb` package (partial schema, decode, encode, rewrite, round-trip), read side: stores, detection, version gate, listing, preview, titles/rename, live probe, capacity; fixtures; registration as read-only | ~2.0k + 1.3k |
| 2 | Stand-in `agy`, testkit demohome, scenario txtars for list and preview; account probe (V8) | ~0.7k + 0.5k |
| 3 | Same-agent move: snapshot, bundle, rewrite, verify, gated write, undo, children, peer push; `cd`; fork | ~1.3k + 1.0k |
| 4 | `hooks.json` protection, allow/ask rules, notice; skill template examples | ~0.6k + 0.5k |
| 5 | Reader → IR and Writer (D4); continue in both directions; cloud hand-off through IR | ~1.1k + 0.9k |
| 6 | GUI, TUI and CLI surfaces; presence process rules; Playwright specs | ~0.5k + 0.6k |
| 7 | Desktop-app store and resume link (D1, V9); matrices; nightly real-agent job; drift target, `agydrift` and the latest-`agy` checks in CI (D9) | ~0.9k + 1.0k |
| 8 | Docs (`docs/antigravity.md`, README in 3 languages), plugin/skill, packaging, CHANGELOG | copy |
| 9 *(optional, D6)* | Profiles | ~0.6k + 0.4k |

**Risks:**
- **Format drift:** a closed, fast-moving format, and no upper version bound (D9). Mitigated by
  the format gate, CI's drift check against the latest `agy`, and refusing unknown step formats.
- **Resume of written conversations:** the stand-in cannot prove it; V1/V4/V5 and the nightly job
  can.
- **The model's view of a converted history:** D4's text rendering loses structure.
- **Google may add an import or export command.** If so, the writes in §3.4 move onto it.

**Non-goals in this round:**
- Antigravity's cloud (D11).
- Profiles (D6).
- Return into an existing conversation.
- Battle-mode (side-by-side) conversations, which are listed as one, with the winner's steps.
- Reading `implicit/*.pb`, which is not a conversation.

**Left by PR 1** (the read side, registered read only):
- **Moves.** `Bundle`, `PlanMove` and `Verify` return `ErrUnsupported`; there is no
  `Materializer`, so the shared `agenttest.Run` conformance suite is not run yet (the module's own
  tests cover listing, preview, rename, live, capacity, stamps, confinement and resume). Both come
  in PR 3, with the snapshot, the denormalized-column rebuild and a `RewriteKind` for pb.
- **The `agy` alias.** The CLI has no alias mechanism for agent ids yet (`ls.go` takes ids as
  they are), so `antigravity` is the only id; an alias needs a small CLI change (PR 6).
- **The app.** App and IDE conversations are listed (Kinds `app` and `ide`, hidden unless shown)
  and previewed, but not resumed: `ResumeOn` says to open them in Antigravity (V9, PR 7). The app
  is detected only on a Mac, from `Info.plist`.
- **Windows.** No `agy` path candidate for Windows is known, and the open-handle check (D5) is not
  built there: `LockOpeners` returns `ErrUnsupported` and the momentary probe is used.
- **Live detection** uses the new SDK interface `LockOpeners` (`/proc/locks` on Linux, `lsof`
  elsewhere, locally and over SSH): no lock is taken where it works. Which process holds a
  presence lock (agy, or its language server) is not told apart; an app-store conversation is
  marked `App`.
- **Titles.** The order is: the annotation's title (the person's: `custom`), then the summaries
  cache's when it differs from its preview (`generated`), then the first prompt (`prompt`). V3
  (that `agy` shows an annotation title) is not yet checked in the sandbox; rename writes the
  annotation only while no program has the conversation open, and never for an unsupported format.
- **V2 (the prompt wrapper)** was checked on the investigation's conversation: a USER_INPUT
  step's `user_response` and `items[].text` hold the prompt as typed; the `<USER_REQUEST>` wrapper
  and its notes are only in the prompts sent to the model (`gen_metadata`). Previews and titles
  strip the wrapper when a step has it anyway.
- **Format gate.** Each conversation's `user_version` is read through the new SQL pragma
  allowance (`SELECT user_version FROM pragma_user_version()`; only `user_version`, never set),
  with `step_format` and the schema's wire types. An unsupported conversation is listed from the
  summaries cache with a `Listing.Errors` note. A summaries cache whose `user_version` is not 3 is
  ignored (every conversation is then read from its own database).
- **Listing cost.** A conversation's database is read only when its files or its summaries row
  change (the listing cache keys on the `.db` and `-wal` sizes and times from the folder listing,
  the annotation and the row). A conversation missing from the summaries cache, or in an
  unsupported format, is read on every listing; on a remote machine that is one SQL call each.
- **Capacity** comes from the newest `gen_metadata` row's own context-window numbers, else a
  small model table (`gemini-` 1M, `claude-` 200k, `gpt-oss` 131k), else the fallback window.
- **Drift targets.** The drift manifest requires every module to be watched, so PR 1 adds
  minimal `antigravity` and `antigravity-desktop` targets (docs, the releases JSON for the latest
  versions, the formats read, the 1.5.0 and 2.40.0 floors). Help probes, the partial schema's
  descriptor comparison and the latest-`agy` checks remain PR 7's. The tested version comes from
  `agents/antigravity/testdata/1.5.30/`, which holds the table definitions `agy` 1.5.30 creates
  (no rows); the tests build every conversation on them.
- **Not read yet:** annotations' archived and pinned state, `brain/`, battle-mode infos,
  `executor_metadata`, and the account (PR 2, V8).

**Left by PR 2** (the stand-in `agy`, the demo home and the scenarios):
- **The stand-in** is `internal/testkit/fakeagy` (`fakeagent.Agy()`; the fakeagent program as
  `agy`; in the test bundle, with `FAKE_AGY_VERSION` and `FAKE_AGY_HOLD`). It plays agy 1.5.30
  on the gemini folder (`--gemini_dir`/`--gemini-dir`, else `$HOME/.gemini`): `--version`
  prints the version alone; `-r`/`--conversation`/`--resume <id>` (with `-p`/`--print`/
  `--prompt` and `--output-format` accepted) checks that agy's own store has the `.db` and
  that it reads (database version 1, step format 0, and pb's `Check` of every step, its
  metadata, the trajectory and each generation), prints one line and runs no turn, or exits 1
  with `conversation "<id>" not found`; `conversations list [--limit] [--sort size|age]`
  prints `Saved conversations: N (total X)`, a blank line and the `ID SIZE MODIFIED STATUS
  TITLE` table of agy's store (subagents' too; the title from `conversation_summaries.db`,
  else `(untitled)`), or `No saved conversations found.`. `FAKE_AGY_HOLD=<file>` makes `-r`
  hold the presence lock (flock; `LockFileEx` on Windows) until that file is removed, as agy
  does while a conversation is open. Anything else exits 2, saying it is not implemented.
  Taken from agy's help and its binary's strings, not yet from runs: the table's exact
  spacing, its size and time formats and status words, whether subagents' conversations are
  listed, how a bad `--sort` exits, and what `-r` prints when it succeeds (the stand-in's own
  line).
- **The differential check** is `TestRealAgyMatchesStandIn` (`internal/e2e/realagy_test.go`),
  run only with `HOPSESH_REAL_AGENTS=1`, like OpenCode's. Each side gets a scratch home and
  `--gemini_dir`, and only `--version` and `conversations list` run (no `-r`: with an existing
  conversation it would start a turn). It has not been run yet: the nightly job does not
  install agy until PR 7.
- **Fixtures.** `fakeagy.Write` makes conversations from Go values (made-up text and folders,
  steps built with `pb.Builder`, in the tables of `agents/antigravity/testdata/1.5.30`, which
  the package embeds as copies a test keeps equal): agy's, the app's or the IDE's store, a
  subagent's, one missing from the summaries cache, one with a person's title (annotation),
  one in another step format. `fakeagy.Demo` writes the demo conversations, and `DemoHome` now
  has them (`testkit.DemoAntigravity`: two listed, one subagent counted, one app conversation
  hidden). The browser specs run on `DemoHomeWithoutAntigravity` until PR 6 covers Antigravity
  in the window. The module's own tests keep their builders on the fake host.
- **Scenarios.** `antigravity-list.txtar` lists (agy's and the app's stores, the subagent
  counted, the newer format listed with its note), shows, previews, renames through the
  annotation (and refuses the newer format), and resumes with `hopsesh open --here`, which
  runs `agy -r <id>`; the app's conversation is listed once its kind is turned on, and is not
  opened by agy. `antigravity-live.txtar` holds the presence lock with the stand-in: the
  conversation is live, rename and a second `agy` are refused, and after it closes the rename
  goes through. It is skipped on Windows, where the open-handle check is not built. The
  harness registers `agy` beside the other stand-ins and fails a script whose PATH does not
  start with them, so an `agy` in `~/.local/bin` is never the one run; the scripts check that
  the stand-in answered `--version`. New script commands: `agy-conv` and `wait-file`.
- **Not in this PR:** the account probe (V8: that `agy usage` prints no secrets, to be checked in
  the sandbox first) is left for a later PR, and "Not read yet" above still lists the account.
  Scenarios for move, undo, fork and continue (§7.2) come with PRs 3 and 5. `hopsesh show`
  prints no agy version for a conversation, since a conversation does not record one.

**Left by PR 3** (same-agent move, undo, children, peer push, fork; `cd` refused):
- **The snapshot is a read transaction, not `VACUUM INTO`.** The module reads every row of the
  seven tables of agy 1.5.30 (after checking their columns, the database version, the step format
  and pb's check of every step, the trajectory and each generation) in one `Batch`, which is one
  read transaction and so one snapshot, into a conversation file of hopsesh's own
  (`{gemini}/hopsesh/antigravity/sessions/<id>.jsonl`: a header, then one JSON line per row;
  blobs base64). Nothing is written on the source, remote machines need no `.backup` tier (the
  existing remote SQL readers serve it), and a peer's package carries the file. `SQLTables` adds
  `executor_metadata` and `battle_mode_infos`. One conversation is read whole within the SQL
  reader's 128 MB budget: a larger one is refused (`ErrTooLarge`).
- **New SDK contracts** (optional, the smallest that did it): `RewriteModule`, a `RewriteKind`
  whose files the module rewrites itself (`FileRewriter.RewriteFile`, given the core's text and
  JSON rewriters and its secret scan and redaction as a `TextRewriter`); and `SQLMaker` (`MakeDB`, `RemoveDB`) on the Host's SQL,
  implemented on this machine only (`internal/core/host/sql_make.go`: a temporary file beside the
  `.db`, the schema and rows in one transaction under an authorizer that allows only creating
  tables and indexes, inserting and `user_version`; synced, mode 0600, then hard-linked to the
  `.db` so an existing one is never replaced; `RemoveDB` takes `-wal`, `-shm` and `-journal`
  too). The confined Host forwards both, for the module's `SQLFiles` only; elsewhere they are
  `ErrUnsupported`, so a move *to* a remote machine is not possible (moves install on this
  machine anyway). The journal gained `OpenSessions`: undo leaves a session it made, and the
  files placed with it, while the agent has it open (both `SideSessions` and the app's undo ask
  the module's `LiveDetector`; the activity list does not). The core now saves and passes no
  start prompt to a resume command that does not end with it (`agy -r` takes none).
- **The write.** The core places the conversation files, the annotation and the `brain/` files
  (journaled, mode 0600); then `AfterInstall` (a `VendorInstaller`) makes each `.db` from its
  file, subagents first, only where no `.db` of that id is and no program holds its presence lock
  (`Unknown` counts as held). The `.db` is in rollback-journal mode; agy switches it to WAL. An
  existing `.db` with the same rows is left (a recovery); with other rows it is `ErrDiverged`.
  The summaries cache, `history.jsonl` and `cache/last_conversations.json` are never written.
- **Rewrite.** Paths in every form (plain, `file://` percent-encoded, JSON-escaped; the move's
  mappings include the gemini folder, so links into `brain/` follow) are rewritten in every blob:
  `step_payload` with the schema; `metadata`, `error_details`, `permissions` and `task_details`
  taken again from the rewritten step's fields 5, 31, 133 and 148 when they were those fields'
  bytes (else rewritten on their own); `render_info`, `executor_metadata`, `parent_references`
  and `battle_mode_infos` with a new `pb.RewriteUnknown`; generations and the trajectory with the
  schema. NULL stays NULL, and `gen_metadata.size` is kept. A project whose
  `config/projects/<id>.json` is not on the target becomes `default-cli-project` (a stated loss
  in the preview); `config/projects` is never written. `brain/` text files are rewritten as text
  (`.jsonl` as JSON), binary ones copied as they are; subagents' git worktrees
  (`.system_generated/worktrees`) do not move.
- **Secrets.** The core does not scan or redact a `RewriteModule` file itself (its blobs are
  base64 in the conversation file); the module hands it the text instead, through
  `TextRewriter.Secrets` (counts the likely secrets into the move's result, as for other agents,
  and returns the text masked under `--redact`) and `HasSecrets`. A new `pb.Secrets` walks every
  blob after the path rewrite: every known string and JSON field (a JSON field whole, checked to
  stay valid JSON), and unknown fields read as a message when a field of theirs holds the secret,
  else as UTF-8 text. Bytes it cannot re-encode (an opaque signature, a group, binary bytes, a
  binary `brain/` file) are counted but must come back unchanged: under `--redact` a secret in
  them fails the move ("cannot redact") rather than being left. A redacted blob is read again and
  must hold none. Every other text column, the annotation (its title is often the first prompt)
  and the `brain/` text and JSON-lines files go through `Secrets` too; the copied step columns are
  taken again from the redacted step, so each secret is counted once. The count shows in the
  result as for Claude and Codex (`N likely secret(s) found (not redacted)` / `redacted`); the
  preview does not scan, for any agent.
- **A copy kept beside the original** (`--keep-both`, a fork) gets the id the core mints (a UUID
  v4, `SessionIDMinter`), and each subagent's conversation an id derived from the new id and its
  own (so a recovery derives the same); every occurrence of an old id in the rows, the files and
  the paths changes. agy's trajectory ids (its own UUIDs, in `trajectory_meta.trajectory_id` and
  the steps' field 147) change too: each to a UUID made from the copy's id and the old one. The
  root's conversation file lists its family's trajectory ids (`trajectories`); PlanMove places
  the conversation files first, so rewriting the root's tells the module the ids to rename in
  every blob, `trajectory_meta` and the `brain/` text and the annotation (a copy's other file
  rewritten before it fails). An id of another subagent mentioned in a `brain/` text file is renamed only when
  that file is the root's or the subagent's own.
- **A minimal Reader.** The core records lineage only through a module's `Reader`, so PR 3 adds
  the start of PR 5's: prompts and replies, each anchored to its step (`step:<idx>`), read from
  the `.db` or from the conversation file (a staged copy, a peer's package). Tool calls, results
  and reasoning are not lifted, so Antigravity is now a conversion source (`CapRead`) with text
  only, until PR 5.
- **`cd` is refused** with the hint `agy -r <id> --add-dir <dir>` (`DirChanger` whose plan only
  blocks; `InSession` is ""). `pull --to <dir>` on the same machine is a folder change and is
  refused the same way. Rewriting the workspace of an idle conversation in place (a new `.db`
  under the same id, the old one set aside) is possible with the pieces above but was left out:
  agy's list cache keeps the old folder until it is rebuilt.
- **App and IDE conversations** move into the same store on the target; resuming them stays
  refused (PR 7).
- **Tests:** the module's unit tests (every blob column and the derived columns, NULLs, `brain/`
  text, JSON and binary files, the 0600 mode, the project fallback, keep-both ids, a placed
  bundle with no SQL, the stamp- and live-guarded `Delete`, `AfterInstall`'s refusals) and the
  shared `agenttest.Run` suite (now run for Antigravity); `MakeDB`/`RemoveDB` against real files;
  `internal/e2e/agymove_test.go` (two machines: move, the stand-in `agy -r` on the result, undo
  refused while the stand-in holds the conversation open, undo after use refused unless forced,
  keep-both, a fork into another folder with no old id or trajectory id left, a peer's package,
  and a likely secret in a prompt, a tool's output and a `brain/` file reported, and with
  `--redact` masked in the steps, which still check, and the file); `antigravity-cd.txtar`
  (the refused `cd` and `pull --to`). The scenarios have one machine, so moves are tested in Go.
- **Checked on a real agy 1.5.30** (a sandbox run of the first PR 3 commit): a move, resuming it
  from a new folder, and a fork open and work. That run found a fork kept the original's
  trajectory ids (now renamed, above) and that reading a closed source `.db` leaves `-wal`/`-shm`
  sidecars (§3.3; left as they are).
- **Not checked on a real agy yet:** that it lists a moved conversation before its summaries
  cache has a row in every case, and the trajectory-id renaming above.

**Left by PR 4** (`hooks.json` protection, allow/ask rules, notice; skill examples):
- **The set.** hopsesh owns the one key `hopsesh` in `{gemini}/config/hooks.json` (D7), the file
  agy and the app share. Install replaces that key and leaves every other key as it was, written
  back indented by two spaces; a remove takes the key out only when it is exactly hopsesh's (as
  for Claude Code and Codex). The edit goes through the same lock and atomic write as the other
  agents' hook files (no change, no write) (`HookFile` gained `Dir`, a folder under the root, so `config/` is
  made when missing). A user's `"enabled": false` is kept on install and reported as off
  (`DisabledReason`, `HookDisabled`). Trust is `HookTrusted` when the set is on: Antigravity runs
  its hooks without an approval step. Not offered on Windows yet (the command is run by `sh -c`)
  or below agy 1.5.27, the first that applies `deny`/`ask` to every tool (`hookFloor`); an
  app-only install, with no `agy` to report a version, is not offered either.
- **Events.** `SessionStart` (a new conversation) and `PreInvocation` with `invocationNum` 0 (a
  turn's first model call; later calls are not answered, to keep the hook off every model call)
  get the notice as a system message (`injectSteps`), which stays in the conversation. A blocked
  conversation's message adds that every tool call is refused. Subagents get no notice; their
  tool calls are judged by `rootConversationId`. `PreToolUse` on a blocked conversation answers
  `deny` with the notice as reason; otherwise, for `run_command` only, the rules decide. The
  turn is not ended (`terminationBehavior` is not used) and `metadata.user_markdown` is not used.
  Anything else gets no output, which agy reads as no decision (an empty JSON object would be
  `allow`).
- **Rules.** `skill install --add-rules` writes `{gemini}/hopsesh/antigravity/rules.json`
  (`agent.RulesFile`: format, bin, allow and ask prefixes), which the hook reads through
  `--rules`. `Rules.Decide`: `force_ask` when any segment of the command (split at `&&`, `||`,
  `|`, `;`, `&`, newlines, backquotes, `$(`) is the bin with an ask prefix; `allow` only when the
  whole command is the bin with an allow prefix and has no shell syntax; else no answer. The
  `notice-hook` command took `PreToolUse` (with `Tool` and `Command`) and `--rules`; Claude's,
  Codex's and OpenCode's decoders refuse it.
- **Skill.** The templates say how a blocked Antigravity conversation behaves, that
  `$ANTIGRAVITY_ROOT_CONVERSATION_ID` names it (V6 saw it in `run_command`'s environment, with
  `ANTIGRAVITY_CONVERSATION_ID`), where its hook is, that its rules work through the hook, and
  that `cd` says how to carry on with agy itself (the skill may name only hopsesh's flags). The plugin's copy of the skill is regenerated at
  release (PR 8).
- **Tests:** `agents/antigravity` unit tests (the file edit, off and unreadable sets, versions,
  the JSON), `TestNoticeHookAntigravityProtocol`, `TestRulesDecide`,
  `antigravity-protection.txtar` (install beside another set, rules, block, unblock, remove) and
  `skill.txtar`.
- **Drift:** the `antigravity` target declares the 1.5.27 floor (`agents/antigravity/hooks.go`).
- **Not done:** the interactive prompt `force_ask` shows was not seen (the sandbox runs are `-p`); the app was not
  checked to read the same `hooks.json`.

**Left by PR 5** (Reader → IR, Writer, continue both ways, hand-off through IR):
- **Reader.** `projection.go` lifts every step (§4): a prompt (the typed text), a reply's
  `thinking` (reasoning), its text and each tool call; each tool step's result (`GENERIC` from
  `CortexStepGeneric.result.result`, `RUN_COMMAND` from `combined_output`, else stdout and
  stderr, with its exit code, `VIEW_FILE`, `FILE_CHANGE`, `CODE_ACTION`, `write_to_file` by its
  field, `MCP_TOOL` with its own call); `INVOKE_SUBAGENT` as the call and, as its result, the last
  reply of each subagent's conversation (read like the parent: the `.db`, else the conversation
  file beside the root's), or a note that it could not be read. A result's call is the one in its
  step's metadata; a step whose call no reply carried gets a call node of its own first. A step
  with `status` ERROR, or a command's non-zero exit (from its exit code, else agy's "Command exited
  with code N." text), is a failed result; an error step's `CortexErrorDetails` is put before its
  output. The whole output is read from `brain/<id>/.system_generated/steps/<n>/output.txt` (its
  `full_output_uri`, only inside the conversation's own `brain/` folder, up to 1 MiB, UTF-8) when
  longer than the database's. Tools are understood by agy's names (`toolKind`) and arguments
  (`CommandLine`, `Path`, `Content`, `Target`/`Replacement`, `Query`, `Url`, `Prompt`; other
  spellings too). Every node is anchored to its step (`step:<idx>`, with `/thinking`,
  `/call/<n>`, `/call`), and the cursor still counts steps. The model comes from the newest
  `gen_metadata`. The schema (`pb/schema.go`) gained the tool steps' messages (field numbers by
  hand, from the descriptor), so `pb.Check` and the rewrite know them.
- **Skipped steps are counted, not reported.** `CHECKPOINT` (its session summary too),
  `CONVERSATION_HISTORY`, `SYSTEM_MESSAGE`, `CONFIG`, `DIRECTORY_RULES`, `BRAIN_UPDATE` and any
  other type (`ERROR_MESSAGE` and `FINISH` among them) are counted by kind in the projection; the
  IR has no field for the counts, so they do not reach a preview yet.
- **Writer.** A new conversation only (`WriteNew`; an append is `ErrUnsupported`, so a return to a
  conversation continued here before starts a new one), under the core's id when it is a UUID,
  else one derived from the operation's, so `RecoverWrite` finds it. The module writes its own
  conversation file and annotation (the title), then makes the database with `AfterInstall`
  (refused where agy has the id open or a database exists). Rows: `trajectory_meta` (a
  trajectory id derived from the conversation's, type 4, source 17), the trajectory (the folder's
  `file://` URI and branch, the created time, `root_conversation_id`, `default-cli-project`), and
  one done step (format 0) per prompt (`user_response` and one item) or reply (`response` and
  `modified_response`), its time and source in its metadata, which is copied to the `metadata`
  column. No `gen_metadata`, `executor_metadata` or thought signature. The core renders tool calls
  and results as text (`Profile.NativeReplay` false), adds the briefing and the import notice, and
  redacts under `--redact`. Items with no time take the one before, so steps never go back in
  time. The result's projection maps each step to its item, so hopsesh's notices do not come back
  on a return. Undo deletes the conversation at the stamp the write left (refused after use).
- **Hand-off** needed nothing new: the Reader makes Antigravity a source for the cloud drivers.
- **Fixtures** put a `GENERIC` step's output where 1.5.30 does (field 140.2.1) and give tool calls
  ids unique in the conversation; `pb_test`'s unknown-field case moved to a field the schema does
  not declare. The Spec's tool list names `write_file` (V10).
- **Tests:** the reader over every step kind (`convert_test.go`: results, the whole output from
  `brain/`, failures, an MCP tool, a subagent's answer and a missing subagent, skipped counts,
  reading on from a cursor), the writer (rows, read back, recovery, refusals) and the shared suite;
  `internal/e2e/agycontinue_test.go` (Claude Code → Antigravity and back with a redacted key, the
  stand-in `agy -r` on the result; undo, and undo after use; Codex and OpenCode → Antigravity;
  Antigravity → Claude Code, Codex and OpenCode; a hand-off of the demo conversation to Claude Code
  cloud).
- **V5 passed** (§7.3) after this PR's builder handed it over: a signed-in run (real `HOME`,
  sandbox `--gemini_dir`) resumed the written conversation and answered from its history. So the
  text-only writer ships (D4), and the fallback (a seeded conversation started with `agy -i`) is
  not needed.

**Left by PR 6** (the window, the TUI and the CLI; presence; the browser specs):
- **The `agy` alias.** `agent.Spec` gained `Aliases` (Antigravity declares `agy`, its command's
  name). The registry refuses an alias that is not a valid name, that two modules declare, or
  that is another module's id, and `Registry.Resolve` turns an alias into its id. The CLI
  resolves every agent name a person types: `--in` (pull, push, a cloud's pull, a hop's `--in`),
  `ls --agent`, `terminals run --agent`, `accounts add|register <agent>` and `notices
  --agent`. The ids in help texts and in `hopsesh agents --json` (which now lists `aliases`)
  are unchanged; a session ref (`antigravity/<id>`) and the client API take the id only.
- **The window.** Antigravity has its own colour (`--antigravity`, a berry: `#7c2357` on
  `#f7e3ee` in the light theme, `#eea7cf` on `#3b1f2e` in the dark one; each over 7:1, and apart
  from the other agents' and from Moved's indigo), its chip and its preview label; the mark is
  the module's `icon.svg`. Sessions lists, the Agent filter and grouping, the continue-in
  menus, the TUI's agent picker and its rows needed nothing new: they come from the modules.
  New and generic: a session's kinds reach the window (`EntryDTO.Kinds`), so an app
  conversation, once Settings › Agents shows them, has an `app` chip and "Antigravity app
  conversation" in its details (Codex's voice and Work threads and OpenCode's archived
  sessions show theirs the same way); Settings › Agents names a kind that starts with its
  agent's name as it is ("Show Antigravity app conversations"); and every agent whose desktop
  app was found says so there ("Desktop app installed on this Mac: Antigravity 2.40.0",
  `AgentDTO.App`). Antigravity declares no `agent.Desktop`: its app reads "Antigravity app" in
  presence places and "Antigravity desktop" in the protection card, and nothing treats it as a
  shared app hopsesh must not quit, since hopsesh never stops it anyway.
- **Protection in Settings.** The hook's state comes from PR 4's `HookTrust`. An agent that
  runs hooks with no approval step (no `HookApprover`, not a plugin) reads "Installed ·
  Antigravity runs it without asking", not "trusted by the agent".
- **Resuming an app conversation** still refuses (V9, PR 7): the window shows the module's
  "this conversation is the Antigravity app's: open it there".
- **Presence.** `presence.go` knows the app's processes, "Antigravity" and "Antigravity
  Helper (…)" (cut to 16 bytes by macOS), as `antigravity-app`. The language server the app
  starts is its child, so a program it runs walks up to the app without a rule of its own; agy,
  which has its conversations open in-process, is a terminal's. The module's `Live` marks a
  presence lock's holder as the app's when it is in the app's or the IDE's store, or when the
  process is the app's by name or by its arguments (`language_server` with `--subclient_type
  hub` or `--app_data_dir antigravity`, or run from inside `Antigravity.app/Contents/`), read
  through `ProcCommands`. A drift format, `antigravity-desktop-process`, watches those names.
  Not done: Windows and Linux names for the app (it is detected on a Mac only), and telling an
  IDE's language server apart from the app's.
- **The browser specs** run on the full demo home again (`DemoHomeWithoutAntigravity` is
  gone): the webtest program plays `agy` too, first on PATH, as do the real-window tests'
  stand-ins. `?antigravity=app` puts the app's `Info.plist` (2.40.0) in the demo home's
  `~/Applications`. New: `antigravity.spec.ts` (listing with sizes in messages, the subagent
  counted, the preview and its colour in both themes, the Agent filter, continuing in and out
  and undo, the app's conversations and their kind, the protection hook offered and installed,
  the desktop app line on a Mac). The specs that count sessions or name agents were updated for
  the two new rows.
- **Client API docs:** the `agent` values gain `"antigravity"` (the id; not `agy`).
- **Not in this PR:** the TUI and the window have no Antigravity-specific copy for a moved
  original's tool calls being refused (the notice says it); the app's own `antigravity://`
  link and the matrices are PR 7's.

**Left by PR 7** (the app's link, `agydrift`, agy on CI runners, the nightly job, the matrices):
- **The app's link (V9).** Read from the app 2.40.0's bundle (its `Info.plist`, `app.asar` and
  the window's code in the language server), with no link opened: none of its
  `antigravity://` links opens a given conversation (§7.3). Resuming an app or IDE conversation
  keeps refusing, now saying why ("the app has no link that opens a conversation"); the words
  the window and the specs match are unchanged. A drift format, `antigravity-desktop-link`,
  watches the scheme and the docs for a link that does.
- **`agydrift`** (`internal/devtools/agydrift`) finds the `FileDescriptorProto`s Go's protobuf
  embeds in the agy binary (by their `.proto` names, parsed back to the longest that decodes),
  in memory, and compares hopsesh's partial schema with them: each message, field number, wire
  kind, message type and repeated label, and the enum values in the new `pb.Enums()` (step
  types, statuses and sources, a conversation's trajectory type and source, the summaries'
  run statuses, which hopsesh reads by name). The module's own constants (the writer's
  source, statuses and trajectory type, the reader's error status) now come from `pb`, so the
  check covers them. A renamed field or value is a note, a changed number or kind a mismatch.
  The databases: the binary's `CREATE TABLE` statements (seven tables) and gorm column tags
  (`steps`, `conversation_summaries`, which have no statement) against the testdata schema;
  for the tag-only tables only a column's name, `NOT NULL` and default are compared, not its
  type. `user_version` is not in the binary's data and is a note (the format gate refuses
  another). Against the local agy 1.5.30: everything matches (416 descriptor files, 184
  schema facts, 51 database facts, the 2 notes). Tested on made-up descriptors built with
  `descriptorpb`; no descriptor or report is committed.
- **agy on CI runners** (`scripts/install-agy.sh`, §6): Linux (x64, arm64, x64 with musl) and macOS.
  The latest is checked against the SHA-512 in Google's manifest and must come from Google's
  public bucket; 1.5.30 is pinned with its hashes. Google offers no signature, and agy has no
  documented switch for its background self-update, so a run may leave a newer agy behind
  (CI's runners are thrown away). The Windows build (`windows_amd64`, an `.exe`) is not
  installed: the stand-in comparison is POSIX-only.
- **Drift.** The `antigravity` target gained `installer`, help probes and relied-on flags, the
  stand-in comparison (`TestRealAgyMatchesStandIn`) and `watch.checks` (agydrift with
  `-snapshots`), all hopsesh-only in the manifest schema. The probe runs checks after the
  tests, puts a mismatch's report into `probe.md`, and diffs the tests' and checks' snapshots
  against last week's together (docs/drift.md).
- **Nightly.** On Linux and macOS the real-agent job installs the latest agy, checks that
  hopsesh reads its version, and runs the stand-in comparison and agydrift. The model-turn
  checks (`internal/e2e/realagyturn_test.go`: a moved conversation resumes in its new folder,
  V1 and V4; a conversation hopsesh wrote answers from its history, V5) run only with the
  secret `AGY_GEMINI_API_KEY`, never on pull requests, and skip saying so without it. None of
  these has run against a real agy yet (here they ran only as skips): the first nightly with
  the steps is their first run, and the turn checks' first run waits for the secret.
- **The matrices.** The scenario matrix covers Antigravity through the agy stand-in, with five
  pairs: itself, and to and from Claude and Codex. That takes pairwise from 98 to 126 rows and
  triples from 487 to 631 (the nightly's triples now run in four shards, and the lineage
  routes, 144 with Antigravity, get 60 minutes). PR runs still leave Antigravity out, as they
  do OpenCode; the nightly, mesh and release runs include it. OpenCode ↔ Antigravity is tested
  in Go (the lineage and context tests) rather than in the matrix. Cloud ops and worktree rows
  from an Antigravity source are left out because it has no cloud.
- **A fix the matrix found.** A closed Antigravity conversation on a remote Mac could not be
  read: macOS's sqlite3 shell (3.54) cannot open a WAL database read only once its side files
  are gone, and the module has no program of its own to fall back to. The remote SQL reader now
  tries python3 again when the shell fails so and python3 is there (unit-tested; the first
  nightly macOS matrix and mesh runs are its first real test).
- **Still open:** a conversation hopsesh writes into Antigravity lists a blank last prompt, and
  the compaction summary is not carried out of Antigravity (the context tests allow both).

**Left by PR 8** (docs, READMEs, skill, plugin, packaging, CHANGELOG):
- **Written.** A user page, [antigravity.md](antigravity.md): what is needed and set-up, what
  "experimental" means, listing (the app's kind, live state, rename and its limit), moves,
  undo, continuing both ways, resuming with `agy -r`, the refused `cd` and its `--add-dir`
  hint, protection through the `hooks.json` set and the approval rules (`force_ask`), where
  hopsesh keeps its own files, troubleshooting, what does not carry, limits, and what hopsesh
  never touches. The three READMEs gain an "Antigravity (experimental)" section, the nav
  link, `--in agy` and Antigravity wherever OpenCode is named (the round trip, `cd`, clouds,
  the skill, how it works, the FAQ, the trademark line). `CONTRIBUTING.md` (the stand-in
  `agy` in the matrix, the real-agy tests, the module as a template), `SECURITY.md`,
  `docs/design.md` (the capability table's Antigravity column, the module list, the skill,
  testing, status), `docs/accounts.md`, `docs/machines.md`, `docs/session-discovery.md` and
  `docs/context-safety.md` name Antigravity. The skill template says that an `append` into
  Antigravity becomes `new`, as into OpenCode. The plugin and marketplace descriptions and
  keywords, the Linux packages', Homebrew's and Scoop's descriptions, the Windows installer's
  welcome text, the macOS local-network reason and copyright line, and the release notes'
  footer name Antigravity or Google. `CHANGELOG.md` has Antigravity (#184–#193), the kinds
  in the window, the desktop app line, the `agy` alias, the SDK contracts, undo leaving an
  open session, the resume command that takes no prompt, and the remote python3 retry under
  Unreleased.
- **Every claim was checked against the code** (the module's errors and warnings, the
  scenarios and the plan's notes); nothing here was run against a real agy or app.
- **The plugin's skill** (`plugin/skills/hopsesh`) stays 0.9.1's until the release:
  `scripts/update-plugin.sh` renders it for the newest release in the CHANGELOG, so the
  release that ships Antigravity regenerates it (RELEASING step 1). The template already has
  PR 4's Antigravity examples, and the manifests' descriptions name Antigravity.
- **The demo and the recordings.** `demo/` has no `agy`, so the README's GIFs and screenshots
  show Claude Code and Codex only, and their alt texts say so. `testkit.DemoHome` already has
  Antigravity conversations for a re-recording.
- **Design records** (as for OpenCode, the older designs made for Claude Code and Codex) are
  not rewritten; `antigravity.md` and this plan cover Antigravity. `antigravity.md` is in
  English only; the Japanese and Chinese READMEs link to it.
- **Out of the repository:** winget's description (its manifests in microsoft/winget-pkgs),
  the codonic.dev product page, and the `launch/` texts.
- **Still unchecked** (the user page says so for the first two): an app conversation on a
  real app (the manual checklist's item 5), that the app reads the same `hooks.json`, and the
  interactive prompt `force_ask` shows. The nightly job's agy steps run for the first time after this
  stack merges.
