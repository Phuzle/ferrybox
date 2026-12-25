# Release notes for M7

Notes for packaging ferrybox. The pipeline (T-53) published v0.1.0, tagged on f241533, with its formula in
`Phuzle/homebrew-tap`; v0.2.0 (2026-12-20) and v0.3.0 (2026-12-21) followed the same way. No more tags or releases
until @shivam says so.

## The pipeline

- `.goreleaser.yaml`: GoReleaser v2. The workflows build the dashboard and the pull client first (`bun install
  --frozen-lockfile`, `bun run --cwd web build`, `bun run --cwd clients/js build:pull`) in their own step, so their
  JavaScript tooling never sees the release tokens; GoReleaser's before hooks run `go test ./web` with
  `FERRYBOX_EXPECT_DASHBOARD=1` and `go test ./clients/js` with `FERRYBOX_EXPECT_CLIENT=1`, so a release without either
  fails (locally, build both before `goreleaser release --snapshot --clean`). Another before hook writes the shell
completions into `completions/` with `go run ./cmd/ferrybox completion bash|zsh|fish` (see
[Shell completions](#shell-completions)). Builds darwin
  arm64/amd64 with cgo and linux amd64/arm64 without, `-trimpath`, version, commit and date set by `-ldflags -X`, and
  the namespace set to `ferrybox` (`-X github.com/Phuzle/ferrybox/internal/ns.buildDefault=ferrybox`): without it a
  build is a development build, namespace `ferrybox-dev`, with its own workspace, `~/.ssh` and `~/.aws` folders,
  Keychain service, ports and service label (CONTRIBUTING.md).
  Each darwin binary goes through `scripts/codesign.sh`: ad hoc (`codesign --sign -`), as `shivamdevs/tuck` does,
  or with hardened runtime when `DEVELOPER_ID` names an identity in a keychain. Archives are `.tar.gz` with
  `checksums.txt` (SHA-256); each holds `ferrybox`, LICENSE, README.md and `completions/`.
- `.github/workflows/release.yml`: on a pushed `v*` tag, on `macos-latest` (Apple's clang builds both darwin
  architectures; Linux cross-compiles). Actions are pinned to commit SHAs and checkout keeps no token. It refuses a
  tag that is not on `main` and stops early if the `TAP_DEPLOY_KEY` secret is missing. Then `go test ./...`, the
  dashboard build and `goreleaser release --clean`: GitHub release with the archives and checksums, then the formula
  pushed to `Phuzle/homebrew-tap` (`Formula/ferrybox.rb`). A pre-release tag (`v0.1.0-rc.1`) makes a
  pre-release and leaves the tap alone.
- `.github/workflows/release-snapshot.yml`: the dry run, on every push to `main`, on pull requests that touch the
  release files, and by hand. `goreleaser release --snapshot --clean` publishes nothing; the job then checks the
  checksums, the architectures, the ad hoc signatures, that the darwin builds link the Security framework (cgo), runs
  the arm64 build's `version` and checks it reports namespace `ferrybox`, and checks the formula has the `fbx` link. It
  also checks that every archive has the three completion scripts, that the formula installs them for `ferrybox` and
  `fbx` and has no `service do` block, that the bash and zsh scripts parse, and that none names `ferrybox-dev`. dist/
  is kept as the `ferrybox-snapshot` artifact for 7 days.

### Before the first tag (needs @shivam; done for v0.1.0)

1. The tap repository `Phuzle/homebrew-tap` (public, `main` branch): done.
2. Tap access: done 2026-12-19. A deploy key titled "ferrybox release (goreleaser)" with write access on
   `Phuzle/homebrew-tap` only (deploy keys were allowed in the Phuzle organization for it); its private half is the
   `TAP_DEPLOY_KEY` Actions secret in Phuzle/ferrybox and was never kept anywhere else. GoReleaser pushes the formula
   over SSH with it. To rotate: delete the deploy key and the secret, then make a new pair the same way.
3. Check the latest Release dry run on `main` is green and its formula looks right.
4. `git tag v0.1.0 && git push origin v0.1.0` (as `shivamdevs`).

## Developer ID signing and notarization (plan)

Not set up: it needs an Apple Developer Program membership, which @shivam does not have yet. Until then darwin
binaries are signed ad hoc. An ad hoc signature is only a hash of the binary, so it changes with every build, and the
Keychain treats each upgrade as a new program: macOS asks again before ferrybox can read its own Keychain items. The
README and the formula caveats say so ("choose Always Allow"). A Developer ID signature keeps the same designated
requirement (team ID and identifier) from build to build, so that answer sticks across upgrades.

When there is an account:

1. Make a "Developer ID Application" certificate. Store it as a `.p12` with its password, and an App Store Connect API
   key for `notarytool`, as Actions secrets of the release environment only (the dry run never gets them).
2. In `release.yml`, before GoReleaser: import the `.p12` into a temporary keychain and set `DEVELOPER_ID` to its
   identity. `scripts/codesign.sh` then signs with hardened runtime and a secure timestamp; ferrybox needs no
   entitlements for the login Keychain or cgo.
3. Notarize each darwin binary: `notarytool` takes a zip, not a bare binary, so zip it, `xcrun notarytool submit
   --wait`, and fail the release on anything but Accepted. A bare binary cannot be stapled; Gatekeeper looks the
   ticket up online the first time it runs. (GoReleaser's own `notarize` section is the other route.)
4. Make the dry run's signature check strict for tags (`Authority=Developer ID`, `TeamIdentifier` set) while still
   accepting ad hoc for snapshots, and drop the "asks again after an upgrade" lines from the README and caveats.

## The short name `fbx`

`fbx` is a symlink to `ferrybox`. A run through `fbx` behaves the same; usage, help and error messages say `fbx`.
Anything ferrybox writes down so it can run itself later always names the real `ferrybox` binary, never `fbx`, so
removing the link breaks nothing. Those are the launchd and systemd service files, `SSH_ASKPASS`, and the commands
it opens in a terminal window. The code resolves the binary with `setup.Self`.

Each package ships the link:

- **Homebrew formula** (`Phuzle/homebrew-tap`): install the binary, then the link next to it:

  ```ruby
  def install
    bin.install "ferrybox"
    bin.install_symlink "ferrybox" => "fbx"
  end
  ```

  GoReleaser generates the formula; this is its `install` field in `.goreleaser.yaml` (`brews`, deprecated in
  GoReleaser 2.10+ in favour of casks, which can't make the link and don't install on Linux). Homebrew does not
  quarantine formula downloads, so unlike the tuck cask the formula needs no `xattr` step. Because the link sits in the
  prefix's `bin/`, it follows upgrades the way `bin/ferrybox` does.
- **GoReleaser archives** (`.tar.gz`): ship `ferrybox` alone, with LICENSE and README. Whether GoReleaser keeps a
  symlink in an archive rather than copying the file is untested, so the README tells tarball users to run
  `ferrybox setup --link-fbx`.
- **Linux packages**, if added (nfpm through GoReleaser): a `contents` entry of `type: symlink` from
  `/usr/bin/fbx` to `/usr/bin/ferrybox`.
- **Container image**: not needed. The entrypoint is `ferrybox serve`.
- **Windows**: no link. Copying `ferrybox.exe` to `fbx.exe` works, because the name check ignores `.exe`.

Until then, `ferrybox setup --link-fbx` makes the link by hand. It puts `fbx` next to the real binary, relative, so it
survives moving the folder. It never replaces an existing file and does nothing if an `fbx` is already on `PATH`. If
the folder is not writable, it prints the `ln -s` command instead. `ferrybox setup --service-only` prints a one-line
tip about it when no `fbx` is found.

## The background service under Homebrew

`ferrybox setup` (`ferrybox setup --service-only` skips its question about HTTPS through alm proxy) writes the launchd
agent or systemd unit. For a Homebrew install it always writes the prefix's opt path, `<prefix>/opt/ferrybox/bin/ferrybox`
(`/opt/homebrew/opt/...` on Apple Silicon, `/usr/local/opt/...` on Intel), never `bin/ferrybox` or a versioned
`Cellar/ferrybox/<version>` path: Homebrew moves the opt link to each new version, so the service survives
`brew upgrade` and `brew cleanup`. Any path that resolves into `Cellar/ferrybox/<version>` is mapped to it
(`setup.HomebrewOpt`); `-binary` paths too, with a line saying so. `ferrybox doctor` flags a service file whose binary
no longer exists, or that is a Homebrew path other than the opt path.

Before writing the file, setup checks that no other user can swap the binary (`setup.CheckBinary`). It follows every
symlink and checks the binary and every folder that decides what the path opens, up to `/`: the folders holding the
links as well as their targets.

- Everything must belong to you or root, and nothing may be writable by everyone. There is no way around these.
- A group-writable folder is refused, naming the folder, `chmod g-w` and `--allow-group-writable`. That flag accepts
  group-writable folders (and a group-writable binary) with a warning per folder.
- Except on macOS, for a folder you own whose group is `admin`: Homebrew creates `bin`, `opt` and `Cellar` as
  `drwxrwxr-x <you>:admin`, and an admin can use sudo anyway. Setup accepts those without the flag and prints one note
  naming them. On Linux the same folders need the flag.

`ferrybox doctor` runs the same check (it only reads), so the setup command it suggests is one that works: with
`--allow-group-writable` when only that gets past the check, and after the folder fix when nothing does.

## Shell completions

`ferrybox completion bash|zsh|fish` prints a script for both names. It is built from the CLI's own tables and flag
sets (each command is run with `-h` while `newFlagSet` reports the flag sets it makes), so a new command or flag is in
it without further work; `TestCompletionCoversFlagSets` fails if a subcommand with its own flag set is outside the
tables. Names (hosts, host groups, keys, forwards, tenants, AWS profiles, SSO sessions) come from the hidden
`ferrybox __complete <kind>`, which the script runs with the binary being completed. It only reads `~/.ssh/config`,
`~/.aws/config` and the workspace's database (read-only, or immutable when no daemon has it open), and prints nothing
when anything fails. The scripts never name a namespace: descriptions say `ferrybox`, and the names come from
whichever build answers.

The formula installs them:

```ruby
bash_completion.install "completions/ferrybox.bash" => "ferrybox"
bash_completion.install_symlink "ferrybox" => "fbx"
zsh_completion.install "completions/ferrybox.zsh" => "_ferrybox"
fish_completion.install "completions/ferrybox.fish"
fish_completion.install_symlink "ferrybox.fish" => "fbx.fish"
```

bash and fish look for a completion file by the command's name, hence the `fbx` links; zsh reads the `#compdef
ferrybox fbx` line. Each script registers both names itself, and the fish one loads only once.

## Upgrades without setup

`internal/selfupdate` makes `brew upgrade ferrybox` enough:

- **Noticing.** At start the daemon records the file it runs (`os.Executable`, symlinks resolved, and its inode). Every
  10 s it resolves the opt path again; another executable file there is a new version. It asks it for
  `version --short` (10 s timeout) and does not restart into a binary that cannot answer (a notification says so).
- **Restarting.** Only the installed ferrybox (release build, release namespace) running as its own service (launchd
  puts the label in `$XPC_SERVICE_NAME`; systemd runs the unit in a cgroup of that name) from the opt path (`argv[0]`,
  so an old service file naming a Cellar path is not restarted into a version brew removed). It waits until no
  `selfupdate.Busy` source answers: AWS SSO sign-ins, login checks, key jobs that are not waiting on a password, file
  drops, pulls, restores, test restores, backup uploads (within 30 s of their last request) and downloads. Held
  password prompts and a backup scrub are waited for at most 30 minutes. Then it shuts down gracefully and exits with
  code 75: the launchd agent's KeepAlive (`SuccessfulExit` false) and the systemd unit's `Restart=on-failure` start the
  new binary. ferrybox serve in a terminal, or a dev build, never restarts itself; it reports "installed, restart to
  use it".
- **After.** Saved forwards and SSM tunnels keep their on/off state in the database and come back on start. The
  notifier app's copy of the binary is rewritten by the new daemon (its stamp covers the binary). `last-version` in
  the workspace makes the new daemon post "ferrybox updated to vX".
- **Release check.** Every 6 h, and on `POST /v1/update/check`: an unauthenticated
  `GET https://api.github.com/repos/Phuzle/ferrybox/releases/latest` with `User-Agent: ferrybox/<version>` and the
  last ETag. Failures are kept quietly in `update.error`. Development builds never check.
- **Upgrade action.** `POST /v1/update/upgrade` (dashboard, `ferrybox upgrade` through the socket) runs
  `brew update --quiet` and `brew upgrade phuzle/tap/ferrybox` with the Homebrew prefix's own brew, without
  `HOMEBREW_NO_INSTALL_CLEANUP`; `GET /v1/update` shows its output. Installs Homebrew did not make get the release
  link. Without a daemon, `ferrybox upgrade` runs brew itself.

`/v1/status` carries all of it as `update` (absent for a dev build); `ferrybox status` prints one line about it.

## brew services

Not supported: the formula has no `service do` block. `ferrybox setup` installs the service (launchd agent
`dev.phuzle.ferrybox`, or the systemd user unit), knows the workspace and keeps one per user; a second LaunchAgent
from `brew services` would start another daemon on the same workspace. The README and the caveats say to use
`ferrybox setup`.

## Before the first release, check

- `fbx version` and `ferrybox version` print the same build.
- After `brew upgrade`, `fbx` still runs the new version.
- After `brew uninstall`, no `fbx` link is left behind.
