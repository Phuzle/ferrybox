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

Docker that you turned off yourself is no alert. Neither is a container that you stopped.

You are told once when an alert starts, and once when it is over. How that reaches you is in [Settings](dashboard:/settings/notifications).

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
| The kernel's own log could not be read | ferrybox may not read it here | Nothing. The alert has what Docker said |
| An alert from long ago is gone | ferrybox keeps them for a year, and at most 1000 | Nothing |
