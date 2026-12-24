# Contributing

## Before you start

Start with the [roadmap](README.md#roadmap), [development constraints](CLAUDE.md) and
[security policy](SECURITY.md). The app and CLI share user data. Keep updates and removal
scoped to this fork, including when testing alongside an upstream installation.

## Setup

- Apple Silicon Mac, macOS 13.0+. No Intel fallback is supported or planned.
- From a checkout of the [fork](https://github.com/Tigatron/ntfsmac), run
  `git submodule update --init --recursive` to initialize `vendor/src/anylinuxfs`.
- Build the backend with `build/build-all.sh` before using `./install.sh` for a local shell CLI install.
- The Linux guest (`vendor/guest/guest.tar.xz`) isn't in git. Without it, `./install.sh` still
  works and the first mount downloads Alpine instead. To bundle it like a release does (offline
  first mount, and required by `./build.command`), run `build/build-all.sh`, then
  `build/build-guest.sh`. It boots the guest once on this Mac, so it needs network access and
  a Mac that allows virtualization (not inside a VM). Behind a proxy, export `HTTPS_PROXY` (or
  `NTFSMAC_PROXY`) first: the build passes it to the Alpine image pull and to `apk` in the
  guest. It empties logs and caches, refuses to archive a guest that holds
  your home path, user or host name, or a URL with a password, and gives the same sha256 for
  the same guest. If `build/guest.lock` then changes, you built a different guest from the
  committed one: don't commit it unless you're releasing.
- Use Go 1.27.5 and Swift 6. Run `go run -mod=readonly ./cmd/ntfsgo --demo` for a desktop preview. The workbench and tray use native `mygo/ui` controls written in Go. Keep `resources/tray.png` and `internal/desktop/assets/tray.png` identical.
- `swift build` builds the helper and bridge. After preparing the guest and backend, `build/package-app.sh` builds the Go executable, pins the runtime manifest in a second Swift build and signs all three executables. The app uses `resources/Info.plist` and `resources/AppIcon.icns`.
- Interactive release build: double-click `build.command`, or run
  `./build.command [cli|gui|both]`. It reuses the repository's existing build scripts and
  writes verified CLI and/or GUI artifacts under `dist/`; it does not install them. Missing
  command-line dependencies are offered for installation only after explicit confirmation;
  full Xcode remains an Apple/App Store installation.

## Testing

- Run `swift test`, `go vet -mod=readonly ./...`, `CGO_ENABLED=0 go test -mod=readonly -count=1 ./...` and `CGO_ENABLED=1 go test -mod=readonly -race -count=1 ./...`. The top-level `vendor/` stores backend artifacts. Leave it intact.
- Verify `codesign --verify --strict --deep --all-architectures dist/NTFSGo.app`. Run its `Contents/MacOS/NTFSGo` with `--demo --inspect`, `--cli list --json` and `--cli diagnose --json`. Keep device listings private.
- Use `bats tests/cli/runtime-alpine.bats` with the relevant test files. Some packaging tests require built backend binaries.
- Follow [the live test guide](tests/live/README.md) for tests requiring a physical drive.

## Making changes

- Update the docs and relevant tests when changing CLI or app behavior.
- Every mount/unmount/pf/route control change must keep going through the SMJobBless XPC
  helper — see [`SECURITY.md`](SECURITY.md).
- Device identifiers must stay validated against `^disk[0-9]+(s[0-9]+)?$` in both CLI and
  GUI/helper before any shell invocation.

## Releasing

1. Rebuild the guest before the first ntfsgo release, whenever the runtime marker, Alpine pin or the package set changes, and whenever Alpine
   publishes a security advisory for a package in `build/guest-manifest.txt`:
   `build/build-guest.sh` (needs this Mac's hypervisor and network), then
   `build/guest-source.sh`. Commit the new `build/guest.lock` and `build/guest-manifest.txt`.
2. `./build.command both`. Packaging refuses to run without a guest that matches
   `build/guest.lock` and this checkout's runtime version.
3. Name the CLI archive `ntfsgo-cli-v<version>.tar.gz` and keep `NTFSGo.dmg`.
   Use `CFBundleShortVersionString.CFBundleVersion` from `resources/Info.plist` for `<version>`. Keep `helper/Info.plist` in sync.
   Before enabling updates, provision the fork's release verification key, rebuild and test
   the offline Ed25519 signature. Attach `NTFSGo.dmg.sig` beside the DMG and CLI archive.
   Include `vendor/guest/ntfsgo-guest-source.tar`, corresponding backend and kernel sources,
   license texts and notices as described in [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
4. If maintaining a tap, update its checkout with
   `build/update-tap.sh --tap ../homebrew-ntfsgo --version <version> --cli <tarball> --dmg <dmg>`.
   It checks the CLI tarball carries the guest and not the source bundle, and edits only the tap
   checkout. Run the tap's `bats tests`, then commit and push it yourself.

## Pull requests

- Conventional commit-style messages (`feat:`, `fix:`, `refactor:`, …).
- Note which roadmap phase the change addresses and which checks you ran.
- Security-sensitive changes (XPC helper, privilege boundary, pf/route handling) should call
  that out explicitly in the PR description.
