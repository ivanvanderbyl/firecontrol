# Releasing FireControl

Every pull request merged into `main` is released: [`.github/workflows/tag-merged-pr.yml`](../.github/workflows/tag-merged-pr.yml) tags the merge commit with the next patch version, then runs [`.github/workflows/release.yml`](../.github/workflows/release.yml). That builds the release with [GoReleaser](https://goreleaser.com) from [`.goreleaser.yaml`](../.goreleaser.yaml) and publishes:

- a GitHub release with `.tar.gz` archives for Linux (amd64, arm64, 32-bit ARM) and macOS (Intel and Apple silicon), and `checksums.txt`;
- `.deb` packages for Debian, Ubuntu and Raspberry Pi OS, on `amd64`, `arm64` (64-bit Raspberry Pi OS) and `armhf` (32-bit Raspberry Pi OS, built for ARMv6 so it runs on every 32-bit Raspberry Pi);
- a Homebrew cask, `Casks/firecontrol.rb`, pushed to the `ivanvanderbyl/homebrew-tap` repository, once the tap is set up.

Every pull request also runs the same build without publishing anything ([`ci.yml`](../.github/workflows/ci.yml)).

## One-time setup for Homebrew

1. **Create the tap.** Create a public repository named `homebrew-tap` under `ivanvanderbyl`, with at least one commit. Users then run `brew install ivanvanderbyl/tap/firecontrol`.
2. **Create a token for it.** A fine-grained personal access token whose only access is the `homebrew-tap` repository, with Contents set to read and write. The workflow's own token cannot push to another repository.
3. **Save the token** as an Actions secret named `HOMEBREW_TAP_GITHUB_TOKEN` in the `firecontrol` repository.

Without the secret, a release is still published, and the cask is built but not pushed to the tap.

## Publishing a release

Merge a pull request into `main`. Nothing else is needed.

- **The version.** The [`release-tag` action](https://github.com/ivanvanderbyl/release-tag) finds the highest version tag in the configured major line (currently `0`) and adds one to the patch number, so the release after `v0.1.0` is `v0.1.1`. Tags with a suffix are ignored. GoReleaser publishes the GitHub release and its packages.
- **The preview.** While a pull request is open, the summary of its "Tag merged PRs" run says which tag it will get.
- **Pull requests from forks.** GitHub gives their workflow runs a read-only token, so the tag cannot be pushed and the run fails. Tag the merge commit by hand, as below.
- **A release that failed.** Run the failed jobs again from the run's page. A merge commit that already has its tag keeps it, so the same version is released. If the failed run had already uploaded files, delete that GitHub release first and keep the tag, because GoReleaser does not replace files that exist.

To start a new minor version, push its first tag yourself. A tag that a person pushes also runs the release workflow, and later merges count up from it:

```bash
git tag v0.2.0 origin/main
git push origin v0.2.0
```

To start a new major version, set the action's `major` input in both tag jobs. If the new major has no tags, the first merge starts at `v<major>.0.0`.

A tag with a suffix, such as `v1.0.0-rc1`, is published as a pre-release and does not update the tap.

## Trying the build without publishing

```bash
goreleaser release --snapshot --clean --skip=publish
ls dist
```

`dist/` then holds the archives, the three `.deb` files and `dist/homebrew/Casks/firecontrol.rb`. Install a package with `sudo apt install ./dist/firecontrol_*_<arch>.deb`.

## What the `.deb` does

The package installs `/usr/bin/firecontrol` and the systemd unit `/usr/lib/systemd/system/firecontrol.service`. The unit goes under `/usr/lib` because current Debian, Ubuntu and Raspberry Pi OS merge `/lib` into `/usr/lib`, and Debian asks packages to ship through the real directory. systemd reads that directory on older releases too. The scripts are in [`packaging/`](../packaging).

- **Fresh install.** It writes `/etc/default/firecontrol` (readable by root only) with a random 8-digit HomeKit setup code, prints the code, then enables and starts the service. The code is never one that HomeKit rejects as too easy to guess, and never the public default.
- **Enabled or disabled.** The scripts use `deb-systemd-helper`, as debhelper packages do, so the state is remembered: removing the package stops the service and masks it, and installing again enables and starts it. An upgrade keeps an administrator's `systemctl disable`, and starts a service that is enabled. Purging forgets all of it.
- **Upgrade.** `/etc/default/firecontrol` is never replaced, so the code is kept. The pairing lives in `/var/lib/firecontrol`, which the package does not touch.
- **A hand-installed copy.** `/etc/systemd/system/firecontrol.service` is moved to `firecontrol.service.pre-package` only when it is exactly the unit this project used to ship (it runs `/usr/local/bin/firecontrol start-homekit-accessory --data-dir /var/lib/firecontrol`). A drop-in in `/etc/systemd/system/firecontrol.service.d/` is renamed to end in `.pre-package` only when it is exactly the `--debug` drop-in (an empty `ExecStart=` followed by `ExecStart=/usr/local/bin/firecontrol --debug start-homekit-accessory --data-dir /var/lib/firecontrol`). Because `--debug` is a flag that goes before the command and so cannot go in `FIRECONTROL_ARGS`, that case appends `FIRECONTROL_DEBUG=true` to `/etc/default/firecontrol`. Any other unit or drop-in is left alone. Both exact matches were chosen because they are the only files the project ever told people to create, so nothing a person wrote themselves is changed.
- **What the service will run.** After `systemctl daemon-reload`, the script reads `systemctl show firecontrol -p ExecStart`, which accounts for the unit and every drop-in. If it is `/usr/bin/firecontrol`, the script says so. If not, it names the program and the files that decide it, says what to edit, and, when the program is `/usr/local/bin/firecontrol`, says not to delete it. It also says when the running service has not been restarted, for example because `policy-rc.d` refused. Without systemd running, it reads the same files itself.
- **Remove and purge.** Neither deletes `/var/lib/firecontrol`. Purging also deletes the setup code.

## Not set up

- **An apt repository.** The `.deb` files are only attached to the GitHub release, so people install them with `sudo apt install ./firecontrol_<version>_<arch>.deb`. `sudo apt install firecontrol` on its own needs a hosted apt repository and a signing key, which do not exist yet. Either host the repository yourself, for example static files on GitHub Pages built with `reprepro` or `aptly`, or use a hosted service such as Cloudsmith, packagecloud or Gemfury.
- **Apple signing.** The macOS binaries are not signed or notarized, which needs a paid Apple Developer account. The cask removes the quarantine flag from the binary after install; without that step Homebrew leaves `com.apple.quarantine` on it, and the unsigned binary can be refused by Gatekeeper (`spctl` reports it as rejected either way). Notarization would make the step unnecessary.
- **A macOS background service.** The Homebrew install only provides the command; the caveats tell people to run it in a terminal.
