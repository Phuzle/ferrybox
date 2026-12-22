# clients/js/pull

`bun run build:pull` (in `clients/js/`, also part of `bun run build`) writes the pull client, `src/pull.ts` as one file,
to `client.cjs` here, and `clients/js/embed.go` embeds it into the ferrybox binary. It is not committed. Without it
ferrybox builds and runs, but refuses to pull backups and says how to build the client.

`dumps.json` is committed: the guard and the database dump scripts of `src/command.ts` and `src/databases.ts`, for the
daemon to run on servers without Node or bun. After a change there, run `bun run build && bun run gen:dumps`; the unit
tests fail while it is out of date.
