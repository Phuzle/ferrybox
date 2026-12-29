---
title: Restore
description: Get files or a database back from a snapshot, and follow the restore until it is done.
---

Restoring means that you take a snapshot and write its files to this computer. ferrybox always writes to a new folder. It never changes the app on the server.

## When you need it

- A file or a table was deleted by mistake.
- A server is gone, and you set the app up again somewhere else.
- You want to look at how things were last week.

## Snapshots

A snapshot is what a good backup leaves: everything of a job, as it was at one moment. Open [Snapshots](dashboard:/sync/snapshots), then a job, to see them all.

In a snapshot you can look at each file, see what changed since another snapshot, and download a file or everything.

```bash
ferrybox snapshots ls shop/data
ferrybox snapshots show -files shop/data@latest
ferrybox snapshots diff shop/data@TAG @TAG
```

The **tag** is the name of a snapshot. `latest` is the newest.

## Restore an app

1. Open the app under [Backups](dashboard:/sync/apps) and choose **Restore**.
2. Do you know when it still worked? Set that under **It still worked at**, and ferrybox picks the last good backup before it. Or pick one from the bars.
3. Choose what to take out: everything, or one part.
4. Choose **Restore**, and name a folder that does not exist yet.

The page of the restore opens, where you see how far it is. See [Restores and checks](#restores-and-checks).

```bash
ferrybox restore shop/data -to ./restored
ferrybox restore shop/data@TAG -to ./restored
ferrybox restore shop/data -tar shop.tar
```

## Restore one file

Open a snapshot, find the file or folder, and restore or download only that.

## Put the data back into your app

ferrybox gives you files. Putting them back is your step, because only you know when the app can stop for a moment.

- **Files**: copy them to the server, for example with `scp -r` or `ferrybox drop`.
- **A database**: load it into a new, empty database first, and look at it. The page of the finished restore shows the commands. See [Load a dump back](databases.md#load-a-dump-back).

## Restores and checks

A restore gets files back from a snapshot. A check (**Verify**) reads a snapshot and looks for damage. When you start one in the dashboard, you can watch it, stop it and read how it ended on the page Restores and checks.

Open [Restores and checks](dashboard:/sync/tasks). It is empty most of the time, and that is right: it shows only what runs now and what ended in the last hour. When ferrybox restarts, the list is empty too. Your restored files stay, of course.

| State | Meaning | What to do |
| --- | --- | --- |
| **Running** | It is at work. You can leave the page | **Cancel** stops it. What it wrote stays in the folder |
| **Done** | Everything is in the folder | Open the folder |
| **Failed** | It stopped, or a part is missing | Read what is listed under **Not restored** or **Damaged** |
| **Cancelled** | You stopped it | Delete the folder, and start again if you want |

Do not mix it up with a [run](runs.md): a run brings a backup **in**, a restore takes one **out**. [Activity](dashboard:/activity) shows everything that ferrybox does in the background, not only backups.

A restore in the terminal is not on this page. It shows its progress there.

## Take it back

- **A restore**: delete the folder. Nothing else changed.
- **How long snapshots are kept**: **Retention** on the page of the job. If you raise it, old snapshots that are gone do not come back.
- **A deleted snapshot**: there is no undo.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| The folder exists already | ferrybox never writes over your files | Name a new one. Its parent folder must exist |
| Some files are not restored | Two names differ only in upper and lower case, and the disk of a Mac cannot hold both | Restore to a tar: `-tar FILE` keeps them all |
| A snapshot is damaged | A file on the disk of this computer broke | Take another snapshot. See [Checks](checks.md#integrity) |
| A program lost its special rights | Setuid and setgid are left off for safety | In a terminal: `-keep-setid` |
