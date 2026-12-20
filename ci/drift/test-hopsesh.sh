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
jq -e '
  [.targets[] | select(.id == "grok")] | length == 1 and (.[0] |
    .installer == "scripts/install-grok.sh" and .latest.from == "json" and
    (.watch.checks | length == 1) and (.watch.checks[0] | index("./internal/devtools/grokdrift") != null and index("{bin}/grok") != null and index("{bin}/agent-harness.cjs") != null and index("{bin}/harness-manifest.json") != null))
' "$OUT/manifest.json" > /dev/null
jq -e '[.targets[] | select(.id == "grok-desktop")] | length == 1 and .[0].latest.from == "json"' "$OUT/manifest.json" > /dev/null
test -x scripts/install-grok.sh
test -d internal/devtools/grokdrift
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
# Exercise automated drift-fix prompt rendering and fix-gate policies offline.
jq -n '[{
  group: "local",
  summary: "Synthetic break.",
  breaking: true,
  findings: [{
    target: "grok",
    surface: "local",
    severity: "break",
    title: "Marker missing",
    evidence: "Synthetic evidence.",
    source: "grokdrift",
    affected: ["agents/grok/store.go:1"],
    test: "TestSample"
  }]
}]' > "$OUT/findings-sample.json"
ci/drift/fix-prompt.sh local "$OUT" "$OUT/findings-sample.json" > "$OUT/fix-prompt-local.md"
test -s "$OUT/fix-prompt-local.md"
if grep -q '{{' "$OUT/fix-prompt-local.md"; then
  echo "Unexpanded fix-prompt template" >&2
  exit 1
fi
FIX_TEST="$OUT/fix-gate-repo"
rm -rf "$FIX_TEST"
mkdir -p "$FIX_TEST"
(
  cd "$FIX_TEST"
  git init -q
  git config user.name test
  git config user.email test@example.com
  printf 'package sample\n\nfunc Value() int { return 1 }\n' > sample.go
  git add sample.go
  git commit -qm init
  # 1) Clean fix passes gate and stages only approved file.
  printf 'package sample\n\nfunc Value() int { return 2 }\n' > sample.go
  printf 'extra\n' > unapproved.tmp
  jq -n '{fixed:[{target:"grok",title:"Update value",summary:"Returns 2.",files:["sample.go"],verification:"true"}],skipped:[],pr_title:"fix(grok): update value",pr_summary:"Updates Value to 2."}' > "$OUT/report.json"
  "$OLDPWD/ci/drift/fix-gate.sh" "$OUT/report.json" "test -f sample.go" "$OUT/title.txt" "$OUT/body.md" "https://example.com/run" "https://example.com/issue/1"
  test ! -e unapproved.tmp
  test -s "$OUT/title.txt"
  test -s "$OUT/body.md"
  # 2) Protected .github path is rejected.
  mkdir -p .github/workflows
  printf 'name: bad\n' > .github/workflows/bad.yml
  jq -n '{fixed:[{target:"grok",title:"Bad",summary:"Touches workflow.",files:[".github/workflows/bad.yml"],verification:"true"}],skipped:[],pr_title:"fix: bad",pr_summary:"Touches workflow."}' > "$OUT/bad-path.json"
  if "$OLDPWD/ci/drift/fix-gate.sh" "$OUT/bad-path.json" "true" > "$OUT/bad-path.log" 2>&1; then
    echo "fix-gate accepted .github path" >&2
    exit 1
  fi
  grep -q '^fix-gate: FAILED \[path-policy\]: refusing protected path' "$OUT/bad-path.log"
  rm -rf .github
  # 3) Forbidden AI attribution is rejected.
  git reset -q
  printf 'package sample\n// Co-Authored-By: Claude <noreply@anthropic.com>\nfunc Value() int { return 3 }\n' > sample.go
  if "$OLDPWD/ci/drift/fix-gate.sh" "$OUT/report.json" "true" > "$OUT/bad-attr.log" 2>&1; then
    echo "fix-gate accepted forbidden attribution" >&2
    exit 1
  fi
  grep -q '^fix-gate: FAILED \[attribution\]' "$OUT/bad-attr.log"
  # 4) A failing verification names the check and ends with its output's tail.
  git checkout -q -- sample.go
  printf 'package sample\n\nfunc Value() int { return 4 }\n' > sample.go
  if "$OLDPWD/ci/drift/fix-gate.sh" "$OUT/report.json" "echo verify-output-marker; exit 3" > "$OUT/bad-verify.log" 2>&1; then
    echo "fix-gate accepted a failing verification" >&2
    exit 1
  fi
  grep -q '^fix-gate: FAILED \[verify\] (exit 3)' "$OUT/bad-verify.log"
  sed -n '/^fix-gate: FAILED/,$p' "$OUT/bad-verify.log" | grep -q verify-output-marker
)
