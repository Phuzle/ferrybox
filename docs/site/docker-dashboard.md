---
title: Docker in the dashboard
description: See if Docker works, what your containers use, read their logs, set limits, and run a new container.
---

The Docker pages show the containers on this computer. You can start and stop them, read their logs, and run new ones, without a terminal.

Nothing has to be set up. ferrybox finds Docker by itself, in [Colima](https://github.com/abiosoft/colima) or anywhere else on this computer.

## Is it well?

[Overview](dashboard:/docker/overview) answers three questions:

- **Does Docker answer?** The word beside the title says so.
- **What fills up?** Memory, processor and disk of the machine Docker runs on.
- **What needs a look?** Each line opens the place that helps.

A container needs a look when it

- keeps restarting,
- is unhealthy, which means its own health check fails,
- uses 90% or more of its memory limit,
- has a log of 500 MB or more.

Docker's disk needs one when it is 85% full. [Docker cleanup](docker-cleanup.md) shows what can be freed.

## Containers

[Containers](dashboard:/docker/containers) lists all of them by project, with trouble first. **By memory** puts the biggest user on top.

The menu at the end of a row starts, stops and restarts a container. If others need it, ferrybox asks first. A project has the same menu, for all of its containers at once: what others need starts first and stops last.

A container has to be stopped before you can remove it. Its log and what it wrote inside itself go with it. Its volumes stay.

## One container

Click a name to see more:

- **Overview**: how much memory or CPU it used, from the last hour to the last year. A gap in the line is a time when it did not run, or when nobody measured.
- **Logs**: new lines come in by themselves. Scroll up to stop at a place, and to the end to go on. **Only errors** guesses by the words in a line.
- **Details**: its command, its environment and where it stores things. Passwords and keys that ferrybox recognises are hidden.

## Limits

A limit keeps one container from taking all the memory. Open **Change limits**: it works at once, without a restart. ferrybox suggests one from the most it used in 30 days.

> [!WARNING]
> With a limit below what it uses now, Docker ends the container. ferrybox asks before it does that.

## Run a container

**Run a container** needs only the name of an image, such as `postgres:17`. Or paste a whole `docker run` command: the form is filled in from it, and says what it left out.

- **Ports** are open to this computer only, unless you say otherwise.
- **Storage** is a volume, which Docker keeps, or a folder of this computer. What is written anywhere else is lost when the container is removed.
- **Environment** takes the text of a `.env` file too.

To use a folder of this computer, or to open a port to other computers, type your dashboard password.

To make another one like one you have, open its menu and choose **Run another like this**. It gets a name, ports and volumes of its own. Hidden values have to be filled in again.

To start several containers that belong together, choose **Compose file**. See [Docker projects from a compose file](docker-compose.md).

## When Docker does not answer

The pages keep the last list they had, and say from when it is. Nothing can be started or stopped until Docker answers again.

If only the connection to Colima broke, your containers still run. Choose **Repair the connection**: ferrybox makes a new one. It takes up to half a minute, and no container is restarted. A port that could not be brought back is listed with the reason.

## Colima

[Colima](dashboard:/docker/colima) is about the small virtual machine that Docker runs in: its size, and what ferrybox looked at to know how it is. On a Mac you can also start, stop and restart it here, and change its processors, memory and disk under **Settings**.

A stop or a restart stops every container. ferrybox shows you which ones, and which start again, before anything happens. More about it is in [Docker in a terminal](docker.md#start-and-stop-colima).

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| A port is taken | Another program or container uses it | Take the free port that is offered |
| There is no image with that name | It is misspelled, or private | Check the name. For a private one, run `docker login` in a terminal first |
| It ended at once | It lacks a value, or its command is wrong | Read the end of its log, then change it and try again |
| Docker can't see that folder | The virtual machine does not have it | Use a folder in your home folder |
| ferrybox does not do this from a web page | It would give a container power over this computer | Run it in a terminal |
| ferrybox found no Docker | None is installed or it was never started | Start Docker. The pages fill by themselves |
