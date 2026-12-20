package codex

import "github.com/roeehrl/hopsesh/sdk/agent"

// cloud declares Codex cloud: the module reaches it through the codex binary only, never
// through the ChatGPT backend. Before Codex 0.175 that is codex cloud exec, list, status and
// diff (cloudtasks.go); from 0.175, which removed `codex cloud` and `codex apply`, it is
// `codex exec --cloud`, which starts a Cloud thread and nothing more (cloudthreads.go).
// codex login status says which login codex uses either way.
func cloud() agent.Cloud {
	return agent.Cloud{
		Name:   cloudName,
		Title:  "Codex cloud",
		Driver: "codex",
		// The cloud commands were read from 0.153.2's help and their output from openai/codex's
		// source; they run against the stand-in cloud in the tests, and scripts/cloud-smoke.sh
		// checks a real round trip by hand. 0.179's `codex exec --cloud` was read from its help
		// and source (2026-12-20) and runs against the stand-in; no real thread was started.
		Tested: []string{"0.153", "0.179"},
		Hosts:  []string{"github.com"},
		// Up is a briefing in the task's prompt; down is the task's diff, its title and a
		// summary (the CLI prints no messages).
		Up:       agent.FidBrief,
		Down:     agent.FidCode,
		Summary:  true,
		CodeUp:   []agent.CodeWay{agent.ViaBranch, agent.ViaStartingDiff},
		CodeDown: []agent.CodeWay{agent.ViaDiff},
		Needs:    []agent.Need{agent.NeedSubscriptionLogin, agent.NeedGitHub, agent.NeedPushedBranch, agent.NeedEnvironment},
		Noun:     "task",
		// The new VM-based Codex Cloud (DevDay, 2026-09-29) reached the CLI in 0.175 (`codex exec
		// --cloud`, the ThreadService client), which dropped the commands that list tasks and
		// bring them back.
		Limits: []string{
			NewCloudEnvs,
			"A task comes back as its title and its diff; its messages stay in the cloud",
			"From Codex 0.175 on, hopsesh can start a Codex cloud thread but can't list it or bring it back: Codex removed `codex cloud list`, `status`, `diff` and `apply`",
		},
		// The CLI cannot list or create environments; its picker shows them.
		EnvHint: envHint,
		// Codex's sign-in with a device code (the user opens the page and types the code);
		// the app runs it in a sign-in tab, which it never reads.
		SignIn: []string{"login", "--device-auth"},
		Watch: agent.Watch{
			Surface: "Cloud threads through `codex exec --cloud --env --json` (thread.started and turn.started events) from 0.175; before it, cloud tasks through `codex cloud exec --env --branch` (with CODEX_STARTING_DIFF), `codex cloud list --json`, `status`, `diff` and `apply`, and `codex apply`; a new way to list Cloud threads, read their status or diff, or pick their branch; the cloud environments, and the docs sentence that a handoff to a Codex cloud environment isn't supported",
			// Never the 2.9 MB codex-manual.md.
			Docs: append(docs("cloud", "environments/cloud-environments", "environments/cloud-environment", "environments/modes",
				"developer-commands", "remote-connections", "import", "auth", "pricing", "third-party/github"),
				"https://developers.openai.com/codex/llms.txt"),
			Feeds: []agent.Feed{
				{Kind: agent.FeedRSS, URL: "https://developers.openai.com/codex/changelog/rss.xml"},
				{Kind: agent.FeedRSS, URL: "https://github.com/openai/codex/releases.atom"},
			},
			Grep: `cloud|handoff|wham|thread/|ThreadService|paginated|rollout|Legacy|environment|apply|deprecat`,
			// `codex cloud` and `codex apply` were removed in 0.175.0 (openai/codex#65173); a
			// command that lists Cloud threads or prints their diff would show in these diffs.
			Help: [][]string{
				{"codex", "--help"}, {"codex", "exec", "--help"}, {"codex", "exec", "resume", "--help"}, {"codex", "resume", "--help"},
				{"codex", "agents", "--help"}, {"codex", "login", "status", "--help"}, {"codex", "features", "list"},
			},
			Relies: []string{"exec", "--cloud", "--env", "--json", "login status"},
			Issues: []string{"openai/codex#50113"},
			Code: &agent.WatchCode{
				Repo: "openai/codex",
				Paths: []string{"codex-rs/exec/src/remote.rs", "codex-rs/exec/src/exec_events.rs", "codex-rs/app-server-client/src/cloud_backend",
					"codex-rs/cloud-tasks", "codex-rs/cloud-tasks-client", "codex-rs/cloud-client", "codex-rs/backend-client",
					"codex-rs/chatgpt", "codex-rs/app-server-protocol/src/protocol/v2/thread.rs", "codex-rs/history/src/rollout_payload.rs",
					"codex-rs/protocol/src/protocol.rs", "codex-rs/thread-store"},
				Canaries: []string{"/wham/tasks", "CODEX_STARTING_DIFF", "pre_apply_patch", "ThreadService/Resume", "ThreadService/Attach",
					"thread/resume.history", ".jsonl.zst", "thread.started", "turn.started", "start_cloud_thread_with_environment", "project_from_local_cwd"},
			},
		},
	}
}

// docs are Codex documentation pages as Markdown.
func docs(pages ...string) []string {
	out := make([]string, len(pages))
	for i, p := range pages {
		out[i] = "https://learn.chatgpt.com/docs/" + p + ".md"
	}
	return out
}
