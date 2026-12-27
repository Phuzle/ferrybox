---
title: Docker projects from a compose file
description: Paste or upload a compose file, see what it will make, start it, and change or update it later.
---

A compose file describes several containers that belong together, such as a web app and its database. ferrybox can start all of them at once, and look after them.

## Start a project

1. Open [Containers](dashboard:/docker/containers), choose **Run a container**, then **Compose file**.
2. Paste the file, drop it there, or choose it.
3. Choose **Check it**. Nothing is started yet.
4. Look at what will be made, then choose **Start**.

If the file has values such as `${DB_PASSWORD}`, add your `.env` file, or fill them in when ferrybox asks. Passwords are hidden while you type.

If a line is wrong, ferrybox says which one.

## What you see before it starts

- each service, with its image, ports, storage and limits
- which images have to be downloaded
- volumes and networks that will be made
- **profiles**, which are parts of the file you can switch on
- names and ports that are taken already

Ports are open to this computer only, unless you choose otherwise. To open them to other computers, or to use a folder of this computer, type your dashboard password.

## Files next to it

A compose file can name other files. ferrybox has only what you give it, and says what is missing.

| The file has | What to do |
| --- | --- |
| `env_file: api.env` | Add `api.env` |
| `./nginx.conf:/etc/nginx/nginx.conf` | Add `nginx.conf` |
| `./data:/data`, a folder | Use a volume, or the folder's whole path |
| `build: .` | Build the image in a terminal, then write its name as `image:` |
| `include:`, or `extends:` with a file | Put everything in one file |

## While it starts

You see each download, and each service until it works. A service with a health check counts when the check says yes. You can close the page: [Activity](dashboard:/activity) shows it too.

If something fails, you see the reason and the last lines of its log. What was made by then stays, so that you can look at it. **Remove what was made** takes it away.

## Later

The menu of the project in [Containers](dashboard:/docker/containers) has:

- **Edit file**: change it, see the difference, then apply it. Only what changed is made anew.
- **Update**: download newer images and use them.
- **Stop all** and **Start all**.
- **Remove project**: its containers, its networks and its file go. Volumes stay, unless you tick them.

> [!WARNING]
> A volume that you tick is removed with all data in it. That cannot be brought back.

A project that was started elsewhere shows where its file is. You can stop and start its containers. ferrybox does not edit, update or remove it: its file may need values that only the script that started it knows, and without them it could get other versions.

## In a terminal

```sh
ferrybox docker compose up compose.yaml
ferrybox docker compose ls
ferrybox docker compose update shop
ferrybox docker compose down shop
```

`up` reads the `.env` file beside it, and other files that it names. To change a project, change the file and run `up` again.

## On a server

It works the same for [Docker on a server](docker-servers.md). Switch to the server in the dashboard, or name it in a terminal:

```sh
ferrybox docker compose up --on web1 compose.yaml
ferrybox docker compose ls --on web1
```

- `docker compose` is needed on this computer only.
- The compose file and `.env` stay on this computer. The containers get their values.
- A folder or file in `volumes:` is one of the server. Write its whole path, such as `/srv/notes/data:/data`. `./data` would be a folder of this computer, so ferrybox refuses it.
- To give a container a small file, write its text in the compose file, under `configs:` with `content:`.
- The ports are the server's. Only the server itself reaches them, unless you choose otherwise.

If the connection breaks while a project starts, ferrybox tries again. If it does not come back, the project is **Not known**: it may run or not. Look at it when the server answers again.

## Where the files are kept

In ferrybox's own folder on this computer, under `docker/compose`. Only your user can read them. Passwords in them are hidden in the dashboard until you ask for them.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| docker compose is not here | ferrybox uses that program to read the file | Install it with the command that is shown, then check again |
| ferrybox does not do this | It would give a container power over this computer | Take the line out, or use `docker compose` in a terminal |
| Write the whole path there | On a server, a path must be the server's | Write it from `/` on, or use a volume |
| A name is taken | There is a project or container with it | Give the project another name |
| It was not started, as it waits for another | The other one failed first | Look at that one's log |
