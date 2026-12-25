---
title: Runs and schedules
description: A run is one backup being fetched. How to start one, when they start by themselves, and what to do when one fails.
---

A run is one time that ferrybox fetches a backup. A good run leaves a [snapshot](restore.md). A bad one leaves a log that says why.

## When you need it

- You want a backup right now, for example before an update of the app.
- ferrybox told you that a backup failed or is late.

## What you see

Open [Runs](dashboard:/sync/runs). The newest is on top, with its state, how long it took and how much new data came. You can show only one job.

Open a run for its log. ferrybox keeps the newest 50 runs of each job.

Backups that an app [sends by itself](client.md) are not runs. You find those under [Snapshots](dashboard:/sync/snapshots).

## Run a backup now

Open the job and choose **Run now**, or open an old run and choose **Run again**.

```bash
ferrybox sync run shop/data
ferrybox sync runs ls shop/data
ferrybox sync runs log ID
```

**Cancel** stops a run. Then it leaves no snapshot, and the ones from before stay. In a terminal: `ferrybox sync runs cancel ID`.

## Schedule

Open the job and choose **Schedule**: every few hours, every day, every week, or only when you start it. The times are in the time zone of this computer.

```bash
ferrybox sync schedule set shop/data -daily 03:00
ferrybox sync schedule set shop/data -every 6h
ferrybox sync schedule set shop/data -weekly sun@03:00
ferrybox sync schedule ls
```

If the computer sleeps at that time, one run starts when it wakes up.

A job is **late** when it has had no good backup for too long. That is 2 days, or one day more than the time between runs. You can change it in the same dialog, or with `-alert-after 3d`.

## Take it back

- **Pause** and **Resume** in the **More** menu of the job, or `ferrybox sync schedule pause APP/JOB` and `ferrybox sync schedule resume APP/JOB`.
- No schedule at all: `ferrybox sync schedule rm APP/JOB`. **Run now** still works.
- Remove the job: `ferrybox sync jobs rm APP/JOB`. Its snapshots stay.

## What can go wrong

Open the run. The first line says what happened, and the log says more.

| You see | Why | What to do |
| --- | --- | --- |
| The host could not be reached | The server or your network is down | Wait. A scheduled run is tried again by itself, four times in the next hour and a half |
| ssh is waiting for your answer | It asks for a password or a host key | Answer in the dashboard, or with `ferrybox prompts` |
| It went over the job's size limit | More than 50 GB of new data in one run | Is a wrong folder in the job? If not, raise the limit: `-max-size 200G` |
| This Mac's disk is too full | Runs stop when less than 5 GB is free | Free some space, or see [Storage](storage.md) |
| The backup client failed there | Often a path that is not there, or a database that refuses the login | Read the end of the log |

For a database, see also [Databases](databases.md).
