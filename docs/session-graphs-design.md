# Design: First-Class Session Graphs (Sub-Sessions, Subagents, Forks & Round-Trips)

**Status:** Approved plan, starting implementation on `session-graphs` off `main` (`7753edf`).

This document records the architecture, empirical Phase 0 findings, and delivery plan for transferring, converting, continuing, and round-tripping **session graphs** (parent sessions together with their spawned sub-sessions, in-session subagents, teammates, and user forks) across **Claude Code**, **Google Antigravity**, **OpenAI Codex**, and **OpenCode**.

---

## §0. Approved Decisions (D1–D8)

| # | Decision | Choice |
|---|---|---|
| D1 | **Default transfer scope** | Include child sub-sessions (side-sessions + subagents + teammates) by default (`--with-children`, opt out with `--root-only`). Forks are opt-in (`--with-forks`). |
| D2 | **Claude Desktop side-sessions → Antigravity** | Land each side-session/subagent as a **native Antigravity child conversation** (`parent_conversation_id`, `root_conversation_id`, `nesting_depth`, `subagent_spec` + `brain/<parent>/.system_generated/subagents/<child>.json`), preserving its own `CWD`/worktree and `AddedDirs`. Land user forks (`--with-forks`) as linked **top-level** Antigravity conversations (`parent_conversation_id: ""`) referenced in the root's roster so they don't clutter `manage_subagents`. |
| D3 | **Claude Desktop private files (`claude-code-sessions/`)** | **Read-only discovery only** (never write them). On return (`Antigravity → Claude`), existing side-sessions receive incremental deltas via `PortableAppend` on their existing `<proj>/<cliSid>.jsonl` (so Desktop keeps them nested natively). Brand-new subagents created in Antigravity land as native `<proj>/<root>/subagents/agent-<id>.{jsonl,meta.json}` (or standalone worktree sessions when on a separate worktree). |
| D4 | **Recursive depth** | Full recursive `SessionGraph` (`depth >= 2`), skipping `model-calls/` and empty transcripts, each node converted with its own context budget and preserved archive. |
| D5 | **Shared side-session notes** | Read `~/Library/Application Support/Claude/side-session-notes/<local-id>/` read-only and write copies into target `{root}/hopsesh/.../notes/<root-id>/`, naming them in the root & child briefings. |
| D6 | **Live children** | Fail fast by default naming any live child session; `--skip-live` transfers idle nodes and skips live ones. The command line has no `--fork` (pull and push dropped it); only a client's fork option snapshots all without blocking originals. |
| D6a | **Missing child working directory** | `plan` checks each child's working directory on the target (on the same machine, its own folder; elsewhere, its mapped folder). When it is gone (a worktree removed after the child finished): a finished subagent or teammate is skipped with a warning naming its id and the missing path; any other sub-session (fork, side-session, live child) is a blocker. `--include-missing-cwd` brings them all, working in the root session's folder (their paths rewritten onto it). A root session whose own folder is gone on the same machine is a blocker (`--to <dir>` chooses another). Never discovered while writing. |
| D7 | **Antigravity Desktop App (`--app`)** | Keep `antigravity-cli/` as the verified tree target in PRs 1–9; `--app` store transfer remains an orthogonal follow-up once verified on the Desktop App. |
| D8 | **Real-agent verification** | Verify Antigravity tree transfers in isolated `--gemini_dir` sandboxes (`agy 1.5.31`, low-cost models). Do not run live `claude` CLI model turns in tests; verify Claude writes via schema/unit/conformance tests. |

---

## §1. Phase 0 Empirical Findings

### 1.1 Claude Code & Claude Desktop (`2.1.345`)
1. **Desktop side-sessions & user forks (read-only metadata):**
   - Stored under `~/Library/Application Support/Claude/claude-code-sessions/<acct>/<org>/local_<id>.json`.
   - Relevant fields: `sessionId` (`local_...`), `cliSessionId` (UUID backing `<proj>/<uuid>.jsonl`), `title`, `cwd`, `originCwd`, `isArchived`, `lineageDetached`, `spawnedFrom: {sessionId, taskId, title, sideSession, userFork, name}`, `startChain: {firstSessionId, depth}`, `completedTurns`, `workedBranches`, `postTurnSummary`, `sessionPermissionUpdates` (`addDirectories` naming `side-session-notes/<root-local-id>/` and secondary repos).
2. **Native JSONL fork ancestry:**
   - `type: "derived-from"` lines contain `sessions: [{type: "claude_code_session", id, via: "fork"|"compact"|"launch"|"resume"|"clear", started}]`.
3. **Cross-session & subagent messages:**
   - `type: "user"` lines with `origin.kind == "peer"` (`<cross-session-message>`, `<agent-message>` subagent hand-backs) and `origin.kind == "task-notification"` carry important inter-session results. Previously `agents/claude/reader.go` dropped all `origin.kind != "human"` user lines.
4. **In-session subagents:**
   - Stored at `<proj>/<cliSid>/subagents/agent-<id>.jsonl` (`isSidechain: true`, `agentId`) + `agent-<id>.meta.json` (`agentType`, `description`, `toolUseId`, `spawnDepth`, `finished`).
5. **Agent Teams (experimental):**
   - Stored under `~/.claude/teams/<team>/config.json`, `inboxes/<name>.json`, and `~/.claude/tasks/<team>/`.

### 1.2 Google Antigravity (`agy 1.5.31`)
1. **Proto schema (`416` embedded descriptors inspected in memory):**
   - `exa.cortex_pb.CortexTrajectoryMetadata`: `5: parent_conversation_id`, `6: root_conversation_id`, `8: subagent_spec` (`type_name`, `role`, `initial_prompt`, `inherit`, `branch`, `workspace_uri`, `share`, `fork`, `model_option`), `17: nesting_depth`, `18: project_id`.
   - `exa.cortex_pb.CortexTrajectorySource`: `16 = SUBAGENT`, `17 = CLI`, `18 = JETBOX`.
   - `exa.cortex.core.tools.InvokeSubagent`: `1: subagents`, `2: results`, `3: task_mode` — recorded in `1.5.31` inside `step_type = 132` (`GENERIC`, field `140.6` `google.protobuf.Any`), alongside `step_type = 127` (`INVOKE_SUBAGENT`).
2. **Subagent discovery & wake-up (`manage_subagents` + `send_message`):**
   - Real `agy 1.5.31` writes `brain/<parent>/.system_generated/subagents/<child>.json`:
     ```json
     {"conversationId":"...","subagentDescriptor":{"typeName":"research","role":"..."},"state":"SUBAGENT_STATE_ALIVE","spawnStepIndex":2,"workspaceUris":["file:///..."]}
     ```
   - **Sandbox verification (passed):** Synthesizing parent `.db`, child `.db` (`parent_conversation_id`, `root_conversation_id`, `nesting_depth: 1`, `subagent_spec`, `source: 16`), annotations, and `subagents/<child>.json` allowed `agy 1.5.31` to:
     - index all titles & parent links automatically in `conversation_summaries.db`,
     - resume the child standalone with `agy -r <child-id>`,
     - list the child in parent `manage_subagents(list)` (`role`, `type`, `conversationId`), and
     - deliver `send_message` to the child, wake it up, and relay its response back to the parent.

### 1.3 OpenAI Codex
- Subagent threads carry `session_meta.payload.source.subagent.thread_spawn.{parent_thread_id, depth, agent_nickname, agent_role}` and edges in `state_5.sqlite` (`thread_spawn_edges`).
- Forks carry `forked_from_id` + `history_base` (already verified via `NativeForkVerifier` in `agents/codex/fork.go`).

### 1.4 OpenCode
- Child sessions carry `session_v2.parent_id` (already discovered in `agents/opencode/opencode.go`).
- Forks carry `fork_session_id` + `fork_boundary` (verified via `agents/opencode/fork.go`).

---

## §2. Architecture

1. **Graph IR (`sdk/ir/graph.go`, `sdk/ir/ir.go`):**
   - `ir.SessionGraph` (`Nodes []SessionNode`, `Notes []SharedArtifact`, `SharedTasks []PlanEntry`) alongside existing `ir.Segment`.
   - `ir.KindNotification` (`Peer *PeerMessage`) so peer/handback/task-notification messages cross agents cleanly.
   - `ir.WriteRequest` gains optional parent/root/depth/role/typeName/fork/roster fields.
2. **SDK Interfaces (`sdk/agent/graph.go`, `sdk/agent/capability.go`):**
   - `CapGraph` + optional `GraphDiscoverer`, `GraphReader`, `GraphWriter`.
   - `GraphProfile` controls parent-first (`OpenCode` SQLite FK) vs children-first (`Antigravity`, `Claude`, `Codex`) write order and `PerChildAppend` capability.
3. **Graph Conversion (`internal/core/convert/graph.go`):**
   - Each node gets its own context budget and preserved archive (`hopsesh/archives/<target-id>.jsonl`); never inlines child transcripts into the parent.
   - Rewrites old IDs (`cliSessionId` and `local_...`) → target native IDs across briefings/text and adds a compact `[hopsesh] Sub-sessions & Forks Roster` table to the root briefing.
   - A plan's JSON carries each converted node's report once, on its node (`graph.nodes[].report`); `graph.report` keeps only the totals (`nodesTotal`, `nodesConverted`, `totalUsedTokens`, `totalMessages`), without the per-node list.
4. **Tree Lineage (`internal/core/lineage/tree.go`):**
   - Each node retains its own standard `lineage.Manifest` (optional `treeId` field, backward-compatible with `lineage/5`).
   - `TreeManifest` (`trees/<tree-id>.hopsesh.json`, format `tree/1`) binds node families, edges, roles, and per-agent replicas for per-node round-trip diffs (`RelationSame`, `RelationAppend`, `RelationNew`, per-child `RelationDiverged` / `--keep-both`).
5. **Atomic Graph Move/Continue & Multi-Worktree (`internal/core/move/graph.go`):**
   - Reuses existing local CWDs/worktrees on same-machine transfers; resolves unique `(RepoRoot, Worktree, Branch)` groups on cross-machine moves.
   - Single `journal.Journal` records all node writes, sidecars, shared notes, and departure receipts for atomic rollback & `hopsesh undo`.
6. **Surfaces (`cli`, `tui`, `gui`, `clientapi`):**
   - `hopsesh ls --tree`, `--with-children`, `--root-only`, `--with-forks`, `--skip-live`, `--children`, `hopsesh unblock --tree`, collapsible tree rows in TUI & Desktop GUI.

---

## §3. Stacked PR Sequence

- **PR 0:** This design document (`docs/session-graphs-design.md`).
- **PR 1:** Graph IR (`sdk/ir`), SDK graph interfaces (`sdk/agent`), `internal/core/convert/graph.go`, and `agents/claude/reader.go` `origin.kind` notification fix.
- **PR 2:** Claude `GraphDiscoverer`, `GraphReader`, `NativeForkVerifier` (`agents/claude/{graph,fork}.go`), and `hopsesh ls --tree`.
- **PR 3:** Antigravity `GraphWriter` + `InvokeSubagent` `1.5.31` projection fix + core forward graph move/continue + CLI flags + real `agy` V2 verification.
- **PR 4:** `TreeManifest` (`lineage/tree.go`), round-trip delta sync engine (`graph_roundtrip.go`), tree-wide protection & `unblock --tree`.
- **PR 5:** Antigravity `GraphReader` + Claude `GraphWriter` (full bidirectional `Claude ↔ Antigravity`, same-agent Claude side-sessions & Antigravity subagent sidecars) + real `agy` V3 round-trip check.
- **PR 6:** Full Codex graph support (`agents/codex/graph.go`, same-agent `Bundle` fix for `thread_spawn` children, per-child `PortableAppend`).
- **PR 7:** Full OpenCode graph support (`agents/opencode/graph.go`, `ParentFirst` multi-session import) + shared `agenttest.RunGraph` conformance suite + 4×4 cross-agent matrix tests.
- **PR 8:** Client API, TUI tree UX, Desktop GUI tree UX & Playwright specs (`session-graphs.spec.ts`).
- **PR 9:** Docs, READMEs, `CHANGELOG.md`, skill updates, `agydrift` check, full test suite, and read-only `InAction` smoke verification.
