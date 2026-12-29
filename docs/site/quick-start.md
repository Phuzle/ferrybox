---
title: Quick start
description: Make a key, add a server and back up an app, in about ten minutes.
---

You need ferrybox [installed](install.md) and a server you can log in to. In the examples the server is `203.0.113.10` and we call it `vps`.

Every step says where to click, and shows the command that does the same.

## 1. Open the dashboard

Set a password once, then open [http://127.0.0.1:7319](http://127.0.0.1:7319).

```bash
ferrybox password
```

## 2. Make a key

A key lets you log in without a password. Open [Keys](dashboard:/keys), choose **New key**, give it a name and choose **Generate**. The private half stays in your Keychain.

```bash
ferrybox keys new laptop
```

## 3. Add your server

Open [Hosts](dashboard:/ssh/hosts) and choose **Add host**. Give it a name, the address and the user you log in as. Pick your new key under **Key**.

The first time, the page also offers **Add the Include line**. Say yes: then plain `ssh vps` works in every terminal.

```bash
ferrybox hosts add vps -hostname 203.0.113.10 -user deploy -key laptop
ferrybox hosts link
```

## 4. Put the key on the server

Open the key and choose **Install on a host**. If the server asks for your password, the dashboard asks you for it. It is sent once and not saved.

```bash
ferrybox keys install laptop vps
```

Now open the host and choose **Test login**, or run `ferrybox hosts check vps`.

> [!NOTE]
> If ssh asks whether to trust a new server, answer in a terminal: `ferrybox prompts` shows the question. [Why](troubleshooting.md#a-server-ssh-does-not-know).

## 5. Back up an app

Open [New backup](dashboard:/sync/new). Choose the host, say what the app runs as, and add the folders and databases to save. Then choose **Ask for approval**. The page shows a command to run in a terminal:

```bash
ferrybox approve CODE
```

It shows what will be read from your server. Say yes, and the first backup starts at once. [Sync](sync/overview.md) explains the words you see there.

## 6. Try to get it back

A backup is only good if you can restore it. Open the app under [Backups](dashboard:/sync/apps) and choose **Restore**. It goes to a new folder on this computer. Your app on the server is not touched.

```bash
ferrybox restore shop/data -to ./restored
```

## Next

- A new server? [Server setup](ssh/server-setup.md) gives it a user, a firewall and safer SSH.
- Need a database on a server from your laptop? Make a [tunnel](ssh/tunnels.md).
- Changed your mind about something? See [Undo](undo.md).
