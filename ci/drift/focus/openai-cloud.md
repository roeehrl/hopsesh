The Codex cloud capability gates on the codex version. From Codex 0.175.0, which removed
`codex cloud` and `codex apply` (openai/codex#65173), agents/codex/cloudthreads.go starts a
Cloud thread with `codex exec --cloud --env <environment> --json <briefing>` in the
repository's hand-off folder: it reads the thread's UUID from the `thread.started` JSONL event
and stops waiting at `turn.started` (exec would wait for the whole turn; the thread runs on).
That command has no `--branch`, `--attempts` or `CODEX_STARTING_DIFF`, so the briefing names
the branch to check out and a starting diff or extra attempts are refused. There is no
command that lists Cloud threads or prints their status or diff, so the listing is hopsesh's
record (partial, state unknown), a bring-back is refused with what was removed and what to do
instead, and the readiness test checks `codex exec --help` for `--cloud`, `--env` and
`--json` and reports the missing list and bring-back as a failed check.

Before 0.175.0, agents/codex/cloudtasks.go submits a task with
`codex cloud exec --env <environment> --branch <branch> [--attempts N] <briefing>`, passing a
few changes on a pushed branch in `CODEX_STARTING_DIFF`, and reads the task's link from its
output; lists tasks with `codex cloud list --json` (a pretty-printed object: a `tasks` array
with `id`, `url`, `title`, `status` (pending, ready, applied, error), `updated_at`,
`environment_id`, `environment_label`, `summary` (an object of `files_changed`,
`lines_added` and `lines_removed`), `is_review` and `attempt_total`, and a `cursor` for
`--cursor`); reads `codex cloud status <id>`; brings the result back with `codex cloud diff
<id>`; and checks the login with `codex login status` ("Logged in using ChatGPT"). A codex
whose version is unknown takes these commands first, and its "unrecognized subcommand" sends
it to the 0.175 path. The remote-connections page says that a handoff to a Codex cloud
environment isn't supported; a change to that sentence may mean an official handoff.

Look for: a non-interactive way to list Cloud threads, read a thread's status, transcript or
diff, apply a thread's changes locally, or pick the branch a thread starts from (a new
`codex exec --cloud` flag, an `exec` subcommand, `codex cloud` coming back, or app-server
methods reachable without the TUI); changes to the `thread.started`, `turn.started`,
`turn.failed` and `error` events or to `--cloud`, `--env` and `--json`; `exec --cloud fork`
being allowed (it is refused today; forks are TUI-only); a documented link for a Cloud
thread; the cloud refusals' wordings (sign-in, plan, environment, repository); and the
`ThreadService`, `start_cloud_thread_with_environment` and `project_from_local_cwd`
canaries disappearing or moving.

Account-profile integration: CODEX_HOME, CODEX_SQLITE_HOME and credential-store/login
changes can redirect a cloud command as well as a local launch. Inspect the pinned driver
profile/binding in `internal/app/accounts.go`, `internal/core/move` and
`internal/app/pending.go`; a local profile is not a selector for cloud environments or
proof of cloud ownership. Watch new public account/workspace identity and account/read
semantics, retaining the current limited-identity behavior until upstream proves more.
Bring to the default profile first, then review a separate account transfer. Check
receipt/projection integrity and stale plans when login changes during handoff/adoption.
Use the generated module accounts policy, integrationFiles and
`docs/account-lineage-contract.md`; do not inspect credentials or initiate a login.
