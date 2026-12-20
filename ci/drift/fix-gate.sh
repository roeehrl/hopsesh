#!/usr/bin/env bash
# Deterministic safety, attribution, and verification gate for automated drift fixes.
# Run inside the target repository working tree after the fixer returns structured JSON.
#
# Usage:
#   ci/drift/fix-gate.sh FIX_REPORT_JSON [VERIFY_CMD] [PR_TITLE_OUT] [PR_BODY_OUT] [RUN_URL] [ISSUE_URL]
#
# Exits 0 and leaves ONLY the approved files staged when the fix passes every gate.
# Exits 1 on validation, path-policy, attribution, or verification failure. Every failure
# ends the output with a block that starts with a "fix-gate: FAILED [<check>]" line and,
# for a command check, carries the tail of that command's output; fix.sh shows that block
# in the job log and the step summary.
set -euo pipefail

# fail CHECK MESSAGE: report a failed check and stop.
fail() {
  echo "fix-gate: FAILED [$1]: $2"
  exit 1
}

# check NAME CMD...: run one verification command; on failure stop with its output's tail.
check() {
  local name=$1 out st=0
  shift
  out=$(mktemp)
  echo "fix-gate: running [$name]: $*"
  "$@" > "$out" 2>&1 || st=$?
  cat "$out"
  if [ "$st" -ne 0 ]; then
    echo "fix-gate: FAILED [$name] (exit $st): $*"
    # go test prints failures well before its trailing FAIL lines; surface them first.
    if grep -qE -- '^(--- FAIL|panic:)' "$out"; then
      echo "fix-gate: --- failing tests ---"
      grep -E -A15 -- '^(--- FAIL|panic:)' "$out" | head -n 80
    fi
    echo "fix-gate: --- last 60 lines of output ---"
    tail -n 60 "$out"
    rm -f "$out"
    exit 1
  fi
  rm -f "$out"
}

REPORT=${1:?usage: fix-gate.sh FIX_REPORT_JSON [VERIFY_CMD] [PR_TITLE_OUT] [PR_BODY_OUT] [RUN_URL] [ISSUE_URL]}
VERIFY_CMD=${2:-}
PR_TITLE_OUT=${3:-}
PR_BODY_OUT=${4:-}
RUN_URL=${5:-}
ISSUE_URL=${6:-}

[ -f "$REPORT" ] || fail report "missing report $REPORT"

jq -e '
  type == "object"
  and (.fixed | type == "array" and length > 0)
  and (.skipped | type == "array")
  and (.pr_title | type == "string" and (gsub("^\\s+|\\s+$"; "") | length > 0) and length <= 120 and (contains("\n") | not))
  and (.pr_summary | type == "string" and (gsub("^\\s+|\\s+$"; "") | length > 0))
  and all(.fixed[]; (.files | type == "array" and length > 0 and all(.[]; type == "string" and length > 0)))
' "$REPORT" > /dev/null || fail report "report has no valid fixes or PR metadata (fixed[].files, pr_title <= 120 chars on one line, pr_summary)"

REPO_ROOT=$(git rev-parse --show-toplevel)
REPO_ROOT=$(cd "$REPO_ROOT" && pwd -P)

approved_list=$(mktemp)
trap 'rm -f "$approved_list"' EXIT
jq -r '[.fixed[].files[]] | unique | .[]' "$REPORT" > "$approved_list"

# Validate every approved path before touching the working tree or index.
while IFS= read -r rel; do
  case "$rel" in
    /*) fail path-policy "refusing absolute path: $rel" ;;
    .. | ../* | */.. | */../*) fail path-policy "refusing parent traversal: $rel" ;;
    .git | .git/* | .github | .github/*) fail path-policy "refusing protected path: $rel" ;;
    ./*) fail path-policy "refusing unnormalized path: $rel" ;;
  esac
  # Ensure symlinks in existing path prefixes or target cannot escape the repo root.
  full="$REPO_ROOT/$rel"
  if [ -L "$full" ]; then
    fail path-policy "refusing symlink path: $rel"
  fi
  parent=$(dirname "$full")
  check=$parent
  while [ ! -e "$check" ] && [ "$check" != "$REPO_ROOT" ] && [ "$check" != "/" ]; do
    check=$(dirname "$check")
  done
  if [ -e "$check" ]; then
    resolved=$(cd "$check" && pwd -P)
    case "$resolved" in
      "$REPO_ROOT" | "$REPO_ROOT"/*) ;;
      *) fail path-policy "path escapes repository root via symlink: $rel" ;;
    esac
  fi
done < "$approved_list"

# Reset index, restore .github unconditionally, and discard unapproved tracked/untracked changes.
git reset -q
git checkout -- .github 2> /dev/null || true

approved_has() {
  grep -Fxq -- "$1" "$approved_list"
}

while IFS= read -r -d '' f; do
  if ! approved_has "$f"; then
    rm -rf -- "$f"
  fi
done < <(git ls-files --others --exclude-standard -z)

while IFS= read -r -d '' f; do
  if ! approved_has "$f"; then
    git checkout -- "$f" 2> /dev/null || true
  fi
done < <(git diff --name-only -z)

stage_args=()
while IFS= read -r rel; do
  if [ -e "$rel" ] || git ls-files --error-unmatch -- "$rel" > /dev/null 2>&1; then
    stage_args+=("$rel")
  fi
done < "$approved_list"

if [ "${#stage_args[@]}" -eq 0 ]; then
  fail files "none of the files listed in fixed[].files exist or are tracked: $(tr '\n' ' ' < "$approved_list")"
fi

git add -A -- "${stage_args[@]}"
if git diff --cached --quiet; then
  fail files "staged diff is empty: the files listed in fixed[].files are unchanged"
fi

# Double-check nothing under .github/ or .git/ entered the index.
while IFS= read -r -d '' f; do
  case "$f" in
    .git | .git/* | .github | .github/*)
      fail path-policy "protected path staged: $f"
      ;;
  esac
done < <(git diff --cached --name-only -z)

# Reject AI/model attribution in added diff lines and PR metadata.
DIFF_ATTR_RE='co-authored-by|@anthropic\.com|generated (with|by) claude|claude\.ai/|🤖'
META_ATTR_RE='co-authored-by|@anthropic\.com|generated (with|by) claude|claude\.ai/|🤖|\bclaude (code|sonnet|opus|haiku)\b'

added_lines=$(git diff --cached -U0 | grep -E '^\+[^+]' || true)
if [ -n "$added_lines" ] && grep -iEq "$DIFF_ATTR_RE" <<< "$added_lines"; then
  fail attribution "forbidden attribution in added lines: $(grep -iE "$DIFF_ATTR_RE" <<< "$added_lines" | head -n 3)"
fi

pr_title_raw=$(jq -r '.pr_title | gsub("^\\s+|\\s+$"; "")' "$REPORT")
pr_summary_raw=$(jq -r '.pr_summary' "$REPORT")
if grep -iEq "$META_ATTR_RE" <<< "${pr_title_raw}"$'\n'"${pr_summary_raw}"; then
  fail attribution "forbidden attribution in PR title or summary: $(grep -iE "$META_ATTR_RE" <<< "${pr_title_raw}"$'\n'"${pr_summary_raw}" | head -n 3)"
fi

# Run deterministic verification.
if [ -n "$VERIFY_CMD" ]; then
  check verify sh -ceu "$VERIFY_CMD"
elif [ -f go.mod ] && grep -q '^module github.com/roeehrl/hopsesh$' go.mod; then
  check "go vet" go vet ./...
  pkgs=("./internal/devtools/driftmanifest" "./internal/archtest")
  seen=" ./internal/devtools/driftmanifest ./internal/archtest "
  touch_skill=0
  sh_files=()
  while IFS= read -r -d '' f; do
    case "$f" in
      *.go)
        d=$(dirname "$f")
        if [ -d "$d" ] && [ -n "$(find "$d" -maxdepth 1 -name '*.go' -print -quit)" ]; then
          p="./$d"
          [ "$d" = "." ] && p="."
          case "$seen" in
            *" $p "*) ;;
            *) pkgs+=("$p"); seen="${seen}${p} " ;;
          esac
        fi
        ;;
    esac
    case "$f" in
      internal/ui/cli/* | plugin/*) touch_skill=1 ;;
    esac
    case "$f" in
      scripts/*.sh | demo/*.sh | ci/drift/*.sh)
        [ -f "$f" ] && sh_files+=("$f")
        ;;
    esac
  done < <(git diff --cached --name-only -z)
  # The same skip and deadline as ci.yml's test step (the lineage routes run elsewhere).
  check "go test" go test -race -count=1 -timeout 30m -skip 'TestLineageRoutesThreeAgents' "${pkgs[@]}"
  if [ "$touch_skill" = 1 ]; then
    check "skill test" go test ./internal/ui/skill -count=1
  fi
  if [ "${#sh_files[@]}" -gt 0 ] && command -v shellcheck > /dev/null 2>&1; then
    check shellcheck shellcheck "${sh_files[@]}"
  fi
fi

# Write neutralized PR title and body (neutralize @mentions in model-generated text).
if [ -n "$PR_TITLE_OUT" ]; then
  jq -r '.pr_title | gsub("^\\s+|\\s+$"; "") | gsub("@"; "@\u200b")' "$REPORT" > "$PR_TITLE_OUT"
fi
if [ -n "$PR_BODY_OUT" ]; then
  jq -r --arg run "$RUN_URL" --arg issue "$ISSUE_URL" '
    def safe: gsub("@"; "@\u200b");
    (.pr_summary | safe) + "\n\n"
    + "## Fixed findings\n\n"
    + (.fixed | map(
        "- **\(.title | safe)** (`\(.target)`): \(.summary | safe)\n"
        + "  - Files: \(.files | map("`\(.)`") | join(", ") | safe)\n"
        + "  - Verification: `\(.verification | safe)`"
      ) | join("\n"))
    + (if (.skipped | length) > 0 then
        "\n\n## Skipped (needs manual review)\n\n"
        + (.skipped | map("- **\(.title | safe)** (`\(.target)`): \(.reason | safe)") | join("\n"))
      else "" end)
    + "\n\n---\n"
    + (if $issue != "" then "Upstream drift issue: \($issue)\n" else "" end)
    + (if $run != "" then "Drift run: \($run)\n" else "" end)
  ' "$REPORT" > "$PR_BODY_OUT"
fi

echo "fix-gate: PASSED"
