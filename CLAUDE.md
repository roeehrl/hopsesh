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

## Working here

- Tests: `go test ./...`. Lint: `golangci-lint run`.
- A new visible flag must be named in the skill (`internal/ui/skill/files`) or listed in
  `internal/ui/cli/testdata/skill-undocumented-flags.txt` with why not.
- User-facing changes get an entry under `## Unreleased` in `CHANGELOG.md`.
