#!/usr/bin/env bash
# Install the unified Grok Build CLI (grok) and the live agent-host-harness bundle
# without signing in, for CI: the nightly real-agent job and the weekly drift probe.
# Nothing here runs grok install, modifies shell profiles, or touches the user's HOME.
#
#   scripts/install-grok.sh [VERSION|latest] [FOLDER]
#
# puts:
#   FOLDER/bin/grok                   (SHA-256 checked against the published .sha256)
#   FOLDER/bin/harness-manifest.json  (live agent-host-harness stable manifest)
#   FOLDER/bin/agent-harness.cjs      (SHA-256 checked against harness-manifest.json)
#
# FOLDER defaults to $RUNNER_TEMP/grok, else /tmp/grok. Adds FOLDER/bin to $GITHUB_PATH
# and GROK_CLI_VERSION to $GITHUB_ENV when set, and prints FOLDER/bin on stdout.
#
# Test knobs:
#   GROK_CLI_BASE      replaces https://x.ai/cli/unified (disables GCS fallback)
#   GROK_HARNESS_CDN   replaces https://downloads.cursor.com/agent-host-harness
set -euo pipefail

VERSION=${1:-latest}
DEST=${2:-${RUNNER_TEMP:-/tmp}/grok}
CLI_PRIMARY=${GROK_CLI_BASE:-https://x.ai/cli/unified}
CLI_FALLBACK=https://storage.googleapis.com/grok-build-public-artifacts/cli/unified
if [ -n "${GROK_CLI_BASE:-}" ]; then
  CLI_FALLBACK=$GROK_CLI_BASE
fi
HARNESS_CDN=${GROK_HARNESS_CDN:-https://downloads.cursor.com/agent-host-harness}
HARNESS_CDN=${HARNESS_CDN%/}
SEMVER='^[0-9]+\.[0-9]+\.[0-9]+$'

case "$(uname -s)-$(uname -m)" in
  Linux-x86_64 | Linux-amd64) PLAT=linux-x86_64 ;;
  Linux-aarch64 | Linux-arm64) PLAT=linux-aarch64 ;;
  Darwin-arm64) PLAT=macos-aarch64 ;;
  Darwin-x86_64) PLAT=macos-x86_64 ;;
  *) echo "install-grok: no grok build for $(uname -s)-$(uname -m) here" >&2; exit 1 ;;
esac

# pinned VERSION PLATFORM: sha256 of a tested unified CLI release, or nothing.
pinned() {
  case "${1}/${2}" in
    2.0.25/linux-x86_64) echo "beab55874d800d0c12946f349f2508e83c64cf4773c03f377611dafcf30e6f6f" ;;
    2.0.25/linux-aarch64) echo "c44083e5302bb9eae96ab6d2a8b6509d26e871dec356832dd3e60c4cbf7f4f0e" ;;
    2.0.25/macos-aarch64) echo "56a61d1d2a0636ef581fa187f9e1eaf13d707576035c8bfb06453c6737428ad6" ;;
    2.0.25/macos-x86_64) echo "f446db804e8bf2384a7cdb6d72dbd1c0974f1cdb677ecaf03e68e9eba9c20bc9" ;;
  esac
}

sha256_of() {
  if command -v sha256sum > /dev/null 2>&1; then
    sha256sum < "$1" | cut -d' ' -f1
  else
    shasum -a 256 < "$1" | cut -d' ' -f1
  fi
}

json_field() {
  local file=$1 expr=$2
  if command -v jq > /dev/null 2>&1; then
    jq -r "${expr} // empty" "$file"
  else
    python3 -c '
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    d = json.load(f)
for k in sys.argv[2].split("."):
    if isinstance(d, dict):
        d = d.get(k)
    else:
        d = None
        break
if d is not None:
    print(d)
' "$file" "$expr"
  fi
}

BASE=$CLI_PRIMARY
if [ "$VERSION" = latest ]; then
  if ! latest=$(curl -fsSL --retry 3 --max-time 60 "${BASE}/latest" 2> /dev/null); then
    BASE=$CLI_FALLBACK
    latest=$(curl -fsSL --retry 3 --max-time 60 "${BASE}/latest") || {
      echo "install-grok: could not read latest version from ${CLI_PRIMARY}/latest or ${CLI_FALLBACK}/latest" >&2
      exit 1
    }
  fi
  VERSION=$(printf '%s' "$latest" | tr -d '\r' | head -n 1 | tr -d '[:space:]')
  if [[ ! "$VERSION" =~ $SEMVER ]]; then
    echo "install-grok: unexpected latest version: ${VERSION}" >&2
    exit 1
  fi
  WANT=$(curl -fsSL --retry 3 --max-time 60 "${BASE}/agent-host-${VERSION}-${PLAT}.sha256" 2> /dev/null | cut -d' ' -f1 | tr -d '[:space:]') || WANT=""
  if [ -z "$WANT" ]; then
    echo "install-grok: missing sha256 for agent-host-${VERSION}-${PLAT} at ${BASE}" >&2
    exit 1
  fi
  if pin=$(pinned "$VERSION" "$PLAT") && [ -n "$pin" ] && [ "$pin" != "$WANT" ]; then
    echo "install-grok: remote sha256 for ${VERSION} (${PLAT}) differs from pinned checksum" >&2
    exit 1
  fi
else
  WANT=$(pinned "$VERSION" "$PLAT")
  if [ -z "$WANT" ]; then
    echo "install-grok: grok ${VERSION} is not pinned here for ${PLAT} (pinned: 2.0.25); use latest" >&2
    exit 1
  fi
  if ! curl -fsSL --head --max-time 30 "${BASE}/agent-host-${VERSION}-${PLAT}.sha256" > /dev/null 2>&1; then
    BASE=$CLI_FALLBACK
  fi
fi

OBJ="agent-host-${VERSION}-${PLAT}"
URL_BASE="${BASE}/${OBJ}"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fetch_compressed() {
  local url=$1 tmp=$2 out=$3
  shift 3
  if ! curl -fsSL --retry 3 --max-time 600 -o "$tmp" "$url" 2> /dev/null; then
    return 1
  fi
  local max=$((512 * 1024 * 1024))
  if (set -o pipefail; "$@" < "$tmp" 2> /dev/null | head -c "$max" > "$out"); then
    [ -s "$out" ] && return 0
  fi
  rm -f "$out"
  return 1
}

BIN="$work/grok"
if command -v zstd > /dev/null 2>&1 && fetch_compressed "${URL_BASE}.zst" "$work/grok.zst" "$BIN" zstd -q -dc; then
  :
elif command -v gzip > /dev/null 2>&1 && fetch_compressed "${URL_BASE}.gz" "$work/grok.gz" "$BIN" gzip -dc; then
  :
else
  curl -fsSL --retry 3 --max-time 600 -o "$BIN" "$URL_BASE"
fi

GOT=$(sha256_of "$BIN")
if [ "$GOT" != "$WANT" ]; then
  echo "install-grok: SHA-256 mismatch for ${OBJ}: got ${GOT}, want ${WANT}" >&2
  exit 1
fi

# Fetch the live agent-host-harness manifest and entry bundle (SHA-256 verified).
LATEST_JSON="$work/latest.json"
MANIFEST_JSON="$work/harness-manifest.json"
HARNESS_CJS="$work/agent-harness.cjs"
curl -fsSL --retry 3 --max-time 60 -o "$LATEST_JSON" "${HARNESS_CDN}/channels/stable/latest.json"
GEN=$(json_field "$LATEST_JSON" '.generation')
if [[ ! "$GEN" =~ ^[0-9a-f]{64}$ ]]; then
  echo "install-grok: unexpected agent-host-harness generation: ${GEN}" >&2
  exit 1
fi
curl -fsSL --retry 3 --max-time 60 -o "$MANIFEST_JSON" "${HARNESS_CDN}/generations/${GEN}/manifest.json"
if command -v jq > /dev/null 2>&1; then
  HWANT=$(jq -r '.files["agent-harness.cjs"].sha256 // empty' "$MANIFEST_JSON")
else
  HWANT=$(python3 -c '
import json, sys
with open(sys.argv[1], "r", encoding="utf-8") as f:
    d = json.load(f)
print(d.get("files", {}).get("agent-harness.cjs", {}).get("sha256", ""))
' "$MANIFEST_JSON")
fi
if [[ ! "$HWANT" =~ ^[0-9a-f]{64}$ ]]; then
  echo "install-grok: harness manifest missing agent-harness.cjs sha256" >&2
  exit 1
fi
curl -fsSL --retry 3 --max-time 300 -o "$HARNESS_CJS" "${HARNESS_CDN}/generations/${GEN}/agent-harness.cjs"
HGOT=$(sha256_of "$HARNESS_CJS")
if [ "$HGOT" != "$HWANT" ]; then
  echo "install-grok: SHA-256 mismatch for agent-harness.cjs: got ${HGOT}, want ${HWANT}" >&2
  exit 1
fi

mkdir -p "$DEST/bin"
install -m 0755 "$BIN" "$DEST/bin/grok"
install -m 0644 "$MANIFEST_JSON" "$DEST/bin/harness-manifest.json"
install -m 0644 "$HARNESS_CJS" "$DEST/bin/agent-harness.cjs"
echo "install-grok: grok ${VERSION} (${PLAT}) + harness ${GEN:0:12} at ${DEST}/bin, SHA-256 checked" >&2
if [ -n "${GITHUB_PATH:-}" ]; then echo "${DEST}/bin" >> "$GITHUB_PATH"; fi
if [ -n "${GITHUB_ENV:-}" ]; then echo "GROK_CLI_VERSION=${VERSION}" >> "$GITHUB_ENV"; fi
echo "${DEST}/bin"
