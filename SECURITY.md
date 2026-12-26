# Security policy

ferrybox holds SSH keys, saved passwords and backups, so we take security reports seriously.

## Reporting a vulnerability

**Please don't open a public issue.** Report it privately through GitHub:
[**Report a vulnerability**](https://github.com/Phuzle/ferrybox/security/advisories/new)
(the *Security* tab of this repository).

Please include what you found, the steps to reproduce it, the version or commit, and your OS. We'll acknowledge the
report within a few days, keep you updated, and credit you in the advisory unless you'd rather not be named.

## Supported versions

Until v1.0, fixes go to the `main` branch and the latest release only (v0.4.0 at the time of writing).

## What ferrybox protects

- **Private keys and passwords** are kept in the macOS Keychain (or, on Linux, in 0600 files, which ferrybox warns
  about), never in logs, process arguments or environment variables.
- **The ssh-agent** only signs with ferrybox's own keys, refuses SHA-1 RSA signatures, and refuses add, remove and lock
  requests.
- **Password prompts** are answered only for ssh processes the daemon started itself, and a saved password is only
  given to the host it belongs to, never to a jump host.
- **The dashboard** listens on loopback only, requires a password (argon2id), uses HttpOnly SameSite=Strict cookies,
  and checks the Host and Origin of every request. Behind a local HTTPS proxy (`ferrybox setup --https`) the same checks
  apply and the cookie is also Secure; forwarded headers count only for the `.localhost` names in `config.json`, never at
  `127.0.0.1` or `localhost`.
- **The dashboard password** can be changed in Settings with the current one, with sign-in's limit on wrong tries. That
  ends every other session. The first password is only ever set in the terminal.
- **Backups** are verified by hash on arrival, committed atomically and acknowledged with signed receipts; restores
  never overwrite files or follow symlinks.
- **`~/.ssh/config`**, **`~/.aws/config`**, **`~/.aws/credentials`** and the kubeconfig are only changed when you ask,
  always with a backup. Every change to the AWS files is listed under **AWS → History** and can be reverted.
- **AWS keys** moved into the Keychain leave only a `credential_process` line in the file. The backup taken before the
  move still holds the plaintext keys so the move can be undone: delete it if you won't need to. ferrybox never keeps an IAM
  database token.
- **Dashboard changes** that reach your machine are limited: it won't create `-R` forwards or forwards that listen on
  a public address (use the CLI), and routes that delete things need a one-use confirmation bound to their target. A new
  backup filled in there does nothing until you approve it in the terminal, which shows what it would read.
- **A server's setup** ([how it works](https://docs.phuzle.com/ferrybox/ssh/server-setup)) runs as root there, so starting one from the dashboard needs the plan's
  one-use confirmation and the dashboard password again, with sign-in's limit on wrong tries.
- **A terminal in the dashboard** is a shell on your server, so being signed in is not enough. It asks for the dashboard
  password again, for that one page (a copied cookie does not open it), and locks 15 minutes after the last key (and after 8 hours in any case): then
  nothing is shown and nothing can be typed. It only runs `ferrybox ssh` for a host in your ssh config, works only at a
  localhost address on the computer ferrybox runs on, and ends when you sign out or change the password. The timeline
  says when one was opened and closed. What you type and see is never logged or stored on disk.
- **Upgrades** only update ferrybox's own Homebrew tap (`git pull`; `brew update` when that fails) and run `brew
  upgrade`, which checks the download; the release check is an anonymous request
  that sends nothing about you.

## Out of scope

Attacks that need code already running as your user with debugger access to ferrybox, or root on your machine, are
out of scope: at that point they can read your keys without ferrybox.
