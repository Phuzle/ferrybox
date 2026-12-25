---
title: The client
description: Let an app send its own backups to ferrybox, from the command line or from JavaScript.
---

With the client, an app sends its backups to ferrybox itself. ferrybox does not log in to the server.

## When you need it

- The app runs where ferrybox cannot log in with SSH.
- You want to start a backup from your own code, for example before a big change.

If ferrybox can log in, let it [fetch the backups](overview.md#make-a-backup) instead. That needs nothing on the server.

## Add the app

1. Open [Apps](dashboard:/sync/apps) and choose **Add app**.
2. Give it a name in lower case letters, digits and `-`. You cannot change it later.
3. Copy the **token** now. It is the password of the app, and ferrybox shows it only once.

```bash
ferrybox tenants add shop
```

This also shows the settings for the client: the address, the token and the **receipt key**. A receipt is a signed note that a backup arrived whole. With the key, the client can check that note.

## Reach ferrybox from the server

ferrybox listens for backups at `http://127.0.0.1:7320`, on this computer only. The client accepts plain `http://` only for such a local address. So an app on another machine needs one of these:

- An SSH tunnel, so that the port is local on the server too: `ferrybox forwards add vps -R 7320:localhost:7320`
- An HTTPS address in front of it, from a proxy such as Caddy.

If ferrybox is off, nothing is lost. The backup waits on the server, in the **outbox**, and the next run sends it.

## Send a backup

You need Node.js 20 or newer, or bun.

```bash
npm install @phuzle/ferrybox
```

Put the settings in the environment, never in the command:

```bash
export FERRYBOX_URL=http://127.0.0.1:7320
export FERRYBOX_TENANT=shop
export FERRYBOX_TOKEN=…            # the token from ferrybox
export FERRYBOX_RECEIPT_KEYS=…     # the receipt key from ferrybox

npx ferrybox-client backup --job data --folder uploads=/srv/shop/uploads --sqlite db=/srv/shop/data.db
```

To run it every night, use cron or a systemd timer on the server.

More commands:

```bash
ferrybox-client send                   # send what waits in the outbox
ferrybox-client ls                     # the outbox: not sent yet, and failed
ferrybox-client ls data                # the snapshots of the job
ferrybox-client verify data@latest --deep
ferrybox-client restore data@latest --to ./restored
```

Databases have their own options. See [Databases](databases.md).

## From JavaScript

```js
import { Ferry } from "@phuzle/ferrybox";

const ferry = new Ferry({
  url: process.env.FERRYBOX_URL,
  tenant: process.env.FERRYBOX_TENANT,
  token: process.env.FERRYBOX_TOKEN,
  receiptKeys: process.env.FERRYBOX_RECEIPT_KEYS?.split(","),
});

const result = await ferry.backup({
  job: "data",
  sources: [
    { kind: "folder", name: "uploads", path: "/srv/shop/uploads" },
    { kind: "sqlite", name: "db", path: "/srv/shop/data.db" },
  ],
});
```

`result.status` is `committed` when it arrived, `pending` when it waits in the outbox, and `failed` when no backup was made.

## Hear about late backups

ferrybox cannot start these backups, but it can tell you when none came:

```bash
ferrybox sync schedule set shop/data -alert-after 3d
```

## Take it back

All of these are in the **More** menu of the app too.

| To do | Command | Undo |
| --- | --- | --- |
| Refuse backups for some time (**Disable**) | `ferrybox tenants disable shop` | `ferrybox tenants enable shop` |
| Make a new token (**Rotate token**) | `ferrybox tenants token shop` | None. The old token stops working at once |
| Delete the app and its backups (**Remove**) | Only in the dashboard | None |

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| Exit status 3 | The backup is made, but not sent | Is ferrybox on, and the address right? Then `ferrybox-client send` |
| The token is refused | It was rotated, or the app is disabled | Give the app the new token, or enable it |
| The address is refused | It is `http://` and not local | Use a tunnel or HTTPS |

## Details

- Every setting has a flag or a variable: `FERRYBOX_URL`, `FERRYBOX_TENANT`, `FERRYBOX_TOKEN` (or `--token-file`), `FERRYBOX_RECEIPT_KEYS`, `FERRYBOX_OUTBOX`, `FERRYBOX_STATE`. The token is never taken from a command-line argument.
- Without a receipt key, the client trusts the keys that ferrybox shows the first time.
- The outbox is `~/.local/state/ferrybox/outbox`, unless `FERRYBOX_OUTBOX` or `XDG_STATE_HOME` says otherwise. In a container, put it on a volume.
- Exit status: 0 done, 1 error, 2 wrong use, 3 saved in the outbox but not sent.
- Restoring with the client does not work on Windows yet.
- The [README of the client](https://github.com/Phuzle/ferrybox/blob/main/clients/js/README.md) has the whole library, and [the protocol](https://github.com/Phuzle/ferrybox/blob/main/docs/protocol.md) says how it talks to ferrybox.
