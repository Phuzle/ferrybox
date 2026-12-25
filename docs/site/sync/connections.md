---
title: Connections
description: A connection is a server that ferrybox fetches backups from. How to add one, and how to remove it.
---

A connection is a server that ferrybox may log in to, to fetch backups. It is not a login that stays open: ferrybox connects for a backup and leaves again.

It is more than a host. A host on the Hosts page is any server you know. A connection is one that ferrybox takes backups from.

## When you need it

- You want to back up an app on a server for the first time.
- You want to see which apps are backed up from which server.

If you use [New backup](dashboard:/sync/new), you do not have to add a connection first. It is made for you.

## What you see

Open [Connections](dashboard:/sync/connections). Each line is one server: its name, the host it uses, the apps that are fetched from it, and the last run. Open one for its apps.

## Add a connection

1. Choose **Add connection**.
2. Pick the host. **This Mac, without ssh** is for apps on this computer.
3. Give it a name and choose **Continue**.
4. Copy the command into a terminal.

```bash
ferrybox sync connections add vps my-ssh-host
ferrybox sync connections add mac -here
```

The page only gives you the command, because only a terminal on this computer may change what ferrybox reads from your servers.

The host needs a login that works without questions. Try **Test login** on its page first.

## Add an app to it

Open the connection and choose **Back up an app**. Say what the app is on the server, and run the command the page shows. Then add a job on the page of the app.

| It runs as | Command | Where the name comes from |
| --- | --- | --- |
| Docker container | `ferrybox sync apps add shop -on vps -docker shop-web` | `docker ps` |
| pm2 process | `ferrybox sync apps add shop -on vps -pm2 shop` | `pm2 ls` |
| systemd service | `ferrybox sync apps add shop -on vps -systemd shop.service` | `systemctl list-units` |
| Only files | `ferrybox sync apps add shop -on vps -host` | |

Check it before the first backup. This logs in and looks, and copies nothing:

```bash
ferrybox sync check shop
```

## What is needed on the server

Nothing gets installed, and nothing keeps running there. If Node.js 20 or newer, or bun, is there, ferrybox uses it to send only what changed. Without it, every run sends everything, and ferrybox still stores only what is new.

If Node.js is in an unusual place, name it with `-node`. It runs as the user of the login, so it must not be a file that others can change.

## Take it back

First stop the apps on the connection, then remove it:

```bash
ferrybox sync apps rm shop
ferrybox sync connections rm vps
```

**Remove** on the page of the connection shows the command. The server, the host and all snapshots stay.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| The host could not be reached | It is off, or you need a VPN | Look at its page under [Hosts](dashboard:/ssh/hosts) |
| The host refused the login | The key is not there any more | [Install the key](../keys/install.md) |
| The host's key is new or has changed | ssh waits for a yes in a terminal | See [Troubleshooting](../troubleshooting.md#a-server-ssh-does-not-know) |
| The container is not there | It has another name now | `docker ps` on the server, then `ferrybox sync apps add` again with the new name |
| It cannot be removed | An app still uses it | Stop that app first |
