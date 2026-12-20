#!/usr/bin/env bash
# Automated drift-fix runner for .github/workflows/drift.yml.
# For each review group with break or risk findings, runs Claude Code with restricted
# editing/test tools and NO GitHub token, validates changes through fix-gate.sh, commits
# on drift/fix-<group>, pushes, opens/updates a PR, and comments on the drift issue.
set -euo pipefail

ENGINE=${ENGINE:?ENGINE must be set}
INTEL_DIR=${INTEL_DIR:-intel}
FINDINGS_FILE=${FINDINGS_FILE:-findings.json}
FIX_BUDGET=${FIX_BUDGET:-3.00}
FIX_VERIFY=${FIX_VERIFY:-}
FIX_MODEL=${FIX_MODEL:-sonnet}
LABEL=${LABEL:-upstream-drift}
ISSUE_URL=${ISSUE_URL:-}
RUN_URL=${RUN_URL:-}
GH_REPO=${GH_REPO:-}
DEFAULT_BRANCH=${DEFAULT_BRANCH:-main}
PR_TOKEN=${PR_TOKEN:-}
OUT_DIR=${OUT_DIR:-${RUNNER_TEMP:-/tmp}/drift-fixes}
PRS_OUT=${PRS_OUT:-${RUNNER_TEMP:-/tmp}/drift-prs.txt}
SUMMARY_OUT=${SUMMARY_OUT:-${RUNNER_TEMP:-/tmp}/drift-fix-summary.md}

mkdir -p "$OUT_DIR"
: > "$PRS_OUT"
: > "$SUMMARY_OUT"

BASE_SHA=$(git rev-parse HEAD)
[ -n "$PR_TOKEN" ] || { echo "fix.sh: missing PR_TOKEN" >&2; exit 1; }

if [ "$GH_REPO" = "roeehrl/hopsesh" ]; then
  GIT_NAME="roeehrl"
  GIT_EMAIL="82368940+roeehrl@users.noreply.github.com"
else
  GIT_NAME="github-actions[bot]"
  GIT_EMAIL="41898282+github-actions[bot]@users.noreply.github.com"
fi

# Collect groups with at least one break or risk finding.
groups=$(jq -r '.[] | select(any(.findings[]; .severity == "break" or .severity == "risk")) | .group' "$FINDINGS_FILE")
if [ -z "$groups" ]; then
  echo "No break or risk findings to fix." | tee -a "$SUMMARY_OUT"
  exit 0
fi

issue_num=""
if [ -n "$ISSUE_URL" ]; then
  issue_num=${ISSUE_URL##*/}
  case "$issue_num" in
    *[!0-9]* | "") issue_num="" ;;
  esac
fi

auth_header="AUTHORIZATION: basic $(printf 'x-access-token:%s' "$PR_TOKEN" | base64 | tr -d '\n')"
pr_urls=()
notes=()
details=()

# detail_block TITLE TEXT: a collapsible step-summary block with the last 60 lines of TEXT.
detail_block() {
  local fence='```'
  printf '<details><summary>%s</summary>\n\n%stext\n%s\n%s\n\n</details>\n' "$1" "$fence" \
    "$(printf '%s\n' "$2" | tail -n 60 | sed "s/${fence}/'''/g")" "$fence"
}

for g in $groups; do
  echo "=== Drift fix for group: ${g} ==="
  branch="drift/fix-${g}"
  git checkout -B "$branch" "$BASE_SHA" > /dev/null 2>&1
  git clean -fd > /dev/null 2>&1

  prompt_file="$OUT_DIR/fix-prompt-${g}.md"
  raw_file="$OUT_DIR/fix-raw-${g}.json"
  report_file="$OUT_DIR/fix-report-${g}.json"
  gate_log="$OUT_DIR/fix-gate-${g}.log"
  title_file="$OUT_DIR/pr-title-${g}.txt"
  body_file="$OUT_DIR/pr-body-${g}.md"

  "$ENGINE/ci/drift/fix-prompt.sh" "$g" "$INTEL_DIR" "$FINDINGS_FILE" > "$prompt_file"

  stderr_file="$OUT_DIR/fix-stderr-${g}.log"
  transcript_file="$OUT_DIR/fix-transcript-${g}.jsonl"
  attempt_patch="$OUT_DIR/fix-attempt-${g}.patch"
  # A config directory of its own per group, so the session transcript can be kept as an
  # artifact and nothing from a previous group carries over.
  cfg_dir=$(mktemp -d "${RUNNER_TEMP:-/tmp}/drift-fix-claude-XXXXXX")

  # Ensure the model subprocess never sees GitHub credentials. It runs in the repository
  # root. Under dontAsk any Bash command not matched below (or a compound command with an
  # unmatched part, such as a leading `cd`) is refused, so fix-prompt.md lists them too.
  env -u GH_TOKEN -u GITHUB_TOKEN -u DRIFT_GITHUB_TOKEN -u PR_TOKEN CLAUDE_CONFIG_DIR="$cfg_dir" \
    claude --safe-mode -p "$(cat "$prompt_file")" \
    --model "$FIX_MODEL" \
    --output-format json \
    --json-schema "$(cat "$ENGINE/ci/drift/fix-schema.json")" \
    --tools "Read,Grep,Glob,Edit,Write,Bash" \
    --allowedTools \
      "Read" "Grep" "Glob" "Edit" "Write" \
      "Bash(go test *)" "Bash(go vet *)" "Bash(go build *)" "Bash(go list *)" "Bash(go doc *)" \
      "Bash(gofmt *)" "Bash(go run ./internal/devtools/*)" \
      "Bash(git diff*)" "Bash(git status*)" "Bash(git log*)" "Bash(git show*)" \
      "Bash(sh ci/drift/*)" "Bash(scripts/update-plugin.sh*)" \
      "Bash(ls *)" "Bash(cat *)" "Bash(head *)" "Bash(tail *)" "Bash(wc *)" \
      "Bash(grep *)" "Bash(sed -n *)" \
    --disallowedTools "Edit(.github/**)" "Write(.github/**)" "Edit(.git/**)" "Write(.git/**)" \
    --add-dir "$INTEL_DIR" \
    --permission-mode dontAsk \
    --max-budget-usd "$FIX_BUDGET" > "$raw_file" 2> "$stderr_file" || true

  find "$cfg_dir" -name '*.jsonl' -type f -exec cat {} + > "$transcript_file" 2> /dev/null || true
  [ -s "$transcript_file" ] || rm -f "$transcript_file"
  rm -rf -- "${cfg_dir:?}"

  # Everything the model changed, untracked files included, before the gate discards any of it.
  git add -A -N . > /dev/null 2>&1 || true
  git diff > "$attempt_patch" 2> /dev/null || true
  git reset -q > /dev/null 2>&1 || true
  [ -s "$attempt_patch" ] || rm -f "$attempt_patch"

  cost=$(jq -r '.total_cost_usd // "unknown"' "$raw_file" 2> /dev/null || echo unknown)
  stats=$(jq -r '"\(.num_turns // "?") turns, \(.terminal_reason // .subtype // "?"), \(.permission_denials // [] | length) tool call(s) denied"' "$raw_file" 2> /dev/null || echo "no result")
  echo "fix.sh: group ${g}: ${stats}, cost \$${cost}"
  jq -r '.permission_denials // [] | .[] | "  denied \(.tool_name): \((.tool_input.command // .tool_input.file_path // (.tool_input | tostring)) | gsub("\n"; " ") | .[0:200])"' "$raw_file" 2> /dev/null || true

  if ! jq -e '.structured_output | type == "object"' "$raw_file" > /dev/null 2>&1; then
    echo "fix.sh: group ${g} returned no structured report" | tee -a "$gate_log"
    tail_txt=$({
      jq -r '.result // empty' "$raw_file" 2> /dev/null || cat "$raw_file"
      tail -n 20 "$stderr_file"
    } | tail -n 40)
    [ -z "$tail_txt" ] || printf '%s\n' "$tail_txt" | sed 's/^/  /'
    notes+=("- **${g}**: no structured fix report produced (${stats}, cost \$${cost}; see \`drift-fixes\` artifact).")
    details+=("$(detail_block "${g}: no structured report" "$tail_txt")")
    git reset --hard "$BASE_SHA" > /dev/null 2>&1
    git clean -fd > /dev/null 2>&1
    continue
  fi

  jq '.structured_output' "$raw_file" > "$report_file"
  nfix=$(jq '.fixed | length' "$report_file")
  if [ "$nfix" -eq 0 ]; then
    echo "fix.sh: group ${g} skipped all findings (cost \$${cost})" | tee -a "$gate_log"
    jq -r '.skipped[] | "  skipped \(.target): \(.title)"' "$report_file" || true
    notes+=("- **${g}**: no automated fix proposed (cost \$${cost}; see \`drift-fixes\` artifact).")
    git reset --hard "$BASE_SHA" > /dev/null 2>&1
    git clean -fd > /dev/null 2>&1
    continue
  fi

  if ! "$ENGINE/ci/drift/fix-gate.sh" "$report_file" "$FIX_VERIFY" "$title_file" "$body_file" "$RUN_URL" "$ISSUE_URL" > "$gate_log" 2>&1; then
    reason=$(grep -E '^fix-gate: FAILED' "$gate_log" | tail -n 1 || true)
    [ -n "$reason" ] || reason="fix-gate: exited without naming a check (see fix-gate-${g}.log)"
    reason=${reason#fix-gate: }
    block=$(sed -n '/^fix-gate: FAILED/,$p' "$gate_log")
    [ -n "$block" ] || block=$(tail -n 60 "$gate_log")
    echo "fix.sh: gate failed for group ${g} (cost \$${cost}): ${reason}"
    echo "::group::fix-gate output for ${g}"
    printf '%s\n' "$block"
    echo "::endgroup::"
    echo "::warning title=drift fix gate failed (${g})::${reason}"
    git diff --cached > "$OUT_DIR/fix-rejected-${g}.patch" 2> /dev/null || true
    [ -s "$OUT_DIR/fix-rejected-${g}.patch" ] || rm -f "$OUT_DIR/fix-rejected-${g}.patch"
    notes+=("- **${g}**: proposed fix did not pass the gate: \`${reason}\` (${stats}, cost \$${cost}; diff and transcript in the \`drift-fixes\` artifact).")
    details+=("$(detail_block "${g}: ${reason}" "$block")")
    git reset --hard "$BASE_SHA" > /dev/null 2>&1
    git clean -fd > /dev/null 2>&1
    continue
  fi

  commit_title=$(cat "$title_file")
  git -c user.name="$GIT_NAME" -c user.email="$GIT_EMAIL" commit -s -q -m "$commit_title"
  git -c "http.https://github.com/.extraheader=${auth_header}" push -q --force "https://github.com/${GH_REPO}.git" "HEAD:refs/heads/${branch}"

  existing=$(GH_TOKEN="$PR_TOKEN" GH_REPO="$GH_REPO" gh pr list --head "$branch" --base "$DEFAULT_BRANCH" --state open --json number --jq '.[0].number // empty')
  if [ -n "$existing" ]; then
    GH_TOKEN="$PR_TOKEN" GH_REPO="$GH_REPO" gh pr edit "$existing" --title "$commit_title" --body-file "$body_file" > /dev/null
    pr_url=$(GH_TOKEN="$PR_TOKEN" GH_REPO="$GH_REPO" gh pr view "$existing" --json url --jq .url)
  else
    GH_TOKEN="$PR_TOKEN" GH_REPO="$GH_REPO" gh label create "$LABEL" --color FBCA04 --description "An upstream agent or cloud change may affect this project" --force > /dev/null 2>&1 || true
    pr_url=$(GH_TOKEN="$PR_TOKEN" GH_REPO="$GH_REPO" gh pr create --base "$DEFAULT_BRANCH" --head "$branch" --title "$commit_title" --body-file "$body_file" --label "$LABEL")
  fi
  echo "$pr_url" >> "$PRS_OUT"
  pr_urls+=("$pr_url")
  notes+=("- **${g}**: opened/updated ${pr_url} (cost \$${cost}).")
done

git checkout -q --detach "$BASE_SHA" 2> /dev/null || true

{
  echo "## Automated drift fixes"
  echo ""
  for n in "${notes[@]}"; do
    echo "$n"
  done
  if [ "${#details[@]}" -gt 0 ]; then
    echo ""
    echo "### Why attempts failed"
    echo ""
    for d in "${details[@]}"; do
      echo "$d"
    done
  fi
  echo ""
  echo "Each group's prompt, report, gate log, attempted diff (\`fix-attempt-<group>.patch\`) and session transcript (\`fix-transcript-<group>.jsonl\`) are in the \`drift-fixes\` artifact."
} > "$SUMMARY_OUT"

if [ -n "$issue_num" ] && [ "${#notes[@]}" -gt 0 ]; then
  GH_TOKEN="$PR_TOKEN" GH_REPO="$GH_REPO" gh issue comment "$issue_num" --body-file "$SUMMARY_OUT" > /dev/null || true
fi
