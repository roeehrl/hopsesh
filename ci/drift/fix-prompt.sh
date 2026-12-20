#!/bin/sh
# Prints the automated drift-fix prompt for one review group that has break or risk
# findings: fix-prompt.md filled in from manifest.json and findings.json.
# Usage: ci/drift/fix-prompt.sh GROUP INTEL FINDINGS_JSON
set -eu
G=$1
INTEL=${2:-intel}
FINDINGS=${3:?usage: fix-prompt.sh GROUP INTEL FINDINGS_JSON}
M=$INTEL/manifest.json
D=$(dirname "$0")

[ -f "$M" ] || { echo "fix-prompt.sh: missing $M" >&2; exit 1; }
[ -f "$FINDINGS" ] || { echo "fix-prompt.sh: missing $FINDINGS" >&2; exit 1; }

PROJECT=$(jq -r .project.name "$M")
ABOUT=$(jq -r .project.about "$M")
BLOCK=$(jq -r --arg g "$G" '
  map(select(.group == $g)) | .[0] // empty |
  [.findings[] | select(.severity == "break" or .severity == "risk")] |
  map(
    "### \(.severity | ascii_upcase): \(.title) (\(.target), \(.surface))\n\n"
    + "\(.evidence)\n\n"
    + "- Source: \(.source)\n"
    + (if (.affected | length) > 0 then "- Affected: \(.affected | map("`\(.)`") | join(", "))\n" else "" end)
    + (if .test != "" then "- Suggested test: \(.test)\n" else "" end)
  ) | join("\n")
' "$FINDINGS")

if [ -z "$BLOCK" ]; then
  echo "fix-prompt.sh: group $G has no break or risk findings" >&2
  exit 1
fi

export PROJECT ABOUT GROUP="$G" INTEL FINDINGS_BLOCK="$BLOCK"

# Literal replacement so &, \ and $ in third-party text are never interpreted.
awk 'function put(s, k, v,   i, out) {
       out = ""
       while ((i = index(s, k)) > 0) { out = out substr(s, 1, i - 1) v; s = substr(s, i + length(k)) }
       return out s
     }
     { s = put($0, "{{project}}", ENVIRON["PROJECT"])
       s = put(s, "{{about}}", ENVIRON["ABOUT"])
       s = put(s, "{{group}}", ENVIRON["GROUP"])
       s = put(s, "{{intel}}", ENVIRON["INTEL"])
       print put(s, "{{findings}}", ENVIRON["FINDINGS_BLOCK"]) }' "$D/fix-prompt.md"
