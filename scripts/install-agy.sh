#!/usr/bin/env bash
# Install Google Antigravity's CLI (agy) without signing in, for CI: the nightly
# real-agent job and the weekly drift probe. Nothing here runs agy.
#
#   scripts/install-agy.sh [VERSION|latest] [FOLDER]
#
# puts the program at FOLDER/bin/agy (FOLDER defaults to $RUNNER_TEMP/agy, else
# /tmp/agy), adds FOLDER/bin to $GITHUB_PATH and AGY_VERSION to $GITHUB_ENV when there are
# those, and prints FOLDER/bin.
#
# Where it comes from: Antigravity's own installer (https://antigravity.google/cli/install.sh,
# linked from https://antigravity.google/docs/getting-started) reads a manifest per
# platform from Google's release server, {version, url, sha512}, downloads the url from
# Google's public bucket and checks its SHA-512 against the manifest. This script does the
# same without the installer's last step (`agy install`, which edits shell profiles):
#   - latest: the manifest's version, url and SHA-512. The url must be in Google's public
#     antigravity-cli bucket. When the manifest names a version pinned below, its url and
#     SHA-512 must also be the pinned ones.
#   - a pinned VERSION: the url and SHA-512 recorded below, checked when the version was
#     tested (as scripts/mesh/install-dumbpipe.sh pins dumbpipe). Google publishes no
#     signature to verify; the SHA-512 over HTTPS from Google's own server is what its
#     installer trusts.
# agy updates itself in the background "during regular runs"; CI only runs --version,
# help and `conversations list` with it, in a home of its own.
#
# Test knobs (the script's own tests): AGY_MANIFEST_BASE replaces the release server,
# AGY_URL_PREFIX the bucket prefix a url must start with.
set -euo pipefail
VERSION=${1:-latest}
DEST=${2:-${RUNNER_TEMP:-/tmp}/agy}
MANIFEST_BASE=${AGY_MANIFEST_BASE:-https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests}
URL_PREFIX=${AGY_URL_PREFIX:-https://storage.googleapis.com/antigravity-public/antigravity-cli/}

case "$(uname -s)-$(uname -m)" in
  Linux-x86_64 | Linux-amd64) P=linux_amd64 ;;
  Linux-aarch64 | Linux-arm64) P=linux_arm64 ;;
  Darwin-arm64) P=darwin_arm64 ;;
  Darwin-x86_64) P=darwin_amd64 ;;
  *) echo "install-agy: no agy build for $(uname -s)-$(uname -m) here" >&2; exit 1 ;;
esac
if [ "$P" = linux_amd64 ] && { [ -f /lib/libc.musl-x86_64.so.1 ] || grep -q musl <<< "$(ldd /bin/ls 2>&1)"; }; then P=linux_amd64_musl; fi

# pinned VERSION PLATFORM: "url sha512" of a tested version, or nothing.
pinned() {
  case "$1/$2" in
    1.5.30/linux_amd64) echo "${URL_PREFIX}1.5.30-6546581994995712/linux-x64/cli_linux_x64.tar.gz de52a594377781005cf96e28736e15f9e198abec6c473a366ada3c96072798d37a6327c8af4e6297e9bada5f3a1419c686588d85d09ac59a38335525d99dc868" ;;
    1.5.30/linux_arm64) echo "${URL_PREFIX}1.5.30-6546581994995712/linux-arm/cli_linux_arm64.tar.gz 9d8cd240217558b6bfd78d1128f61972266e2da8461f1c0a099e211042847863c50bc9873232f3927b123901585faa8513375b614cd4318817452b41562f0e83" ;;
    1.5.30/linux_amd64_musl) echo "${URL_PREFIX}1.5.30-6546581994995712/linux-x64-musl/cli_linux_x64_musl.tar.gz a0e4dca2cfb9b745bc8ece3724529438ab9ec970b316c97d4765e0bee8d018425d466892d5e31e415615849143858a9cd0935ebfdfb4a295ccc9e8bd1562ba6c" ;;
    1.5.30/darwin_arm64) echo "${URL_PREFIX}1.5.30-6546581994995712/darwin-arm/cli_mac_arm64.tar.gz e6fcb2c45c73fb3865dd7e15c41a42d93c2d20133dd99899f74e369f9e2580a40cd42b231c047948e2d41aef7400808a6a64b65002a321a5ae330f6c64c039c6" ;;
    1.5.30/darwin_amd64) echo "${URL_PREFIX}1.5.30-6546581994995712/darwin-x64/cli_mac_x64.tar.gz 8ac994f0f24e0817e5641ebfd51517d392f629570f8462cbdbc08a26df79609bdc939806670ce1e10fa0dd44d1e26f528b85f4fffd3b5812088cca99cbfadfec" ;;
  esac
}

# field NAME: a string field of the manifest on stdin.
field() { sed -n 's/.*"'"$1"'"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1; }

if [ "$VERSION" = latest ]; then
  manifest=$(curl -fsSL --retry 3 --max-time 60 "$MANIFEST_BASE/$P.json") || { echo "install-agy: could not read the release manifest for $P" >&2; exit 1; }
  VERSION=$(printf '%s' "$manifest" | tr -d '\n' | field version)
  URL=$(printf '%s' "$manifest" | tr -d '\n' | field url)
  SUM=$(printf '%s' "$manifest" | tr -d '\n' | field sha512)
  if [ -z "$VERSION" ] || [ -z "$URL" ] || [ -z "$SUM" ]; then
    echo "install-agy: the release manifest has no version, url or sha512" >&2
    exit 1
  fi
  if pin=$(pinned "$VERSION" "$P") && [ -n "$pin" ] && [ "$pin" != "$URL $SUM" ]; then
    echo "install-agy: the release manifest's $VERSION is not the one pinned here (url or SHA-512 differ)" >&2
    exit 1
  fi
else
  pin=$(pinned "$VERSION" "$P")
  [ -n "$pin" ] || { echo "install-agy: agy $VERSION is not pinned here for $P (pinned: 1.5.30); use latest" >&2; exit 1; }
  URL=${pin% *}
  SUM=${pin#* }
fi
case "$URL" in
  "$URL_PREFIX"*) ;;
  *) echo "install-agy: refusing a download outside $URL_PREFIX: $URL" >&2; exit 1 ;;
esac
case "$VERSION" in
  *[!0-9.]* | "") echo "install-agy: unexpected version $VERSION" >&2; exit 1 ;;
esac

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
F="$work/agy.payload"
curl -fsSL --retry 3 --max-time 600 -o "$F" "$URL"
if command -v sha512sum > /dev/null; then got=$(sha512sum < "$F" | cut -d' ' -f1); else got=$(shasum -a 512 < "$F" | cut -d' ' -f1); fi
[ "$got" = "$SUM" ] || { echo "install-agy: SHA-512 mismatch for $URL: $got" >&2; exit 1; }
mkdir -p "$DEST/bin"
case "$URL" in
  *.tar.gz)
    tar -xzf "$F" -C "$work" antigravity
    install -m 0755 "$work/antigravity" "$DEST/bin/agy"
    ;;
  *) install -m 0755 "$F" "$DEST/bin/agy" ;;
esac
echo "install-agy: agy $VERSION ($P) at $DEST/bin/agy, SHA-512 checked" >&2
if [ -n "${GITHUB_PATH:-}" ]; then echo "$DEST/bin" >> "$GITHUB_PATH"; fi
if [ -n "${GITHUB_ENV:-}" ]; then echo "AGY_VERSION=$VERSION" >> "$GITHUB_ENV"; fi
echo "$DEST/bin"
