---
title: Put a key on a server
description: Install a key on a server so that it lets you in, and take it off again.
---

A server lets you in when it has the public half of your key. Installing a key puts that half on the server. Removing it takes exactly that line away again.

## When you need it

- You have a new server that still asks for a password.
- You have a new computer with a new key.
- Somebody or something should no longer get in: then you remove the key.

## Install

1. Open the key on the [Keys](dashboard:/keys) page.
2. Choose **Install on a host** and pick the host.
3. Choose **Install**. If the server asks for a password, type it in the dialog. It is sent once and not saved.

```bash
ferrybox keys install laptop vps
```

The host can be a name from your hosts, or an address such as `deploy@203.0.113.10`.

ferrybox adds one line to `~/.ssh/authorized_keys` on the server. That file lists the keys that may log in as this user. If the key is there already, nothing changes.

> [!TIP]
> Installed it on the wrong server? The message that says it is done has an **Undo** button.

## Remove

You can start from the key or from the host. Both do the same:

- Open the key on the [Keys](dashboard:/keys) page. Under **On these hosts**, choose **Remove from host**.
- Or open the host on the [Hosts](dashboard:/ssh/hosts) page. Under **Keys on this host**, choose **Remove from host**.

ferrybox asks first, and warns you if a host logs in with this key.

```bash
ferrybox keys uninstall laptop vps
```

Only the line of this key is taken out. All other keys on the server stay. The key itself stays in ferrybox, so you can install it again.

> [!WARNING]
> If it is the last key on the server, ferrybox stops and tells you: without it, nobody can log in with a key. Install another key first. If you are sure, choose **Remove it anyway…**, or use `ferrybox keys uninstall -force KEY HOST`.

People who are logged in with the key stay logged in until they leave.

Do you want to replace a key everywhere? [Rotate it](rotation.md) instead: ferrybox tests the new key before it takes the old one away.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| It stops at a question about the server's key | ssh does not know this server yet, and only a terminal can answer that | Start again, and run `ferrybox prompts` while it waits |
| The host key has changed | The server was made new, or somebody is in between | Do not go on until you know why. See [Troubleshooting](../troubleshooting.md#the-host-key-has-changed) |
| The server is gone, so the key cannot be removed there | ferrybox cannot reach it | Choose **Take it off the list**. Nothing changes on the server |
| It is installed, but the login fails | The server may read its keys from another file | Ask the person who manages the server. ferrybox always uses `~/.ssh/authorized_keys` |
