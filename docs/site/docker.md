---
title: Docker
description: See whether Docker answers, what each container uses and used, and what to do when Docker cannot be reached.
---

ferrybox watches the Docker on this computer: if it answers, and how much CPU, memory and network each container uses, now and before. It only looks. It does not start, stop or change anything.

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

> [!WARNING]
> `colima restart` repairs a broken connection, but it stops every container. Those without a restart rule stay stopped.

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
| No CPU and memory of the machine | On macOS ferrybox can only look into Colima's | The containers are still measured |
