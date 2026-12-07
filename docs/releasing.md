# Releasing FireControl

A release is built by [GoReleaser](https://goreleaser.com) from [`.goreleaser.yaml`](../.goreleaser.yaml). Pushing a tag that starts with `v` runs [`.github/workflows/release.yml`](../.github/workflows/release.yml), which publishes:

- a GitHub release with `.tar.gz` archives for Linux (amd64, arm64, 32-bit ARM) and macOS (Intel and Apple silicon), and `checksums.txt`;
- `.deb` packages for Debian, Ubuntu and Raspberry Pi OS, on `amd64`, `arm64` (64-bit Raspberry Pi OS) and `armhf` (32-bit Raspberry Pi OS, built for ARMv6 so it runs on every 32-bit Raspberry Pi);
- a Homebrew cask, `Casks/firecontrol.rb`, pushed to the `ivanvanderbyl/homebrew-tap` repository.

Every pull request also runs the same build without publishing anything ([`ci.yml`](../.github/workflows/ci.yml)).

## One-time setup

1. **Create the tap.** Create a public repository named `homebrew-tap` under `ivanvanderbyl`, with at least one commit. Users then run `brew install ivanvanderbyl/tap/firecontrol`.
2. **Create a token for it.** A fine-grained personal access token whose only access is the `homebrew-tap` repository, with Contents set to read and write. The workflow's own token cannot push to another repository.
3. **Save the token** as an Actions secret named `HOMEBREW_TAP_GITHUB_TOKEN` in the `firecontrol` repository.

Without the token, the release fails when it reaches the tap.

## Publishing a release

Merge to `main` first, then tag the merge commit:

```bash
git tag v1.0.0
git push origin v1.0.0
```

A tag with a suffix, such as `v1.0.0-rc1`, is published as a pre-release and does not update the tap.

## Trying the build without publishing

```bash
goreleaser release --snapshot --clean --skip=publish
ls dist
```

`dist/` then holds the archives, the three `.deb` files and `dist/homebrew/Casks/firecontrol.rb`. Install a package with `sudo apt install ./dist/firecontrol_*_<arch>.deb`.

## What the `.deb` does

The package installs `/usr/bin/firecontrol` and the systemd unit `firecontrol.service`. The scripts are in [`packaging/`](../packaging).

- **Fresh install.** It writes `/etc/default/firecontrol` (readable by root only) with a random 8-digit HomeKit setup code, prints the code, then enables and starts the service. The code is never one that HomeKit rejects as too easy to guess, and never the public default.
- **Upgrade.** `/etc/default/firecontrol` is never touched, so the code is kept, and the service is restarted if it was running. The pairing lives in `/var/lib/firecontrol`, which the package does not touch.
- **A hand-installed copy.** If `/etc/systemd/system/firecontrol.service` is exactly the unit this project used to ship (it runs `/usr/local/bin/firecontrol start-homekit-accessory --data-dir /var/lib/firecontrol`), it is moved to `firecontrol.service.pre-package`, and the service keeps its enabled and running state. Any other file is left alone, with a warning.
- **Remove and purge.** Removing stops and disables the service and keeps the setup code. Purging deletes the setup code. Neither deletes `/var/lib/firecontrol`.

## Not set up

- **An apt repository.** The `.deb` files are only attached to the GitHub release, so people install them with `sudo apt install ./firecontrol_<version>_<arch>.deb`. `sudo apt install firecontrol` on its own needs a hosted apt repository and a signing key, which do not exist yet. Either host the repository yourself, for example static files on GitHub Pages built with `reprepro` or `aptly`, or use a hosted service such as Cloudsmith, packagecloud or Gemfury.
- **Apple signing.** The macOS binaries are not signed or notarized, which needs a paid Apple Developer account. The cask removes the quarantine flag after install so macOS lets the binary run. Without that, macOS refuses to run it.
- **A macOS background service.** The Homebrew install only provides the command; the caveats tell people to run it in a terminal.
