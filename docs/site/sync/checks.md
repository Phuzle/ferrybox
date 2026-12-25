---
title: Checks
description: Two checks that run by themselves, one for the stored files and one that really restores a backup.
---

A backup that you cannot restore is worth nothing. ferrybox has two checks for that. **Integrity** asks: are the stored files still intact? **Test restores** ask: does this backup work?

## When you need it

- You want to be sure, without doing a restore by hand.
- ferrybox told you that a backup is damaged or that a test failed.

| | Integrity | Test restores |
| --- | --- | --- |
| Looks at | Every stored piece of every app | One snapshot of an app |
| Finds | A broken disk, a changed file | A missing file, a broken SQLite database, a table that is suddenly empty |
| Runs | Every week by itself | As often as you choose, for each app |

## Integrity

Open [Integrity](dashboard:/sync/integrity). ferrybox reads all backups on the disk and compares each piece with its checksum. A **checksum** is a short number made from the content: if one letter changes, the number is another.

**Verify now** starts it at once. With many backups it can take long.

```bash
ferrybox snapshots scrub        # what the last check found
ferrybox snapshots scrub -now   # check now
```

In the command, **scrub** is the word for this check.

If something is **damaged**:

1. The page lists the snapshots that it touches. Other snapshots are fine.
2. Run a backup of that app now. If the app still has the same data, ferrybox fetches the broken piece again, and the damage is gone.
3. If more damage comes, your disk may be dying. Copy what matters to another disk.

To check one snapshot only, open it and choose **Check** in the **More** menu, or run `ferrybox snapshots verify shop/data`.

## Test restores

Open [Test restores](dashboard:/sync/tests). ferrybox restores a snapshot to a private folder on this computer, looks at the files, opens the SQLite databases in it, counts their rows, and deletes the copy.

Under **Test it**, choose for each app: **Never**, **After each backup**, **Every week** or **Every month**. **Test now** starts one at once.

```bash
ferrybox sync test shop/data
ferrybox sync tests schedule shop week
ferrybox sync tests ls
```

| Result | Meaning | What to do |
| --- | --- | --- |
| **Passed** | Everything that could be opened is fine | Nothing |
| **Partly tested** | The files are fine, but a part was not opened, such as a Postgres dump | Load that dump once yourself |
| **Look at it** | Something is odd, for example a table has far fewer rows than before | Open the test, and decide if that is right |
| **Failed** | A backup is not usable | Run a new backup, then test that |
| **Could not test** | The test itself had a problem. It says nothing about the backup | Read the message, for example that the disk is too full |

> [!NOTE]
> Dumps of Postgres, MySQL, MongoDB and Redis are checked, but not loaded. To be really sure, [load one](databases.md#load-a-dump-back) from time to time.

## Take it back

- Stop a test: **Cancel**, or `ferrybox sync tests cancel ID`.
- No more tests of an app: choose **Never**, or `ferrybox sync tests schedule shop off`.
- The weekly integrity check cannot be turned off.

A check never changes your backups or your app.
