# Release notes for M7

Notes for packaging ferrybox. The pipeline exists (T-53) but has never published: no tags or releases until @shivam
says so.

## The pipeline

- `.goreleaser.yaml`: GoReleaser v2. The workflows build the dashboard first (`bun install --frozen-lockfile`,
  `bun run --cwd web build`) in their own step, so its JavaScript tooling never sees the release tokens; GoReleaser's
  before hook runs `go test ./web` with `FERRYBOX_EXPECT_DASHBOARD=1`, so a release without the dashboard fails
  (locally, build the dashboard before `goreleaser release --snapshot --clean`). Builds darwin
  arm64/amd64 with cgo and linux amd64/arm64 without, `-trimpath`, version, commit and date set by `-ldflags -X`, and
  the namespace set to `ferrybox` (`-X github.com/Phuzle/ferrybox/internal/ns.buildDefault=ferrybox`): without it a
  build is a development build, namespace `ferrybox-dev`, with its own workspace, `~/.ssh` and `~/.aws` folders,
  Keychain service, ports and service label (CONTRIBUTING.md).
  Each darwin binary goes through `scripts/codesign.sh`: ad hoc (`codesign --sign -`), as `shivamdevs/tuck` does,
  or with hardened runtime when `DEVELOPER_ID` names an identity in a keychain. Archives are `.tar.gz` with
  `checksums.txt` (SHA-256).
- `.github/workflows/release.yml`: on a pushed `v*` tag, on `macos-latest` (Apple's clang builds both darwin
  architectures; Linux cross-compiles). Actions are pinned to commit SHAs and checkout keeps no token. It refuses a
  tag that is not on `main` and stops early if the `TAP_DEPLOY_KEY` secret is missing. Then `go test ./...`, the
  dashboard build and `goreleaser release --clean`: GitHub release with the archives and checksums, then the formula
  pushed to `Phuzle/homebrew-tap` (`Formula/ferrybox.rb`). A pre-release tag (`v0.1.0-rc.1`) makes a
  pre-release and leaves the tap alone.
- `.github/workflows/release-snapshot.yml`: the dry run, on every push to `main`, on pull requests that touch the
  release files, and by hand. `goreleaser release --snapshot --clean` publishes nothing; the job then checks the
  checksums, the architectures, the ad hoc signatures, that the darwin builds link the Security framework (cgo), runs
  the arm64 build's `version` and checks it reports namespace `ferrybox`, and checks the formula has the `fbx` link. dist/ is kept as the `ferrybox-snapshot`
  artifact for 7 days.

### Before the first tag (needs @shivam)

1. The tap repository `Phuzle/homebrew-tap` (public, `main` branch): done.
2. Tap access: done 2026-12-19. A deploy key titled "ferrybox release (goreleaser)" with write access on
   `Phuzle/homebrew-tap` only (deploy keys were allowed in the Phuzle organization for it); its private half is the
   `TAP_DEPLOY_KEY` Actions secret in Phuzle/ferrybox and was never kept anywhere else. GoReleaser pushes the formula
   over SSH with it. To rotate: delete the deploy key and the secret, then make a new pair the same way.
3. Check the latest Release dry run on `main` is green and its formula looks right.
4. `git tag v0.1.0 && git push origin v0.1.0` (as `shivamdevs`).

Notarization is not set up: it needs a Developer ID and a zip per binary for `notarytool`.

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

`ferrybox setup` (the same as `ferrybox setup --service-only` until the rest of setup exists) writes the launchd agent
or systemd unit. For a Homebrew install it always writes the prefix's opt path, `<prefix>/opt/ferrybox/bin/ferrybox`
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

## Before the first release, check

- `fbx version` and `ferrybox version` print the same build.
- After `brew upgrade`, `fbx` still runs the new version.
- After `brew uninstall`, no `fbx` link is left behind.
