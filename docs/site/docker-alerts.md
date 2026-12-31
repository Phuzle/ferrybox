---
title: Docker alerts
description: What ferrybox tells you about Docker and its containers, and how to find out what happened.
---

ferrybox watches Docker and tells you when something is wrong. It works from the start: there is nothing to set up.

[Alerts](dashboard:/alerts/now) lists what is wrong now, of Docker and of your hosts, the worst first. What is over is in [Earlier](dashboard:/alerts/earlier). Each one has a page that says what happened and what you can do. The [Overview](dashboard:/docker/overview) shows the same alerts.

## What ferrybox tells you

| Alert | When it starts | When it is over |
| --- | --- | --- |
| Docker can't be reached | No answer for 30 seconds | It answers again |
| Memory is running low | Less than 20% is left for 3 minutes | A quarter is free again |
| Something was ended for memory | At once | Memory is free again, or the container ran for 10 minutes |
| A container keeps restarting | More than 5 times in 10 minutes | It runs for 5 minutes |
| A health check fails | Docker calls the container unhealthy | It is healthy again for a minute |
| Disk space is running low | Less than 10% is left for Docker | 12% is free again |
| A log is large | It is over 1 GB | It is under 0.8 GB |
| A container is busy for long | Over 80% of its CPU or memory for 15 minutes | Under 70% for 5 minutes |
| Test containers are left behind | 10 or more run for 15 minutes without what removes them | Fewer than 5 still run |

Docker that you turned off yourself is no alert. Neither is a container that you stopped.

You are told once when an alert starts, and once when it is over. How that reaches you is in [Settings](dashboard:/settings/notifications).

## One problem, one notification

Often one problem causes many others. Then only the first one is told. All of them are in the list.

- **Docker has too little memory.** While that alert is open, a container that ran out of memory, was killed or fails its health check gets no notification of its own at first. The one alert says how many there are. What is still down or still fails is told as soon as there is memory again, and after an hour at the latest. A container that hits its own limit while Docker has memory left is another problem, and is told as ever.
- **A container keeps restarting.** While that alert is open, nothing else is told about this container.
- **The same problem is back.** If a container has the same problem again within 4 hours, its earlier alert opens again and says how often it happened. You are told again only if it stays: when it still goes on 15 minutes later. If it still comes and goes after a day, that is a new alert, and you are told.

This does not hold for an alert whose kind you turned off: it cannot speak for others, as you would hear of nothing.

## Test containers

Tests often start containers that fail on purpose, so you are never told about a single one. That goes for all containers with the label `org.testcontainers=true`, which testcontainers sets, or `ferrybox.temporary`.

Testcontainers has a helper container that removes the others after a test. If it was ended itself, they run on and take memory. When 10 or more are left like that, one alert says so, and how much memory they use. ferrybox never removes them because of this alert. Its page has a command that removes just these, not the containers of a test that runs with its helper. It names those that are left at that moment, so load the page again if it was open for a while. A [rule](docker-rules.md) can also stop them.

## Choose what to be told

Open [Rules](dashboard:/alerts/rules), then your computer or a server under **About Docker**. An alert that is off still shows up in the list. The one for a busy container is off at first.

With **Quiet hours** nothing is told in that time. What still goes on when they end is told then. Urgent ones can come through anyway: Docker can't be reached, and all of its memory is running low or used up.

**Snooze** keeps one alert quiet for an hour or until tomorrow morning. If it still goes on then, you are told again. **Always** means that this kind of alert is never told for this container. To take that back, use **Tell again** there.

## When memory ran out

There are two cases, and the alert says which one it was:

- **Docker ran out of memory.** The kernel ends programs to free some, often not the one that took it.
- **A container hit its own limit.** Only that container was ended. The others were not touched.

The page keeps apart what is certain and what is not. **Ended by the kernel** comes from the kernel's own log, so it is certain. **What was growing** was measured before it happened: a likely reason, no proof. What ended just after it is only listed as possible.

ferrybox reads the kernel's log only after a container ended this way. In Colima it can. If Docker runs on this computer itself, that works only where every user may read the log. Without it, the alert says what Docker told and no more.

What happened before ferrybox first saw the Docker on this computer is not told. If ferrybox did not run for a while, or could not reach Docker, it tells afterwards which containers ran out of memory in that time: for the last day, and as far as Docker still remembers. For a server that you just added, see [Docker on servers](docker-servers.md#alerts-and-rules).

> [!TIP]
> The best help against it is a limit for each large container. The page of the alert suggests one for those without.

## While Docker does not answer

Nobody can tell how the containers are then. So alerts about them are paused, and there is only the one that Docker can't be reached. After that, the others go on, and say how long nothing was measured.

## In a terminal

```sh
ferrybox docker alerts
ferrybox docker alerts show 12
ferrybox docker alerts snooze 12 tomorrow
ferrybox docker alerts wake 12
ferrybox docker alerts settings -off logs -quiet 22:00-08:00
```

The number is the one in the list. A snooze takes a time like `1h` or `2d`, `tomorrow` or `always`. Add `-json` for scripts.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| An alert came in the night | Quiet hours are off, or it was urgent | Turn them on with **Quiet hours** on the [Alerts](dashboard:/alerts/now) page |
| No notification for an alert in the list | Its kind is off, it is snoozed, or it is quiet time | Look in [Rules](dashboard:/alerts/rules), **About Docker** |
| The same, and none of these | Another alert speaks for it, you were told of it a few hours ago, or it is a test container | Nothing. Its page says when another alert speaks for it |
| The kernel's own log could not be read | ferrybox may not read it here | Nothing. The alert has what Docker said |
| An alert from long ago is gone | ferrybox keeps them for a year, and at most 1000 | Nothing |
