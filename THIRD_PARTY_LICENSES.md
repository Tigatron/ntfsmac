# Third-party licenses and source distribution

**ntfsgo is a fork of [khr898/ntfsmac](https://github.com/khr898/ntfsmac)** (MIT License, Copyright (c) 2026 Kaveen (khr898)). The original project code, our modifications and new ntfsgo code remain under the [MIT License](LICENSE). Retain both copyright notices and the full permission notice when copying or redistributing that code. Third-party code keeps its own terms, including changes to components covered by copyleft licenses.

## Host tools and guest operating system

The macOS app, helper and CLI aggregate the following components. The host launches separate executables. The guest runs in its own VM. The build pins are recorded in [`build/sources.lock`](build/sources.lock) and the pinned submodule's Cargo lockfiles.

| Component | License | Source and boundary |
| --- | --- | --- |
| [anylinuxfs](https://github.com/nohajc/anylinuxfs) | GPL-3.0 | Built from the pinned `vendor/src/anylinuxfs` submodule in a scratch copy with repository patches. `vendor/bin/anylinuxfs` runs as a separate process. Its license is in `vendor/src/anylinuxfs/LICENSE`. Supply the exact corresponding source including modifications and build scripts for distributed binaries. |
| Linux kernel via [nohajc/libkrunfw](https://github.com/nohajc/libkrunfw/releases) | GPL-2.0 | `build/fetch-prebuilt.sh` retrieves the pinned kernel image and modules from nohajc's fork. They boot inside the microVM. Provide matching kernel and module source, configuration, changes and build scripts under the applicable GPL terms. |
| [libkrun](https://github.com/containers/libkrun) | Apache-2.0 | Hypervisor runtime from `stable-1.19.x`, pinned through Cargo. It is a dependency of `anylinuxfs` and `vmrunner-sys` and compiled into the backend. |
| [vmnet-helper](https://github.com/nirs/vmnet-helper/releases) | Apache-2.0 | The v0.12.0 executable is pre-signed upstream (ad-hoc) with `com.apple.security.virtualization` set to `true`. Do not re-sign it without preserving this entitlement. It is fetched into `vendor/bin/vmnet-helper` and launched separately for the host-only bridge. |
| [Alpine Linux rootfs](https://hub.docker.com/_/alpine) | Mixed, per package | `build/init-rootfs.sh` checks the pinned arm64 manifest. The runtime uses a digest-only reference. See [`build/alpine-packages.trimmed.txt`](build/alpine-packages.trimmed.txt), [the build audit](build/AUDIT.md) and the [Alpine package index](https://pkgs.alpinelinux.org/packages). |

The macOS clients communicate with the external backend through process invocation and with the guest over NFS. They do not link the GPL backend, Linux kernel or guest packages into the MIT host code. This aggregation leaves the source and notice requirements for each distributed component in force. For Apache-2.0 components, include the license, retain the applicable attribution and NOTICE material and mark changes to modified files.

## Bundled guest and corresponding source

`build/build-guest.sh` prepares the offline guest (`libexec/ntfsmac/guest/guest.tar.xz` in the internal runtime layout) and generates [`build/guest.lock`](build/guest.lock) and [`build/guest-manifest.txt`](build/guest-manifest.txt). The manifest identifies the exact package versions. Packages including `ntfs-3g`, `nfs-utils` and `busybox` have GPL obligations.

For every release distributing a guest, run `build/guest-source.sh` against the matching manifest. Publish **`ntfsgo-guest-source.tar`** alongside the binary assets as a separate download. Include the Alpine `aports` recipes, patches, upstream source archives and scripts needed to reproduce the distributed packages. `SOURCES.txt` records the `aports` commit. Check completeness and availability before distribution. The guest archive alone does not cover the separate anylinuxfs or kernel source obligations.

## Go Core and desktop dependencies

Go dependencies can be linked into the binaries that use them. Include the license texts, copyright notices, conditions and disclaimers from the exact versions distributed in source and binary distributions.

| Module | License | Use |
| --- | --- | --- |
| [golang.org/x/text](https://pkg.go.dev/golang.org/x/text) | [BSD-3-Clause](https://go.googlesource.com/text/+/refs/heads/master/LICENSE) | Unicode handling in Go Core |
| [golang.org/x/sys](https://pkg.go.dev/golang.org/x/sys) | [BSD-3-Clause](https://go.googlesource.com/sys/+/refs/heads/master/LICENSE) | Operating system interfaces for Go Core |
| [howett.net/plist](https://pkg.go.dev/howett.net/plist@v1.0.1) | [BSD-2-Clause](https://github.com/DHowett/go-plist/blob/v1.0.1/LICENSE) | Decode diskutil property lists in Go Core |
| [github.com/egoist/mygo v1.0.0-beta.15](https://github.com/egoist/mygo/tree/v1.0.0-beta.15) | MIT | Embedded desktop, tray and native window integration |
| [github.com/go-text/typesetting v0.3.5](https://github.com/go-text/typesetting/tree/v0.3.5) | [Unlicense OR BSD-3-Clause](https://github.com/go-text/typesetting/blob/v0.3.5/LICENSE) | Unicode text segmentation through MyGo UI |
| [github.com/ebitengine/purego v0.11.1](https://github.com/ebitengine/purego/tree/v0.11.1) | Apache-2.0 | Native calls through MyGo |
| [github.com/cloudflare/circl v1.6.2](https://github.com/cloudflare/circl/tree/v1.6.2) | BSD-3-Clause | Transitive MyGo dependency |
| [golang.org/x/crypto](https://pkg.go.dev/golang.org/x/crypto), [x/image](https://pkg.go.dev/golang.org/x/image) | BSD-3-Clause | Transitive Go modules pinned in `go.mod` |

Redistributors are responsible for the licenses of all artifacts they ship, including transitive dependencies. Verify each release's exact sources, licenses and notices. A link to an upstream repository alone does not discharge a corresponding-source obligation.

### MyGo v1.0.0-beta.15

```text
MIT License

Copyright (c) 2026 MyGo contributors

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```
