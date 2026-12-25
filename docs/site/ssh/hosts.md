---
title: Hosts
description: Your servers in one list, with their health, their key, and how to add, change and remove them.
---

A host is a server that you reach with SSH. The Hosts page lists them all, and says whether each one answers.

## When you need it

- You want to type `ssh vps` instead of an address, a user and a port.
- You want to know if a server is up, and since when it was not.
- Tunnels and backups need a host to go through.

## What you see

Open [Hosts](dashboard:/ssh/hosts). The list has two kinds of hosts:

- **Yours**, from `~/.ssh/config`. ferrybox shows them and never edits them.
- **Hosts you add in ferrybox**. They are in their own file, `~/.ssh/ferrybox/config`.

**State** says if the SSH port of the server answers, and **Answer** how fast. ferrybox looks every 5 minutes. For a host behind a jump host it can only look at the jump host.

Click a host for its page: tunnels, backups, sending files, what happened before, and [server setup](server-setup.md).

## Add a host

1. Choose **Add host**.
2. Give it a short name, the address, the user and the port.
3. Pick a **Key**, or let ferrybox make a new one.
4. Save. With a new key, choose **Install on** your host to put it there.

```bash
ferrybox hosts add vps -hostname 203.0.113.10 -user deploy -key laptop
```

The first time, the page says that ssh does not read these hosts yet. Choose **Add the Include line**, then **Back up and add**. It adds one line at the top of `~/.ssh/config`, after a backup. Then plain `ssh vps`, `scp` and `git` know your hosts too.

```bash
ferrybox hosts link
```

To take the line out again, choose **Remove the line** on the Hosts page, or run `ferrybox hosts unlink`. ferrybox keeps your hosts.

## Log in

- **Open in terminal**, on the host's page and in the Hosts list, opens a new window of your terminal app, logged in. In a terminal: `ferrybox ssh -open vps`.
- You choose the app in [Settings, General](dashboard:/settings/general): Terminal, iTerm2, Ghostty or Warp.
- **Open here**, on the same page and in the menu of the host, logs in at the bottom of the dashboard. It asks for your dashboard password first, once in each browser tab, and locks 15 minutes after the last key. The terminal icon at the top of every page opens the same panel, where you pick a host.
- What runs there goes on while you look at other pages, and after a reload. **Ctrl** with the backquote key hides and shows it. It works only in a browser on the Mac that ferrybox runs on.
- Or type `ssh vps` in any terminal. The menu of the host copies it for you.
- **Test login** checks that your key works, without opening a session. In a terminal: `ferrybox hosts check vps`.

## Send files

Open the host and drop files under **Send files**. They go to the folder `~/uploads` there, unless you name another. Nothing that is there gets replaced. The dashboard takes up to 2 GB at once.

A folder can only be sent from a terminal:

```bash
ferrybox drop vps ./site
ferrybox drop -to /srv/www vps index.html
```

To take it back, delete the files on the server.

## Change or remove a host

Use **Edit** and **Remove** in the menu of the host.

```bash
ferrybox hosts edit vps -port 2222
ferrybox hosts rm vps
```

**Remove** takes the host out of ferrybox's file, with its group and its login commands. The server is not touched, and your key stays on it. To take the key off, [do that first](../keys/install.md#remove).

For a host in your own `~/.ssh/config` these are off. Edit the file, or let ferrybox take the host over with `ferrybox hosts move NAME`. It keeps a backup and turns your old lines into comments.

## More in the terminal

| To do | Command | Take it back |
| --- | --- | --- |
| Put a host in a group | `ferrybox hosts edit vps -group work` | `ferrybox hosts edit vps -group ""` |
| Keep idle sessions open | `ferrybox hosts keepalive on` | `ferrybox hosts keepalive off` |
| Save a login password | `ferrybox hosts password set vps` | `ferrybox hosts password rm vps` |
| Run commands after login | `ferrybox hosts login vps -run "cd /srv"` | `ferrybox hosts login vps -clear` |
| Forget a host's known key | `ferrybox knownhosts rm vps` | Restore the backup in `~/.ssh/ferrybox/backups` |

Group, login commands and a container are for `ferrybox ssh`, not for plain `ssh`.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| The host is down | The port did not answer in 5 seconds | Is the server on? Is a VPN needed? Look at **What happened** in its menu |
| **Test login** says that the key does not work | The key is not on the server, or the user is wrong | [Install the key](../keys/install.md) |
| `ssh vps` does not know the name | The Include line is missing | `ferrybox hosts link` |
| The host key is new or has changed | ssh does not trust the server yet | See [Troubleshooting](../troubleshooting.md#a-server-ssh-does-not-know) |

> [!NOTE]
> ferrybox never accepts a server's key for you. ssh asks you, once, when it meets a new server.
