---
title: Backups of an app
description: An app's databases, their backups in Sync, and restore with a button.
---

The **Backups** tab of an app lists its databases. [Sync](../sync/overview.md) makes and keeps their backups; **In Sync** opens them there.

## Restore with a button

1. Choose **Restore** beside a database.
2. Pick a backup.
3. **Load into a new database**: ferrybox loads it beside the real one. The app keeps working and visitors see nothing.
4. Look: the page shows the rows of each table, in the backup and now.
5. **Swap** puts the backup in place. The app stops for a few seconds. Or **Throw away**, and nothing changes.

After a swap, the database from before is kept beside it, so you can go back.
