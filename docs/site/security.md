---
title: Security
description: What ferrybox protects, what a web page may not do, and what it cannot protect you from.
---

ferrybox holds your keys, passwords and backups. This page says how it keeps them safe, in plain words. The full policy is in [SECURITY.md](https://github.com/Phuzle/ferrybox/blob/main/SECURITY.md).

## What it protects

- **Private keys and passwords** are in the macOS Keychain. On Linux they are files that only your user can read. They never go into logs or commands.
- **The agent** signs with ferrybox's own keys only. A program can ask for a login, but cannot read a key.
- **The dashboard** answers only on this computer, and needs your password. It checks each request, so that another web page in your browser cannot use it.
- **Saved server passwords** go only to the server they belong to, never to a jump host in between.
- **Backups** are checked piece by piece when they arrive. A restore never writes over your files.
- **Your config files** change only when you ask, and with a backup. See [Undo](undo.md).

## What the dashboard may not do

Some things need a terminal, even when you are signed in:

- Decide what is read from a server for a backup. The page prepares it, and `ferrybox approve` does it.
- Trust the key of a new server.
- Open a tunnel that other computers can use, or one from a server to this computer.

Things that delete ask first. Setting a server up needs your dashboard password once more.

## What it cannot protect you from

- **A program that runs as you.** It can do what you can do. Lock your screen, and be careful what you install.
- **Root on this computer.** Root can read everything.
- **A stolen disk without encryption.** The backups are not encrypted by ferrybox. Turn on FileVault on a Mac, or disk encryption on Linux.
- **A disk that breaks.** All backups are on one computer. Keep a second copy of what matters.

> [!WARNING]
> On Linux and in a container, private keys and saved passwords are files that are not encrypted. Who can read the workspace can read them.

## Things worth knowing

- When you move AWS keys to the Keychain, the backup from before still has them as plain text. Delete it in `~/.aws/ferrybox/backups` when you no longer need to go back.
- After a server setup, your new user can use sudo without a password. The key is then all that protects the server.
- To look for a new version, ferrybox asks GitHub every 6 hours. It sends nothing about you.
- The programs are not signed by Apple yet. After an upgrade, macOS may ask again about the Keychain.

## Found a problem?

Please do not open a public issue. [Report it privately on GitHub](https://github.com/Phuzle/ferrybox/security/advisories/new). Say what you found, how to repeat it, and which version you use.
