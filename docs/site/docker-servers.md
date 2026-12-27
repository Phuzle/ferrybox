---
title: Docker on servers
description: Look after Docker on your servers, over ssh, with nothing installed there.
---

ferrybox does for Docker on a server what it does for Docker on this computer: charts, logs, limits, start and stop, projects from a compose file, alerts, rules and cleanup. It goes in over ssh. Nothing is installed on the server, and no port is opened there.

## What it needs

- The server is one of your [hosts](ssh/hosts.md), and you can log in to it without typing a password: with a key, not a question.
- Docker 25 or newer runs there.
- Your user there may use Docker: it is `root`, or in the group `docker`.

## Add a server

```bash
ferrybox docker servers add web1
```

ferrybox connects and looks if Docker answers. It adds the server only if it does. If not, it says what is missing, and changes nothing.

| It says | What to do |
| --- | --- |
| Your user may not use Docker there | Run the command it shows, on the server. It adds your user to the group `docker` |
| ssh needs a password | [Put a key on the server](keys/install.md) |
| The server's key is not known, or it changed | Log in once with `ferrybox ssh web1`, and compare the key |
| Docker was not found | Install Docker there. [Server setup](ssh/server-setup.md) can do it on a new server |
| The ssh server does not let ferrybox reach Docker's socket | Allow `AllowStreamLocalForwarding` in the server's `sshd_config`, and restart sshd |
| Docker is too old | Upgrade Docker on the server to 25 or newer |

> [!WARNING]
> Who may use Docker on a server can do there what `root` can. Add only a user you trust with that.

## Use it

Every docker command takes `--on` and the name of the server:

```bash
ferrybox docker servers                     # all of them, with their problems
ferrybox docker status --on web1
ferrybox docker containers --on web1
ferrybox docker logs -f --on web1 api
ferrybox docker restart --on web1 api
ferrybox docker compose up --on web1 compose.yaml
```

`--on` can also stand right after `docker`. For `docker alerts settings` that is its only place, since that command has an `-on` of its own: `ferrybox docker --on web1 alerts settings`.

What you name is on the server: `-v /srv/site:/site` is the server's folder, so write its whole path. `-p 8080:80` is the server's port 8080, and only the server itself reaches it. To reach it from here, use a [tunnel](ssh/tunnels.md). The same holds for [a compose file](docker-compose.md#on-a-server).

## Alerts and rules

[Alerts](docker-alerts.md) are on for a server, and each one names it. [Rules](docker-rules.md) are off until you turn them on, for each server by itself.

ferrybox looks every 10 seconds while you have the server open, and once a minute when you don't. So an alert can come a minute later than on this computer.

If a container is ended because it needs too much memory, the alert says its limit, how often it happened and when. That also holds for the last day before you added the server, as far as Docker there still remembers.

## When the connection breaks

ferrybox connects again by itself, at once after this computer slept or changed networks. An alert comes after 2 minutes. There is none while this computer has no network.

```bash
ferrybox docker diagnose --on web1   # what is wrong, and what to do
ferrybox docker repair --on web1     # connects again now
```

No container is restarted by this.

## Remove a server

```bash
ferrybox docker servers remove web1
```

ferrybox forgets the server, with its charts, alerts and rules. Nothing changes on the server.

The compose files of projects that you started there from here are deleted too, and ferrybox names those projects before it asks. They run on, but ferrybox can no longer change them. If you still need a file, copy it first.

## What is different on a server

- CPU and memory of the server are what its containers use together. ferrybox does not see its other programs.
- The size of the log files is not known.
- Docker says that a container ran out of memory, but not which program in it.
- ferrybox can't check beforehand if another program has a port. Docker says so when the container starts.
- The connection uses the ssh settings of the host. Tunnels written there with `LocalForward` open with it too.
