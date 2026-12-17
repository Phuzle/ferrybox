# ferrybox

Self-hosted backups that come to you. ferrybox is a small daemon that runs on your own machine (a MacBook, a home
server, any box with disk) and collects backups from your servers, with no S3 or other storage service in between.

> **Status: planning.** Nothing works yet. This README describes what v1 is meant to do.

- **Push or pull.** Apps push with the `@phuzle/ferrybox` npm package, or the daemon pulls over SSH and runs the client
  next to the app, whether it runs in Docker, under pm2 or systemd, or as a plain process.
- **Streams like container images.** Data is cut into content-addressed blobs; only blobs the store doesn't have are
  sent, in parallel, each checked by hash as it arrives. Restores stream the same way.
- **Databases and files.** Folders, files, stdin, and consistent dumps of SQLite, Postgres, MySQL/MariaDB, MongoDB and
  Redis.
- **Never loses a copy.** Nothing is deleted on a server until the copy is verified; retention never removes the last
  good snapshot.
- **One binary, one dashboard.** `brew install`, `ferrybox setup`, then a local dashboard for connections, tenants,
  snapshots and restores.

## License

[AGPL-3.0](LICENSE)
