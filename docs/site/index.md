---
title: ferrybox
description: What ferrybox is, what each part does, and where to start.
---

ferrybox is an app that runs on your own computer. It keeps your SSH keys, your servers, your tunnels, your AWS sign-ins and the backups of your apps in one place. You use it in the dashboard, in a terminal, or both.

Nothing goes to a cloud of ours. The backups are on your disk, and the private keys are in your Keychain.

## Start here

- [Install ferrybox](install.md)
- [Quick start](quick-start.md): your first key, host and backup
- [The dashboard](dashboard.md): what is where

## What each part does

| Part | What it is for | Guide |
| --- | --- | --- |
| Keys | Make SSH keys, keep them safe, put them on servers | [Keys](keys/overview.md) |
| Hosts | Your servers: is each one up, and can you log in | [Hosts](ssh/hosts.md) |
| Server setup | Turn a new server into a safe one | [Server setup](ssh/server-setup.md) |
| Tunnels | Reach a port on a server as if it were on this computer | [Tunnels](ssh/tunnels.md) |
| Sync | Back up your apps to this computer, and get them back | [Sync](sync/overview.md) |
| Docker | See what your containers use, read their logs, run, start and stop them, and repair the connection to Docker | [In the dashboard](docker-dashboard.md), [in a terminal](docker.md), [on servers](docker-servers.md) |
| AWS | Sign in, reach databases and clusters | [AWS sign-in](aws/sign-in.md) |

## Two ways to use it

Almost everything in the dashboard has a command, and these guides show both. `fbx` is a short name for `ferrybox`: `fbx keys ls` and `ferrybox keys ls` are the same.

A few things work only in a terminal, on purpose. The dashboard is a web page, and a web page should not be able to decide which files are read from your servers. In those places it shows you the command to copy.

## When something is wrong

- [Undo](undo.md) says how to take back each change ferrybox makes.
- [Troubleshooting](troubleshooting.md) lists common problems.
- [Security](security.md) says what ferrybox protects, and what it cannot.
