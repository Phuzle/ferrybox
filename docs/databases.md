# Backing up databases

The [client](../clients/js/README.md) has presets for PostgreSQL, MySQL, MariaDB, MongoDB and Redis. Each runs the
database's own dump tool, on this machine or inside a container, and streams its output into the snapshot. The
dump touches no disk but the client's outbox, as any other source does.

A dump counts only if it is whole. The backup fails, and no snapshot is made, if the tool is missing, cannot connect,
exits with an error, is killed, or stops before the dump's proper end. A MongoDB dump with no collections fails too:
`mongodump` reports success for a database that does not exist.

| Preset | Tool | In the snapshot | Tested with |
| --- | --- | --- | --- |
| `postgres` | `pg_dump` | `<name>/<database>.sql` | 15, 16, 17, 18 |
| `mysql` | `mysqldump`, else `mariadb-dump` | `<name>/<database>.sql` | MySQL 8.4; MariaDB 10.11, 11.8 |
| `mongodb` | `mongodump --archive` | `<name>/<database>.archive`, or `all.archive` | 8.0 (tools 100.16) |
| `redis` | `redis-cli --rdb` | `<name>/dump.rdb` | 8.12 |

SQLite has its own source, `--sqlite`, which needs no dump tool.

ferrybox can also fetch dumps over SSH, with nothing installed on the server. The database's container is then an app of
its own, and its image needs no Node:

```
ferrybox sync apps add shop-db -on vps -docker shop-db-1
ferrybox sync jobs add shop-db/data -postgres main=shop
ferrybox sync run shop-db/data
ferrybox sync schedule set shop-db/data -daily 03:00
```

The options are `-host`, `-port`, `-user`, `-password-env` and, for an app on the host itself, `-container`; `-uri-env` and
`-oplog` for MongoDB; and `-tool` for MySQL and MariaDB. They are for every database of the job that takes them. After
`-for <name>` they are for that one only, such as a login of its own:

```
ferrybox sync jobs add shop/data -postgres main=shop -mysql old=shop -container shop-db-1 \
  -for old -container shop-old-1 -user backup -password-env OLD_PW -tool mariadb-dump
```

You can also describe the job under **New backup** in the dashboard; `ferrybox approve` in a terminal then sets it up.

All else on this page holds for these dumps too.

## Making a backup

```
# The database runs in a container that has its own tools, as the official images do.
ferrybox-client backup --job db --postgres main=shop --container shop-db-1

# The tools are installed on this machine, and the server is elsewhere.
SHOP_DB_PASSWORD=… ferrybox-client backup --job db --mysql main=shop \
  --db-host db.internal --db-user backup --password-env SHOP_DB_PASSWORD
```

```js
await ferry.backup({
  job: "db",
  sources: [
    { kind: "postgres", name: "main", database: "shop", container: "shop-db-1" },
    { kind: "redis", name: "cache", container: "shop-redis-1", passwordEnv: "REDIS_PASSWORD" },
  ],
});
```

- **`container`**: the tool runs there with `docker exec`. The container needs `sh`, and the user running the backup must
  be allowed to use Docker. `host` and `port` are then as seen from inside it; leave them out to reach its own server.
- **A tool older than the server** is refused, because its dump can be wrong without saying so. Run the preset in the
  database's own container, or update the client tools. `mongodump` and `redis-cli` have no such rule to check.

## Passwords

A password is never an option, so it cannot end up in `ps`, a log or the snapshot. The preset reads it from the
environment **where the tool runs**: the container's with `container`, this process's without.

`passwordEnv` (`--password-env`) names the variable. If that variable is empty and `<NAME>_FILE` is set, the password is
read from that file, as with Docker secrets. Without `passwordEnv` these are tried, in order:

| Preset | User | Password |
| --- | --- | --- |
| `postgres` | `PGUSER`, `POSTGRES_USER`, `POSTGRESQL_USERNAME`, else `postgres` for root | `PGPASSWORD`, `POSTGRES_PASSWORD`, `POSTGRESQL_PASSWORD`, else `~/.pgpass` |
| `mysql` | `root` if its password is known, else `MYSQL_USER` or `MARIADB_USER` | `MYSQL_PWD`, else that user's `MYSQL_…` or `MARIADB_…` variable, else `~/.my.cnf` |
| `mongodb` | `MONGO_INITDB_ROOT_USERNAME` | `MONGO_INITDB_ROOT_PASSWORD` |
| `redis` | the default user | `REDISCLI_AUTH`, `REDIS_PASSWORD` |

- **A user** cannot have a `:` or `@`, nor a host an `@`: a pasted login would put its password in commands and logs.
- **MongoDB** users are looked up in the `admin` database. For another one, or for TLS, put a `mongodb://` URI in a
  variable and name it with `uriEnv` (`--uri-env`).
- **Redis** in the official image has no password variable. If yours needs a password, add a variable that holds it to the
  container.

A backup user can be smaller than an administrator:

- PostgreSQL: a member of `pg_read_all_data`.
- MySQL: `SELECT, SHOW VIEW, TRIGGER, EVENT, LOCK TABLES` on the database, and `SHOW_ROUTINE` for stored procedures.
  MariaDB: the same, with `SHOW CREATE ROUTINE` (11.3 and newer) or `SELECT` on `mysql.proc` (older).
- MongoDB: the `backup` role.
- Redis: an ACL user with `+sync +replconf +ping`.

## Loading a dump back

First restore the file, then load it into a **new, empty** database, and check it before you point the app at it.
`ferrybox sync test` does not do this for you: of a dump it only checks that the bytes are intact.

```
ferrybox-client restore db@latest --to ./restored
```

The commands below run where the database's tools are. For a container, put `docker exec -i CONTAINER` in front and feed
the file in with `<` (then `-f -` for `psql`, and `--archive` without a name for `mongorestore`).

### PostgreSQL

```
createdb shop_new
psql -X -v ON_ERROR_STOP=1 -1 -d shop_new -f restored/main/shop.sql
```

`-1` loads everything or nothing. Use a `psql` at least as new as the `pg_dump` that made the dump: older ones do not
know its `\restrict` line. Roles belong to the server, not the database, so create the ones the dump names first.
`pg_dumpall --globals-only` lists them, and you can back that up with a command source.

### MySQL and MariaDB

```
mysql -e 'CREATE DATABASE shop_new'
mysql shop_new < restored/main/shop.sql
```

On MariaDB the client is `mariadb`. The dump holds tables, views, triggers, routines and events, but not users and their
rights. Only InnoDB tables are copied at one point in time; MyISAM tables may change while they are read.

### MongoDB

```
mongorestore --archive=restored/main/shop.archive
mongorestore --archive=restored/main/shop.archive --nsFrom='shop.*' --nsTo='shop_new.*'   # under another name
```

Without `oplog`, collections are read one after the other, so writes made meanwhile can be in one and not in another.
On a replica set, dump every database with `oplog: true` (`--oplog`) for one point in time, and load it with
`mongorestore --oplogReplay --archive=…`.

### Redis

Redis reads the file when it starts:

1. Stop Redis.
2. Copy `restored/cache/dump.rdb` to `dump.rdb` in its data folder (`CONFIG GET dir`), readable by Redis's user.
3. Start it with `appendonly no`. With `appendonly yes` it reads its append-only files and ignores `dump.rdb`; turn it
   back on with `CONFIG SET appendonly yes` once the data is there.

The dump is the whole server, and the Redis that loads it must be as new as the one that made it. For a cluster, back up
each primary.

## Anything else: a command

A `command` source stores what any command prints, with the same rule: exit status 0, or no snapshot.

```
ferrybox-client backup --job db --command roles=roles.sql --container shop-db-1 -- pg_dumpall -U postgres --globals-only
```

```js
{ kind: "command", name: "roles", argv: ["pg_dumpall", "-U", "postgres", "--globals-only"], container: "shop-db-1", filename: "roles.sql" }
```

- The command is a list of arguments, not shell text. For a pipeline, run a shell yourself, and mind that a shell reports
  only the last command's status: use `["bash", "-o", "pipefail", "-c", "…"]`.
- Arguments show in `ps`. Put secrets in `env` (library only), or in the container's environment.
- When the backup stops for any reason, the command is stopped too, also inside a container.
- What the command writes to stderr is shown only if it fails: the last lines, without passwords the client can recognise.
