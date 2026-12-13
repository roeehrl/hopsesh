# Releasing hopsesh

A release is built in two places, and no signing key or Apple credential is ever stored
in GitHub:

1. **GitHub Actions** (`.github/workflows/release.yml`), on a `v*` tag: builds the Linux and
   Windows files with GoReleaser, the Windows app with `scripts/build-windows-app.sh` and the
   test bundle with `internal/devtools/testbundle`, records build provenance for each of
   them, and creates a **draft** release.
2. **The maintainer's Mac** (`scripts/release-sign.sh`): verifies that provenance, builds
   the macOS CLI and app from the tagged commit, signs and notarizes them, writes
   `checksums.txt` for every file, signs it with the release key, and uploads the result to
   the draft. A person then reviews and publishes it.

## What a release contains

| File | Made by | Checked by |
|---|---|---|
| `hopsesh_<ver>_linux_*.tar.gz`, `hopsesh_<ver>_windows_*.zip`, `.deb`/`.rpm`/`.apk` | GoReleaser in CI | build provenance (`gh attestation verify`), `checksums.txt` |
| `hopsesh-<ver>-windows-{amd64,arm64}-setup.exe` | `build-windows-app.sh` in CI (NSIS) | build provenance, `checksums.txt`; not code-signed yet (SmartScreen asks) |
| `hopsesh-windows-{amd64,arm64}-setup.exe` | CI (a copy of the above) | same; a stable link: `releases/latest/download/hopsesh-windows-amd64-setup.exe` |
| `hopsesh-<ver>-windows-{amd64,arm64}-app.zip` | `build-windows-app.sh` in CI | build provenance, `checksums.txt`; what the Windows app updates itself from (both programs, and Microsoft's ConPTY in `conpty/`: `conpty.dll`, `x64/OpenConsole.exe`, `arm64/OpenConsole.exe`, `LICENSE-conpty.txt`) |
| `*.sbom.json` | syft in CI | `checksums.txt` |
| `hopsesh-testbundle-<ver>.tar.gz`, `.sha256` | `internal/devtools/testbundle` in CI: the stand-in agents for six platforms, the agents' fixtures, the modules' specs and the contributed payloads ([testbundle/README.md](../testbundle/README.md)) | build provenance (the archive), `checksums.txt`; `release-sign.sh` checks the `.sha256` against the archive |
| `hopsesh_<ver>_darwin_{amd64,arm64}.tar.gz` | `release-sign.sh` | Developer ID signature, notarization, `checksums.txt` |
| `hopsesh-<ver>-macos-universal.dmg` | `release-sign.sh` → `build-macos-app.sh` | Developer ID signature, notarization (stapled), `checksums.txt` |
| `hopsesh-macos-universal.dmg` | `release-sign.sh` (a copy of the above) | same; a stable link for web pages: `releases/latest/download/hopsesh-macos-universal.dmg` |
| `checksums.txt`, `checksums.txt.sig` | `release-sign.sh` | the release key (`packaging/release-key.pub`) |

`hopsesh update`, the apps' own updates and the install scripts accept a download only when
`checksums.txt` is signed by the release key and the file matches it. The macOS app also
requires the same Apple Developer ID team and a notarized app before it replaces itself.
They all read GitHub's "latest release", which never points to a draft or a pre-release.

### Third-party files in the apps

- **Microsoft's ConPTY** (Windows app and installer). `build-windows-app.sh` runs
  `internal/devtools/conptyfetch`, which downloads the `Microsoft.Windows.Console.ConPTY`
  package from NuGet at build time and refuses it unless its SHA-512 matches the version and
  hash pinned in `conptyfetch`. So a release build needs nuget.org, and a bump means changing
  that version and hash (CI's Windows jobs fetch the same pinned package for the tests).
- **xterm.js** (the hopsesh Terminal window, both apps). It is vendored in
  `internal/ui/gui/assets/terminal/vendor` with its licence and a `VERSIONS` manifest, and
  built into the binary, so a release fetches nothing. A bump is a normal pull request: change
  the pinned versions and integrities in `internal/devtools/xtermfetch`, run it, and commit
  the folder (`TestVendoredXterm` checks the files against `VERSIONS`).

## One-time setup on the Mac

**Release key.** The private key stays on the Mac (and in an offline backup):

```sh
mkdir -p ~/.hopsesh-release && chmod 700 ~/.hopsesh-release && cd ~/.hopsesh-release
(umask 077; openssl ecparam -name prime256v1 -genkey -noout -out hopsesh-release.pem)
openssl ec -in hopsesh-release.pem -pubout > hopsesh-release.pub                 # PEM
openssl ec -in hopsesh-release.pem -pubout -outform DER | base64 | tr -d '\n'     # one line
```

The public half is in `packaging/release-key.pub` (PEM), `RELEASE_PUBKEY` in
`scripts/install.sh` (PEM), `$ReleasePubKey` in `scripts/install.ps1` (one line), and the
repository **variable** `HOPSESH_RELEASE_PUBKEY` (one line; CI embeds it in the Linux and
Windows binaries). Rotating the key means changing all four; copies that embed the old key
must then be reinstalled by hand.

**Signing identity.** The "Developer ID Application: Codonic Dev LLC (J9WSQUD2PU)"
certificate in the login keychain (`security find-identity -v -p codesigning`). hopsesh's macOS
releases are signed by that team since 0.9.1 (earlier ones by MKNM96EU7J, which is gone). An
installed copy replaces itself only with one signed by its own team, so `release-sign.sh`
refuses another team's identity, and checks the team of everything it signs. Changing the
team again means every installed Mac copy must be reinstalled by hand.

**Notarization.** An App Store Connect team API key (Developer role is enough; currently
"Codonic release scripts"), stored once as a keychain profile:

```sh
xcrun notarytool store-credentials hopsesh-notary \
  --key ~/.appstoreconnect/private_keys/AuthKey_<id>.p8 --key-id <id> --issuer <issuer-id>
```

The issuer id is shown above the key list in App Store Connect → Users and Access →
Integrations → App Store Connect API.

**Package managers:** the repository secret `TAP_GITHUB_TOKEN` (a token with write access
to `roeehrl/homebrew-tap`, `roeehrl/scoop-bucket` and `roeehrl/winget-pkgs`, the fork of
`microsoft/winget-pkgs`) lets `.github/workflows/packages.yml` publish each release once it
is published: the Homebrew formula `hopsesh` and cask `hopsesh-app`, the Scoop manifest, and a
winget pull request for `roeehrl.hopsesh`. Without it (or with an expired one) the run fails.
Every Monday it runs again for the latest release: it rewrites the tap and the bucket (a
no-op when they are current) and fails when winget still lacks a release older than a week,
so a missed release shows up as a failed run, not as silent drift. The winget step updates a
package already there, so the first version went in by hand (a pull request with its three
manifests). Run the workflow by hand for any release: Actions › packages › Run workflow.

## Cutting a release

Before tagging:

- `main` is green in `ci`, and the latest `nightly` run on `main` is green. The nightly runs
  the app's terminal checks on macOS and Windows; they are the release gate for the hopsesh
  Terminal window. If they are not green, ship with `config.AppResumeDefault = ResumeTerminal`
  (the app then resumes sessions in the user's terminal app until they choose otherwise).
- The release workflow checks the program it built against its own skill
  (`internal/devtools/skillcheck`: commands and flags the skill names, every visible flag
  documented or allowlisted, the command tree equal to `internal/ui/cli/testdata/cli-tree.golden`)
  before it attests anything; `scripts/release-sign.sh` signs only attested files, so a
  failed check leaves a draft that cannot be completed. Fix it on `main` and tag again.
- The real-window specs (`internal/devtools/webtest/real`) run only in CI, on the installed
  apps. `go test ./internal/ui/gui` checks that each Settings tab and heading they look for
  still exists; anything else they drive is checked only there.
- The manual checks the stand-ins can't replace, on the Mac, for what the release touches:
  `scripts/cloud-smoke.sh` (real Claude Code cloud and Codex cloud; it starts paid turns),
  `scripts/iterm-smoke.sh` and `scripts/iterm-api-smoke.sh` (iTerm2), and the app's
  terminal window by hand.

Then:

1. Move the `CHANGELOG.md` entries from "Unreleased" to a `## [X.Y.Z] - date` section
   (leave an empty `## Unreleased` above it, and add the `[X.Y.Z]:` link at the bottom),
   run `scripts/update-plugin.sh` (the plugin in `plugin/` carries this release's skill),
   commit, push. That section becomes the release notes (the workflow fails without it).
2. Tag and push: `git tag -a v0.4.0 -m "hopsesh 0.4.0" && git push origin v0.4.0`
   (use `-s` instead of `-a` if git has a signing key configured; only the repository admin
   can create `v*` tags). The tag also starts `release-tests` (the scenario matrix at
   triple coverage).
3. Wait for the release workflow to finish (`gh run watch`).
4. On the Mac: `scripts/release-sign.sh v0.4.0`. A rehearsal that notarizes nothing and
   uploads nothing: `DRY_RUN=1 scripts/release-sign.sh v0.4.0`. It also checks the test
   bundle's `.sha256` and that the draft is a pre-release exactly when the tag has a suffix.
5. Review the draft on GitHub, then publish: `gh release edit v0.4.0 --draft=false --latest`.
   Then check that the previous release's app updates itself in place to this one, on the
   Mac, in a folder of its own: `scripts/app-update-check.sh v0.3.9` (the tag before). It
   needs the published release, which is why it isn't part of signing; updating another
   machine's app from the app does exactly this there.
6. The website: bump `softwareVersion` in the hopsesh entry of `src/data/apps.ts` in
   [codonic-site](https://github.com/roeehrl/codonic-site) and merge it. It's the only place
   the site writes the version; its download links use `releases/latest/download/…` and
   follow the release by themselves.

To test the whole pipeline without publishing, use a pre-release tag such as
`v0.5.0-rc.1`. A tag with a pre-release suffix (`-rc.N`, `-beta.N`) makes a draft marked as
a **pre-release** (GoReleaser's `release.prerelease: auto`), gets placeholder notes unless
`CHANGELOG.md` has a section for that exact version, and never reaches Homebrew, Scoop or winget. GitHub's "latest release", which `hopsesh update`, the apps and the install scripts
read, never points to a pre-release, so even a published one updates nobody. When you are
done, delete the draft and the tag (`gh release delete v0.5.0-rc.1 --cleanup-tag`).

**Never reuse a tag name, even a deleted test tag.** The Go module proxy and checksum
database cache every version they see, permanently. A
reused name with different contents breaks `go install` for everyone with a checksum
mismatch. Pick the next number instead.

## Verifying a release by hand

```sh
openssl dgst -sha256 -verify packaging/release-key.pub -signature checksums.txt.sig checksums.txt
shasum -a 256 -c checksums.txt --ignore-missing
gh attestation verify hopsesh_0.4.0_linux_amd64.tar.gz --repo roeehrl/hopsesh   # Linux/Windows files
gh attestation verify hopsesh-testbundle-0.4.0.tar.gz --repo roeehrl/hopsesh     # the test bundle
spctl -a -vv -t install hopsesh-0.4.0-macos-universal.dmg                         # macOS app
```
