#!/usr/bin/env bash
# Install dumbpipe (n0-computer/dumbpipe, iroh 1.0) for the cross-runner mesh, checked
# against the release's SHA-256, and put it on PATH for the next steps. On Windows (Git
# Bash) also let its UDP traffic in, so peers can connect directly instead of by relay.
set -euo pipefail
# Not older than v0.40.1: v0.39.0 stops listening, silently, after one failed incoming connection.
V=v0.40.4
case "$(uname -s)-$(uname -m)" in
  Linux-x86_64) A=linux-x86_64 S=579cca9f0a52fe5ffff4e5872afa70c5d7c35f9400e271d5fdfc2f2eb0799d46 E=tar.gz ;;
  Linux-aarch64) A=linux-aarch64 S=71da64f13fec9f429626ea42df36d91fbed3b3b8e8dedd4038f41661d0eed9d7 E=tar.gz ;;
  Darwin-arm64) A=darwin-aarch64 S=5d445cc123d9d615ae12f0e2a8e98d256cbc0692ff43b44d7418df6abccb6a77 E=tar.gz ;;
  Darwin-x86_64) A=darwin-x86_64 S=4152777ec2a53aa625db23eaeb0315d01f8c06074c7564f0970f079a5ca60c99 E=tar.gz ;;
  MINGW*-x86_64 | MSYS*-x86_64) A=windows-x86_64 S=aee3d236629c7d6858a41880b82e840a374ad69080adc004ef94834114f5a10a E=zip ;;
  *) echo "no dumbpipe build for $(uname -s)-$(uname -m)" >&2; exit 1 ;;
esac
DEST="${RUNNER_TEMP:-/tmp}/dumbpipe"
mkdir -p "$DEST"
F="$DEST/dumbpipe.$E"
curl -fsSL --retry 3 -o "$F" "https://github.com/n0-computer/dumbpipe/releases/download/$V/dumbpipe-$V-$A.$E"
# From stdin: Git Bash's sha256sum escapes a path with backslashes (and the hash with it).
if command -v sha256sum >/dev/null; then got=$(sha256sum < "$F" | cut -d' ' -f1); else got=$(shasum -a 256 < "$F" | cut -d' ' -f1); fi
[ "$got" = "$S" ] || { echo "dumbpipe checksum mismatch: $got" >&2; exit 1; }
# Windows runner images no longer ship unzip in Git Bash; PowerShell can always extract.
if [ "$E" = zip ]; then
  if command -v unzip >/dev/null; then
    unzip -q -o "$F" -d "$DEST"
  else
    powershell -NoProfile -Command "Expand-Archive -Force -LiteralPath '$(cygpath -w "$F")' -DestinationPath '$(cygpath -w "$DEST")'"
  fi
else
  tar -xzf "$F" -C "$DEST"
fi
BIN=$(find "$DEST" -type f \( -name dumbpipe -o -name dumbpipe.exe \) | head -n 1)
[ -n "$BIN" ] || { echo "no dumbpipe binary in the archive" >&2; exit 1; }
chmod +x "$BIN"
echo "dumbpipe $V at $BIN"
dir=$(dirname "$BIN")
if [ -n "${GITHUB_PATH:-}" ]; then
  if command -v cygpath >/dev/null; then cygpath -w "$dir" >> "$GITHUB_PATH"; else echo "$dir" >> "$GITHUB_PATH"; fi
fi
if [ "$E" = zip ]; then
  win=$(cygpath -w "$BIN")
  powershell -NoProfile -Command "New-NetFirewallRule -DisplayName dumbpipe -Direction Inbound -Program '$win' -Action Allow -Protocol UDP | Out-Null"
fi
