# Security policy

ferrybox holds SSH keys, saved passwords and backups, so we take security reports seriously.

## Reporting a vulnerability

**Please don't open a public issue.** Report it privately through GitHub:
[**Report a vulnerability**](https://github.com/Phuzle/ferrybox/security/advisories/new)
(the *Security* tab of this repository).

Please include what you found, the steps to reproduce it, the version or commit, and your OS. We'll acknowledge the
report within a few days, keep you updated, and credit you in the advisory unless you'd rather not be named.

## Supported versions

ferrybox has no release yet. Until v1.0, fixes go to the `main` branch and the latest release only.

## What ferrybox protects

- **Private keys and passwords** are kept in the macOS Keychain (or, on Linux, in 0600 files, which ferrybox warns
  about), never in logs, process arguments or environment variables.
- **The ssh-agent** only signs with ferrybox's own keys, refuses SHA-1 RSA signatures, and refuses add, remove and lock
  requests.
- **Password prompts** are answered only for ssh processes the daemon started itself, and a saved password is only
  given to the host it belongs to, never to a jump host.
- **The dashboard** listens on loopback only, requires a password (argon2id), uses HttpOnly SameSite=Strict cookies,
  and checks the Host and Origin of every request.
- **Backups** are verified by hash on arrival, committed atomically and acknowledged with signed receipts; restores
  never overwrite files or follow symlinks.
- **`~/.ssh/config`** is only changed when you ask, always with a backup.

## Out of scope

Attacks that need code already running as your user with debugger access to ferrybox, or root on your machine, are
out of scope: at that point they can read your keys without ferrybox.
