# hopsesh

Go command-line tool (cobra) and desktop app (Wails v3) that move coding-agent sessions
between machines and agents. Design: `docs/design.md`. Contributing: `CONTRIBUTING.md`.

Layering, enforced by `internal/archtest`: `sdk` ← `agents` ← `internal/core` ←
`internal/app` ← `internal/ui` (`cli`, `tui`, `gui`, `mcp`, `skill`).

## Rule: the MCP server covers the whole command line

`hopsesh mcp` (`internal/ui/mcp`) serves every command as an MCP tool. Whatever can be done
from the command line must be doable through MCP. The reverse is not required: MCP may
offer more than the command line.

When you add or change a command or a flag in `internal/ui/cli`:

1. **A new command** needs a policy in `policies` in `internal/ui/mcp/policy.go`, keyed by
   its words after `hopsesh`: `read`, `write`, `readWith(...)`/`writeWith(...)`/`varies(...)`
   when it depends on the flags or arguments, or `window` when it needs a person at a
   terminal. A command with sub-commands that also runs by itself needs `.bare("<name>")`.
   Leaving a command out of MCP needs `Why`, and is only right for something that is not an
   action (the full-screen UI, the server itself). Hidden commands are not served.
2. **A new flag** becomes a parameter by itself. Never add one to `excludedFlags` to get a
   test to pass; that list is for flags that must not reach a model (a password).
3. **A password or other secret is never a parameter.** A command that needs one is a
   `window` command: it opens in the person's terminal.
4. **A call that changes anything is `write`**, so the person is asked first. Mark a
   policy `.asks()` only when every write of the command is behind `r.confirm`; the server
   runs such a command without `--yes` to show its plan, so a write before the question
   would happen unasked. A command with `--dry-run` needs no mark.
5. A command that runs something in "this terminal" must go through
   `runInThisTerminal`, `r.app.RunHere` or `r.app.Steps`, which open a window when the MCP
   server runs the command (`r.headless`). Do not read `os.Stdin` or write `os.Stdout`
   directly in a command the server serves.
6. Run `scripts/update-cli-golden.sh` and review the diff of
   `internal/ui/cli/testdata/cli-tree.golden` and `mcp-tools.golden`.

Tests that hold this: `TestMCPCoversEveryCommandAndFlag` (every visible command and flag
is a tool, an action or a parameter, or excluded with a reason; no stale entries) and
`TestMCPToolsMatchGolden`, in `internal/ui/cli/mcp_test.go`. Do not weaken them to land a
change; fix the policy.

## Rule: every screen of the app is declared once

An agent shows its work in the app's window through intents (`docs/design.md`, "Showing
work in the app"). The screens it may open are `Screens` in
`internal/core/appview/screens.go`.

1. **A new screen, or a new parameter of one** (a tab, a filter, a selection someone would
   want to be sent to) is declared in `Screens` in the same change, and opened and read
   back in `SCREENS` in `internal/ui/gui/assets/agent.js`. A screen's name is never reused.
2. **An intent never carries a click, a key, a script or a file path**, and the list of
   intents is closed. An action that exists only as a button gets a command (and so a
   tool), not a way to press it.
3. **Nothing an intent does may show, raise or focus a window, move the keyboard focus, or
   start the app.** A window the person is busy in answers `held` and is left alone.
4. **Marks are plain text over a layer that takes no input**, with shapes, colours and
   sizes from the closed lists in `internal/core/appview/marks.go`; nothing of a mark is
   saved. A control an agent should be able to point at gets a stable `id` (or `data-id`).
   **A password field's content is never returned by a read.**
5. **A show tool's refusal is a result, not an error**: "not shown", why, carry on, the link.
6. **Showing never blocks work.** A tool's job, its running state and its `show` hint
   (`internal/ui/mcp/show.go`) are never awaited and can never fail or change a call's
   answer. A command whose result is seen on a settings page gets an entry in `seenAt`.
7. Run `scripts/update-cli-golden.sh` and review `internal/core/appview/testdata/screens.golden`.

Tests that hold this: `TestScreensMatchGolden`, `TestAgentIntents`
(`internal/ui/gui`), `TestMCPShowTools` (`internal/ui/cli`), and in
`internal/devtools/webtest` `agent-show.spec.ts`, which opens every declared screen, and
`agent-marks.spec.ts` (marks pass input through, are wiped, and a read holds no password)
and `agent-work.spec.ts` (work the window did not start appears in it);
`TestMCPWorkToolsCarryAShowHint` and `TestMCPWorkIsTheSameWhateverTheWindowAnswers`.

## Working here

- Tests: `go test ./...`. Lint: `golangci-lint run`.
- A new visible flag must be named in the skill (`internal/ui/skill/files`) or listed in
  `internal/ui/cli/testdata/skill-undocumented-flags.txt` with why not.
- User-facing changes get an entry under `## Unreleased` in `CHANGELOG.md`.
