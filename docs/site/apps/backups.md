---
title: Backups of an app
description: An app's databases, their backups in Sync, and restore with a button.
---

The **Backups** tab of an app lists its databases. [Sync](../sync/overview.md) makes and keeps their backups; **Open in Sync** opens them there. It also says when the newest backup has no tables: then there is nothing in it to restore.

## Restore with a button

1. Choose **Restore** beside a database.
2. Pick a backup.
3. **Load into a new database**: ferrybox loads it beside the real one. The app keeps working and visitors see nothing.
4. Look: the page shows the rows of each table, in the backup and now.
5. **Swap** puts the backup in place. The app stops for a short time during a swap, and starts again by itself. Or choose **Throw away**, and nothing changes.

After a swap, the database from before is kept beside it, so you can go back.

ferrybox checks first that the disk has room for both. Redis keeps its data in memory, so for Redis it checks the memory too. If there is not enough, it says so and changes nothing.

A PostgreSQL backup does not hold the database's own settings (`ALTER DATABASE … SET`). If your database has some, the page names them before you swap, so you can set them again. Who may connect to the database stays the same: until the swap, no app can connect to the loaded copy.
