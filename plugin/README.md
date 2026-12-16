# hopsesh plugin

The hopsesh skill for Claude Code and Codex, and, through `npx skills add`, for any agent that
reads Agent Skills (`hopsesh skill install` also puts it where OpenCode and Antigravity read it). Ask your
agent things like "bring my laptop session here", "continue this in Codex" or "which sessions
are open on the studio?", and it uses the hopsesh command to list your coding-agent sessions
on all your machines, move one here with the repository, worktree and paths fixed up,
continue it in another agent (carrying child sub-sessions, subagents, teammates, and shared
notes as a session tree), hand it to a cloud, or undo a move. It always shows the plan
first and moves only after you say yes.

The plugin needs the hopsesh command on this machine:

```sh
brew install roeehrl/tap/hopsesh
```

On Windows: `scoop install hopsesh` from the `roeehrl` bucket. Other ways to install, Linux
included, are in the [README](https://github.com/roeehrl/hopsesh#install). Other machines need
only an SSH server.

**Data.** Sessions go directly between your own machines over SSH. hopsesh has no server
and no telemetry, and it never calls the Anthropic or OpenAI API, or any other model's. Data leaves your machines
only when you hand a session off to a cloud (Claude Code on the web, Codex cloud, or another
you chose): then a briefing and a branch go to that cloud through the vendor's own command,
signed in as you.

Source and documentation: <https://github.com/roeehrl/hopsesh>. Issues:
<https://github.com/roeehrl/hopsesh/issues>. Apache-2.0. hopsesh is
unofficial and not affiliated with Anthropic, OpenAI, Anomaly or Google.
