# ferrybox

Your keys, your SSH hosts and your backups in one app that runs on your own machine.

> **Status: planning.** Nothing works yet. This README describes what v1 is meant to do.

- **Keys**: generate, import and hold SSH keys in the macOS Keychain or Secure Enclave, behind Touch ID; install them
  on servers, rotate them, and use them through ferrybox's own ssh-agent.
- **SSH**: every host in one place, in step with `~/.ssh/config` (plain `ssh <host>` keeps working): quick connect
  from the menu bar, health dots, saved port forwards you switch on and off, jump hosts, containers, snippets on
  login, and quick file drops.
- **Sync**: backups that come to you, with no S3 in between. Apps push with the `@phuzle/ferrybox` npm package, or
  ferrybox pulls over SSH from Docker, pm2, systemd or plain apps. Data streams like container images: only blobs the
  store lacks are sent, each checked by hash. SQLite, Postgres, MySQL/MariaDB, MongoDB, Redis, files and folders.

One background service, a local dashboard, a CLI, and an optional macOS menu bar app.

The CLI also answers to the shorter `fbx`, as in `fbx ssh nas` or `fbx keys ls`. Packages install the `fbx` link.
With a plain binary, run `ferrybox setup --link-fbx` to add it next to the binary; an existing file is never
replaced.

## License

[AGPL-3.0](LICENSE)
