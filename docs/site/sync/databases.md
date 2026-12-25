---
title: Databases
description: Back up PostgreSQL, MySQL, MariaDB, MongoDB, Redis and SQLite, and load a dump back.
---

You cannot just copy the files of a database that is running: the copy could be half old and half new. So ferrybox asks the database for a **dump**, a file with everything in it, and stores that.

## When you need it

- An app keeps its data in PostgreSQL, MySQL, MariaDB, MongoDB or Redis.
- You have a dump and want to [load it back](#load-a-dump-back).

SQLite is a file, and needs no dump: use `-sqlite name=path`. ferrybox copies it safely while the app writes.

## Back up a database on a server

In the dashboard: open [New backup](dashboard:/sync/new) and add the database under **What to back up**.

In a terminal, a database in a container is an app of its own. The container needs no Node.js.

```bash
ferrybox sync apps add shop-db -on vps -docker shop-db-1
ferrybox sync jobs add shop-db/data -postgres main=shop
ferrybox sync run shop-db/data
ferrybox sync schedule set shop-db/data -daily 03:00
```

`main` is your name for it, and `shop` is the name of the database.

| Database | Option | File in the snapshot |
| --- | --- | --- |
| PostgreSQL | `-postgres main=shop` | `main/shop.sql` |
| MySQL, MariaDB | `-mysql main=shop` | `main/shop.sql` |
| MongoDB | `-mongodb main=shop`, or `-mongodb main` for every database | `main/shop.archive`, or `main/all.archive` |
| Redis | `-redis cache` | `cache/dump.rdb` |

A dump counts only if it is whole. If the tool is missing, cannot connect, ends with an error, is killed or stops too early, the backup fails and there is no snapshot. A MongoDB dump without any collection fails too, because `mongodump` reports success for a database that does not exist.

## Passwords

You never give ferrybox the password of a database. The dump tool reads it from an environment variable **where the tool runs**. With the official images it is there already, so you do not have to do anything.

If yours has another name, give the **name** of the variable: `-password-env SHOP_DB_PASSWORD`. If that variable is empty and `SHOP_DB_PASSWORD_FILE` is set, the password is read from that file, as with Docker secrets.

Without a name, these are tried in order:

| Database | User | Password |
| --- | --- | --- |
| PostgreSQL | `PGUSER`, `POSTGRES_USER`, `POSTGRESQL_USERNAME`, else `postgres` for root | `PGPASSWORD`, `POSTGRES_PASSWORD`, `POSTGRESQL_PASSWORD`, else `~/.pgpass` |
| MySQL, MariaDB | `root` if its password is known, else `MYSQL_USER` or `MARIADB_USER` | `MYSQL_PWD`, else the `MYSQL_…` or `MARIADB_…` variable of that user, else `~/.my.cnf` |
| MongoDB | `MONGO_INITDB_ROOT_USERNAME` | `MONGO_INITDB_ROOT_PASSWORD` |
| Redis | the default user | `REDISCLI_AUTH`, `REDIS_PASSWORD` |

- A user cannot have a `:` or `@` in the name, nor a host an `@`: a pasted login would put its password in commands and logs.
- MongoDB users are looked up in the `admin` database. For another one, or for TLS, put a `mongodb://` address in a variable and name it with `-uri-env`.
- Redis in the official image has no variable for a password. If yours needs one, add a variable that holds it to the container.

## Load a dump back

First [restore](restore.md) the file. Then load it into a **new, empty** database, and look at it before your app uses it.

```bash
ferrybox restore shop-db/data -to ./restored
```

The commands below run where the tools of the database are. For a container, put `docker exec -i CONTAINER` in front and feed the file in with `<`. Then use `-f -` for `psql`, and `--archive` without a name for `mongorestore`.

### PostgreSQL

```bash
createdb shop_new
psql -X -v ON_ERROR_STOP=1 -1 -d shop_new -f restored/main/shop.sql
```

`-1` loads everything or nothing. Use a `psql` at least as new as the `pg_dump` that made the dump: older ones do not know its `\restrict` line.

Roles belong to the server, not to the database. Create the ones that the dump names first. `pg_dumpall --globals-only` lists them, and you can back that up [with a command](#anything-else-a-command).

### MySQL and MariaDB

```bash
mysql -e 'CREATE DATABASE shop_new'
mysql shop_new < restored/main/shop.sql
```

On MariaDB the client is `mariadb`. The dump holds tables, views, triggers, routines and events, but not users and their rights. Only InnoDB tables are copied at one point in time. MyISAM tables may change while they are read.

### MongoDB

```bash
mongorestore --archive=restored/main/shop.archive
mongorestore --archive=restored/main/shop.archive --nsFrom='shop.*' --nsTo='shop_new.*'   # under another name
```

Without `-oplog`, collections are read one after the other. So a write in that time can be in one and not in another. On a replica set, dump every database with `-oplog` for one point in time, and load it with `mongorestore --oplogReplay --archive=…`.

### Redis

Redis reads the file when it starts:

1. Stop Redis.
2. Copy `restored/cache/dump.rdb` to `dump.rdb` in its data folder (`CONFIG GET dir`). The user of Redis must be able to read it.
3. Start it with `appendonly no`. With `appendonly yes` it reads its append-only files and ignores `dump.rdb`. Turn it back on with `CONFIG SET appendonly yes` once the data is there.

The dump is the whole server. The Redis that loads it must be as new as the one that made it. For a cluster, back up each primary.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| The tool is older than the server | Its dump could be wrong without saying so, so it is refused | Run it in the container of the database, or update the client tools |
| The login fails | The password is not in one of the variables above | Name the variable with `-password-env` |
| The tool is not found | It is not in that container | Name the container that has it, with `-container` |

A [test restore](checks.md#test-restores) does not load a dump. It only checks that the bytes are intact.

## Details

**Tools and versions.** These versions are tested:

| Database | Tool | Tested with |
| --- | --- | --- |
| PostgreSQL | `pg_dump` | 15, 16, 17, 18 |
| MySQL, MariaDB | `mysqldump`, else `mariadb-dump` | MySQL 8.4, MariaDB 10.11 and 11.8 |
| MongoDB | `mongodump --archive` | 8.0 (tools 100.16) |
| Redis | `redis-cli --rdb` | 8.12 |

`mongodump` and `redis-cli` have no rule about the version of the server that could be checked. A dump goes straight into the backup and touches no disk on the way, except the outbox of the client.

**Options of `ferrybox sync jobs add`.** `-host`, `-port`, `-user`, `-password-env` and, for an app on the host itself, `-container`. `-uri-env` and `-oplog` are for MongoDB, and `-tool` is for MySQL and MariaDB. They hold for every database of the job that takes them. After `-for NAME` they hold for that one only, such as a login of its own:

```bash
ferrybox sync jobs add shop/data -postgres main=shop -mysql old=shop -container shop-db-1 \
  -for old -container shop-old-1 -user backup -password-env OLD_PW -tool mariadb-dump
```

**A smaller user.** The user for backups does not have to be an administrator:

- PostgreSQL: a member of `pg_read_all_data`.
- MySQL: `SELECT, SHOW VIEW, TRIGGER, EVENT, LOCK TABLES` on the database, and `SHOW_ROUTINE` for stored procedures. MariaDB: the same, with `SHOW CREATE ROUTINE` (11.3 and newer) or `SELECT` on `mysql.proc` (older).
- MongoDB: the `backup` role.
- Redis: an ACL user with `+sync +replconf +ping`.

### With the client

An app that [sends its own backups](client.md) has the same presets. Each one runs the tool on that machine, or in a container.

```bash
# The database runs in a container that has its own tools, as the official images do.
ferrybox-client backup --job db --postgres main=shop --container shop-db-1

# The tools are on this machine, and the server is elsewhere.
SHOP_DB_PASSWORD=… ferrybox-client backup --job db --mysql main=shop \
  --db-host db.example.com --db-user backup --password-env SHOP_DB_PASSWORD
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

- With `container`, the tool runs there with `docker exec`. The container needs `sh`, and the user that runs the backup must be allowed to use Docker. `host` and `port` are then as seen from inside it. Leave them out to reach its own server.
- `passwordEnv` (`--password-env`) names the variable, in the container if there is one, else in the environment of the client. A password is never an option, so it cannot end up in `ps`, a log or the snapshot.
- For MongoDB there are `uriEnv` (`--uri-env`) and `oplog: true` (`--oplog`).

### Anything else: a command

The client can also store what any command prints. The rule is the same: exit status 0, or no snapshot.

```bash
ferrybox-client backup --job db --command roles=roles.sql --container shop-db-1 -- pg_dumpall -U postgres --globals-only
```

```js
{ kind: "command", name: "roles", argv: ["pg_dumpall", "-U", "postgres", "--globals-only"], container: "shop-db-1", filename: "roles.sql" }
```

- The command is a list of arguments, not shell text. For a pipeline, run a shell yourself, and mind that a shell reports only the status of the last command: use `["bash", "-o", "pipefail", "-c", "…"]`.
- Arguments show in `ps`. Put secrets in `env` (library only), or in the environment of the container.
- When the backup stops for any reason, the command is stopped too, also inside a container.
- What the command writes to stderr is shown only if it fails: the last lines, without passwords that the client can recognise.
