---
title: Storage
description: How much disk space your backups use, how fast they grow, and how to use less.
---

The Storage page shows how much disk your backups use and when it could get tight.

## When you need it

- Your disk is getting full.
- You want to keep backups longer, and ask yourself if there is room.

## What you see

Open [Storage](dashboard:/sync/storage):

- **Backups**: what all snapshots use together.
- **Free on this Mac**: what is left on the disk.
- **Growing by**: how fast the backups grow.
- **Backups stop at**: when less than 5 GB is free, new backups stop, so that your computer goes on working.

Below that is each app, with its share and what it adds in a day.

The numbers are smaller than you may expect. Each piece of data is stored once, also when 30 snapshots have it. So 30 daily backups of 10 GB are often little more than 10 GB.

## Use less space

Keep fewer snapshots. Open the job under [Snapshots](dashboard:/sync/snapshots) and choose **Retention**. There are two rules, and a snapshot stays if one of them says so:

- **Keep for** a number of days. Normal is 30.
- **Always keep the newest** ones. Normal is 7.

```bash
ferrybox snapshots keep shop/data
ferrybox snapshots keep shop/data -days 14 -last 7
```

If that gives snapshots up, the dialog says how many and asks you first.

You can also:

- Delete one snapshot: open it, then **More**, **Remove**.
- Take a folder with caches or logs out of the job.
- Delete an app that you no longer have: **More**, **Remove** on its page.

> [!WARNING]
> A snapshot that is gone does not come back. If you set a longer time later, it holds for new snapshots only.

## Why the space is not free at once

Snapshots go once a day. The pieces that no snapshot needs any more go in a daily sweep after that, at the earliest 7 days after they were last sent. So give it about a week.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| Backups fail, and the disk is too full | Less than 5 GB is free | Make room, then **Run now** |
| One app grows fast | Often log files, or a dump that is compressed. A compressed file looks all new each time | Leave logs out, and let ferrybox do the compression |
