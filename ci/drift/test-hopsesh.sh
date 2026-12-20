#!/bin/sh
# Exercise hopsesh's actual generated manifest and all four reviewer inputs, without
# network probes, installations, paid review, credentials or issue writes.
set -eu
OUT=${1:?usage: test-hopsesh.sh OUTPUT_DIRECTORY}
DRIFT_OFFLINE=1 DRIFT_NO_INSTALL=1 ci/drift/probe.sh "$OUT"
jq -e '
  [.modules[] | select(.accounts != null)] as $profiles |
  ($profiles | length >= 2) and
  ($profiles | all(.integrationFiles | length > 0)) and
  any($profiles[]; .id == "codex" and .desktopScheme == "codex" and
    (.accounts.rootEnv | index("CODEX_SQLITE_HOME") != null)) and
  any($profiles[]; .id == "claude" and
    (.accounts.rootEnv | index("CLAUDE_CONFIG_DIR") != null))
' "$OUT/manifest.json" > /dev/null
# The baselines sit at or above the code's version floors; the desktop apps, the formats
# and the probe's per-target tables are there.
jq -e '
  ([.targets[] | select(.id == "claude" or .id == "codex") | (.floors | length > 0) and .baseline != .tested] | all) and
  ([.targets[] | select(.kind == "app") | .id] | sort == ["antigravity-desktop", "claude-desktop", "codex-desktop", "grok-desktop", "opencode-desktop"]) and
  ([.targets[].watch.formats // [] | .[].id] | index("codex-session-meta") != null and index("claude-live-registry") != null and
    index("claude-remote-control-default") != null and index("claude-desktop-handoff") != null and
    index("opencode-session") != null and index("opencode-plugin") != null and index("opencode-desktop-bundle") != null and
    index("antigravity-conversation") != null and index("antigravity-steps") != null and index("antigravity-enums") != null and
    index("antigravity-desktop-bundle") != null and index("antigravity-desktop-link") != null) and
  ([.targets[] | select(.id == "opencode") | .watch.tests == "TestRealOpenCode" and (.floors | length >= 2)] | all)
' "$OUT/manifest.json" > /dev/null
# agy, which npm does not have: hopsesh's installer, its tests against the stand-in, and
# agydrift against the binary's own descriptors and schema; the installer is executable and
# the check is a package of the checkout.
jq -e '
  [.targets[] | select(.id == "antigravity")] | length == 1 and (.[0] |
    .installer == "scripts/install-agy.sh" and (.package // "") == "" and .versionArgv == ["agy", "--version"] and
    .watch.tests == "TestRealAgyMatchesStandIn" and (.watch.help | length >= 2) and (.watch.relies | index("-r") != null) and
    (.watch.checks | length == 1) and (.watch.checks[0] | index("./internal/devtools/agydrift") != null and index("{bin}/agy") != null and index("{snapshots}") != null))
' "$OUT/manifest.json" > /dev/null
test -x scripts/install-agy.sh
test -d internal/devtools/agydrift
jq -e 'map(select(.id == "claude")) | .[0].baseline == "2.1.300"' "$OUT/versions.json" > /dev/null
for id in claude codex opencode antigravity grok claude-desktop codex-desktop opencode-desktop antigravity-desktop grok-desktop; do test -s "$OUT/formats/$id.tsv"; done
grep -q '^auth status	' "$OUT/help/claude/relies.tsv" 2> /dev/null || ! command -v claude > /dev/null
mkdir -p "$OUT/prompts"
jq -r '.[].group' ci/drift/groups.json | while IFS= read -r group; do
  ci/drift/prompt.sh "$group" "$OUT" > "$OUT/prompts/$group.md"
  test -s "$OUT/prompts/$group.md"
  if grep -q '{{' "$OUT/prompts/$group.md"; then
    echo "Unexpanded review template: $group" >&2
    exit 1
  fi
done
