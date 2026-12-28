---
title: Sync, the backups
description: How ferrybox backs up your apps to your own computer, and what every word on the Sync pages means.
---

Sync copies the files and databases of your apps to this computer, and gives them back when you need them. Only what changed is copied, so a second backup is small and fast.

## When you need it

- An app runs on a server, and its data is only there.
- You do not want to pay for storage in a cloud, or trust one.

## Words

Example: a small server (a VPS) runs a web shop with a Postgres database. You want a copy every night.

| Word | What it is | In the example |
| --- | --- | --- |
| **App** | What you back up. The backups belong to it | `shop` |
| **Connection** | A server that ferrybox fetches backups from | `vps` |
| **Job** | What is saved together: folders, files, databases | `shop/data`: the Postgres database and the folder with the pictures |
| **Run** | One time that a job fetches a backup. It ends well or badly | Tonight at 03:00, it took 40 seconds |
| **Snapshot** | What a good run leaves: everything of the job, as it was at that moment | `shop/data` of tonight |
| **Restore** or **check** | Getting files back from a snapshot, or reading one to look for damage. You watch it under Restores and checks | You get back the snapshot of Monday |
| **Integrity** | A weekly look if the stored files are still intact on your disk | No damage |
| **Test restore** | ferrybox restores a snapshot for a moment, opens it, and deletes it again | The files are all there |
| **Storage** | How much disk the backups use, and how fast they grow | 3 GB, and 20 MB more a day |

How they follow each other:

1. You add a **connection** and an **app** on it, with a **job**. The page [New backup](dashboard:/sync/new) does all three at once.
2. A schedule starts a **run**.
3. A good run leaves a **snapshot**.
4. **Integrity** and **test restores** check the snapshots by themselves.
5. If you need something back, you **restore** a snapshot.

> [!NOTE]
> `ferrybox apps ls` lists all your apps. `ferrybox sync apps ls` lists only those that ferrybox fetches over ssh. The settings of the client call an app a tenant (`FERRYBOX_TENANT`). It is the same thing.

## Make a backup

1. Open [New backup](dashboard:/sync/new).
2. **Where it runs**: pick the host, and say what the app is there: a Docker container, a pm2 process, a systemd service, or only files.
3. **What to back up**: name the app and the job, and add folders, files and databases.
4. **When, and for how long**: for example every day at 03:00, kept for 30 days.
5. Choose **Ask for approval**, and run the command it shows in a terminal. The code is good for 15 minutes.

```bash
ferrybox approve CODE
```

The terminal shows what will be read from the server. When you say yes, the first backup starts at once.

> [!NOTE]
> Why a terminal? The dashboard is a web page. Only you, at this computer, should decide which files are read from your servers.

The same in commands, step by step:

```bash
ferrybox sync connections add vps vps
ferrybox sync apps add shop -on vps -docker shop-web
ferrybox sync jobs add shop/data -folder uploads=/app/uploads -sqlite db=/app/data/app.db
ferrybox sync run shop/data
ferrybox sync schedule set shop/data -daily 03:00
```

Postgres, MySQL and other databases have their own page: [Databases](databases.md).

## Two ways for a backup to arrive

- **ferrybox fetches it** over SSH, as above. Nothing is installed on the server.
- **The app sends it** with a small client. That fits an app that runs where ferrybox cannot log in. See [The client](client.md).

## What you see

- [Backups](dashboard:/sync/apps): each app with its last backup, and if it is good or late.
- [Connections](dashboard:/sync/connections): the servers. See [Connections](connections.md).
- [Runs](dashboard:/sync/runs): each run with its log. See [Runs](runs.md).
- [Snapshots](dashboard:/sync/snapshots): what you can get back. See [Restore](restore.md).
- [Restores and checks](dashboard:/sync/tasks): those that run now, and those of the last hour. See [Restores and checks](restore.md#restores-and-checks).
- [Integrity](dashboard:/sync/integrity) and [Test restores](dashboard:/sync/tests). See [Checks](checks.md).
- [Storage](dashboard:/sync/storage): the disk space. See [Storage](storage.md).

## Take it back

| To do | In the dashboard | Command |
| --- | --- | --- |
| Stop for some time | The job, **More**, **Pause** | `ferrybox sync schedule pause APP/JOB` |
| Stop one job | The job, **More**, **Remove** | `ferrybox sync jobs rm APP/JOB` |
| Stop an app | The app, **Stop backing it up** | `ferrybox sync apps rm APP` |
| Delete an app and its backups | The app, **More**, **Remove** | Only in the dashboard |

The first three keep all snapshots. For **Remove** on a job and for **Stop backing it up**, the page shows the command to run. The last one deletes the snapshots, and there is no undo.

## What can go wrong

- **A backup is late or failed.** ferrybox tells you. Open the job and read the log of its last [run](runs.md).
- **This computer was asleep at 03:00.** The run starts when it wakes up.
- **The backups are only on this computer.** If its disk breaks, they are gone. Copy what matters to a second disk too.
