# Release notes for M7

Notes for packaging ferrybox when releases start (M7). Nothing here is set up yet: no tags or releases until @shivam
says so.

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

  With GoReleaser generating the formula, this goes in the formula's `install` field. Because the link sits in the
  prefix's `bin/`, it follows upgrades the way `bin/ferrybox` does.
- **GoReleaser archives** (`.tar.gz`): ship `fbx` as a relative symlink to `ferrybox` in the same folder. Check that
  the GoReleaser version in use keeps a symlink in an archive rather than copying the file. If it can't, ship
  `ferrybox` alone; the README already tells tarball users to run `ferrybox setup --link-fbx`.
- **Linux packages**, if added (nfpm through GoReleaser): a `contents` entry of `type: symlink` from
  `/usr/bin/fbx` to `/usr/bin/ferrybox`.
- **Container image**: not needed. The entrypoint is `ferrybox serve`.
- **Windows**: no link. Copying `ferrybox.exe` to `fbx.exe` works, because the name check ignores `.exe`.

Until then, `ferrybox setup --link-fbx` makes the link by hand. It puts `fbx` next to the real binary, relative, so it
survives moving the folder. It never replaces an existing file and does nothing if an `fbx` is already on `PATH`. If
the folder is not writable, it prints the `ln -s` command instead. `ferrybox setup --service-only` prints a one-line
tip about it when no `fbx` is found.

## Before the first release, check

- `fbx version` and `ferrybox version` print the same build.
- After `brew upgrade`, `fbx` still runs the new version.
- After `brew uninstall`, no `fbx` link is left behind.
