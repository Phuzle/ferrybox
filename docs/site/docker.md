---
title: Docker in a terminal
description: See whether Docker answers and what each container uses, run and stop containers, and repair a broken connection to Docker.
---

ferrybox watches the Docker on this computer: if it answers, and how much CPU, memory and network each container uses, now and before. You can also start, stop, remove and run containers, read their logs, and repair the connection to Docker. ferrybox changes nothing by itself. For the same in the browser, see [Docker in the dashboard](docker-dashboard.md). For Docker on your servers, see [Docker on servers](docker-servers.md).

## What it finds

Nothing has to be set up. ferrybox looks for Docker in this order, and uses the first that answers:

1. [Colima](https://github.com/abiosoft/colima), with all its profiles
2. The socket in `$DOCKER_HOST`, if the background service of ferrybox has it. Your terminal does not hand it on
3. `/var/run/docker.sock`, if there is no `$DOCKER_HOST`

If there is none, it looks again every minute. ferrybox in its own container cannot watch Docker.

## Is Docker well?

```bash
ferrybox docker status
```

| State | What it means |
| --- | --- |
| healthy | Docker answers |
| unreachable | Docker and your containers run in the virtual machine of Colima, but the connection to it is broken |
| not working | The virtual machine runs, but Docker in it does not answer, or ferrybox cannot tell |
| stopped | Docker, or the virtual machine it runs in, is not running |

One slow answer is no alarm: ferrybox asks every 5 seconds, and believes the second failure.

## When Docker cannot be reached

Begin here. It says what is wrong, how ferrybox saw it, what is affected and what to do.

```bash
ferrybox docker diagnose
```

> [!NOTE]
> `colima status` can say that all is well while nothing can reach Docker. It looks at the virtual machine, not at the connection to it.

If it says that Docker is unreachable, repair the connection:

```bash
ferrybox docker repair
```

It makes a new connection to the virtual machine of Colima, and brings back Docker's socket and the ports of your containers. No container is restarted. It takes up to half a minute. The Colima page of the dashboard has the same as a button.

If that fails, or Docker in the virtual machine does not answer, restart Colima. This stops every container, so ferrybox shows them and asks first:

```bash
ferrybox docker colima restart
```

> [!WARNING]
> `colima restart` restarts the virtual machine too, but containers without a restart rule stay stopped after it. ferrybox starts those that ran before.

## Start and stop Colima

This is for Colima on a Mac.

```bash
ferrybox docker colima            # does it run, and with which settings
ferrybox docker colima stop       # shows what stops, and asks
ferrybox docker colima start
ferrybox docker colima restart
```

Before a stop or a restart, ferrybox lists each container that runs, and says how it comes back:

| Container | After a restart |
| --- | --- |
| Has the restart rule `always` or `unless-stopped` | Docker starts it again |
| Has no restart rule, or `on-failure` | ferrybox starts it again. In a Compose project, what others need comes first |
| Was started with `--rm` | Docker removes it when it stops |

After a stop, ferrybox starts its part of the list when you start Colima with ferrybox. If it cannot see what runs, it stops nothing.

It goes on when you close the terminal or the browser, and [Activity](dashboard:/activity) shows each step. If ferrybox itself ends in the middle, it says at its next start what is missing. `ferrybox docker colima start` then starts only that.

ferrybox starts Colima through a job of macOS, so Colima runs on when ferrybox ends. This job does not start Colima when you sign in. If you have a job for that, such as the one of `brew services`, ferrybox leaves it as it is. The `colima` command works as before.

Add `-profile NAME` for another profile of Colima.

## Give Colima more memory

```bash
ferrybox docker colima set -memory 12 -restart
```

`-cpus` sets the processors, `-memory` and `-disk` are in GB. Without `-restart` the settings are saved, and in use after the next restart.

- The disk can only become larger. Making it smaller would lose what is on it
- A quarter of this computer's memory, and at least 4 GB, stays free for macOS
- ferrybox changes only these lines of Colima's settings file, and keeps a copy of the old file in `docker/colima/backups` in its own folder

## What the containers use

```bash
ferrybox docker containers        # what runs, with CPU and memory
ferrybox docker containers -all   # stopped ones too
```

100% CPU is one core. Memory is without the files that the kernel only keeps to be fast.

## What they used

```bash
ferrybox docker history              # the machine that Docker runs on
ferrybox docker history -range 7d web   # one container
```

The ranges are `1h`, `24h`, `7d`, `30d` and `1y`. ferrybox keeps every 10 seconds for a day, every minute for 30 days and every hour for a year. A container that is made again with the same name goes on with its history. A `-` is a time when nobody measured: the container, Docker or ferrybox did not run.

## Start, stop and remove

```bash
ferrybox docker stop web
ferrybox docker start web
ferrybox docker rm web          # asks first
ferrybox docker logs -f web     # goes on with new lines
```

Only a stopped container can be removed. Its volumes stay.

## Change the limits

```bash
ferrybox docker limits -m 1g --cpus 2 web
```

It works at once, without a restart. `0` means no limit. If the container uses more memory than the new limit, ferrybox refuses, as Docker could end it. `-force` does it all the same.

## Run a container

```bash
ferrybox docker run --name db -p 5432:5432 -v data:/var/lib/postgresql/data -e POSTGRES_PASSWORD=change-me postgres:17
```

The options are those of `docker run`. In the dashboard, open **Docker**, then **Containers**, then **Run a container**. You can paste a whole `docker run` command there.

ferrybox downloads the image if it is not here, starts the container, and watches for some seconds if it stays up. If it ends at once, you see its last lines.

- A port can be reached only from this computer. `-p 0.0.0.0:5432:5432` opens it to others
- ferrybox refuses what would give a container your computer: `--privileged`, the network of the host, your home folder, your keys, and Docker's socket
- In the dashboard, a folder of this computer or a port that is open to others needs your password first, as a terminal does

## In scripts

Every command has `-json`. `status` and `diagnose` end with 0 if Docker is healthy, with 3 if it is not, and with 1 if ferrybox could not say.

```bash
ferrybox docker status -json || ferrybox docker diagnose
```

Passwords and tokens in the settings of a container do not leave ferrybox. It guesses which they are, and leaves out too much rather than too little.

## What it costs

`ferrybox docker usage` shows what ferrybox itself uses: CPU, memory, and the size of the history. The history of 40 containers takes about 60 MB after a year.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| Docker is not found | It is another kind, or it has its socket elsewhere | Make `/var/run/docker.sock` a link to its socket |
| This user may not use Docker's socket | On Linux only some users may | Add your user to the `docker` group, and sign in again |
| A port is not back after a repair | Another program has it now | Stop that program, then restart the container |
| Colima cannot be stopped here | A job of yours starts it again whenever it ends | Do what the message says, for example `brew services stop colima` |
| Colima does not start with new settings | This computer has too little free memory or disk | Set the old ones: `ferrybox docker colima set`, then `start` |
| No CPU and memory of the machine | On macOS ferrybox can only look into Colima's | The containers are still measured |
