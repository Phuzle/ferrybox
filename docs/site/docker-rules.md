---
title: Docker rules
description: Let ferrybox stop, start or limit containers by itself, and repair the connection to Docker.
---

A rule does something with your containers by itself: it turns a project off at night, or tells you when a container uses too much.

No rule is on until you turn it on or add it. See [Automation](dashboard:/docker/rules).

## Add a rule

Choose **New rule**, pick when it should act, and fill in the sentence:

- **At set times**: stop a container, a project or every container at a time, on every day, on weekdays or at weekends. It can start them again at another time.
- **When busy**: when a container uses much of its memory or CPU for some minutes, tell you, restart it, stop it, or limit its CPU.
- **When idle**: stop a container after some hours without activity.

Under the sentence you see what the rule would have done in the last 7 days. Nothing is done for that.

In a terminal:

```bash
ferrybox docker rules preview idle -project docs -hours 4   # what it would have done
ferrybox docker rules add idle -project docs -hours 4
ferrybox docker rules add schedule -project shop -stop 22:00 -start 06:00 -days weekdays
ferrybox docker rules add threshold -container web -of memory -percent 80 -minutes 5 -do tell
ferrybox docker rules                                       # all rules, with their IDs
```

## Protected containers

No rule stops, restarts or limits a protected container. You still can.

Known databases and stores, such as Postgres, MySQL, MongoDB, Redis and MinIO, are protected from the start, unless they are test containers. ferrybox knows them by the name of their image. Change it with the switch **Protected** on the page of the container, or in a terminal:

```bash
ferrybox docker protect my-store
ferrybox docker unprotect shop-redis
```

ferrybox remembers it by the container's name, so it stays when the container is made again.

> [!WARNING]
> A database with a name of your own, such as `shop/db`, is not recognised. Protect it yourself.

## What a rule goes by

### Times

A rule goes by this computer's clock, also when summer time begins or ends. It starts only what it stopped itself. If you start or stop such a container by hand meanwhile, the rule leaves it as it is.

If this computer slept through a stop, the rule does it on waking, as long as the time to start again has not come. Without a time to start, it does it up to 4 hours late. A start that was missed is made up for.

A project stops in the right order: first what needs others, then what they need. It starts the other way around.

### Memory and CPU

The percentage is of the container's own limit. Without a limit, it is of all that Docker's machine has. The average of each minute has to be that high, for all of the minutes.

A rule can limit the CPU and never the memory: a memory limit below what a container uses ends it.

### Activity

A container is idle in a minute when all of this is true:

- it used less than 2% of one CPU core on average,
- it never used 10% or more of a core for 10 seconds,
- it sent and received less than 500 bytes a second, together.

A health check that does a lot of work counts as activity. A container that another one needs is not idle while the other is busy.

Only time that ferrybox watched counts. After sleep, a restart of ferrybox, or a time without Docker, the hours start over.

### Always

- Just before it acts, a rule looks at the container again. If it is not as expected, the rule does nothing and says why in its log.
- After it did something to a container, it leaves that one alone for 30 minutes. You can change that. Rules with set times do not wait.
- While Docker does not answer, rules about containers wait.
- To turn a rule off stops it at once, also in the middle of a project.

## Test containers

One rule is there from the start, and off: it stops test containers without activity, and also when memory is low if you want. Low means that less than a fifth of the memory of Docker's machine is left.

It touches only the containers you ran as a **Test container**, and those that Testcontainers made.

## Automatic repair

With Colima, the connection from this computer to Docker can break while Docker and your containers still run. Turn on **Automatic repair** on the [Automation](dashboard:/docker/rules) page, and ferrybox makes a new connection when Docker was out of reach for 30 seconds.

It never stops or restarts a container, or Colima. It tries 3 times at most, with longer pauses between. If that does not help, it tells you and stops trying. It begins anew once Docker has answered for 10 minutes.

You can let it do this only between two times of the day.

## See what a rule did

The page of a rule lists what it did, and why it did not. The [timeline](dashboard:/timeline) has it too, with the words "by the rule". You are told when a rule fails, and when a container used too much.

```bash
ferrybox docker rules show tests
ferrybox docker rules off tests
```

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| It is protected, so a rule cannot stop it | All containers of the rule are databases or stores, or you protected them | Pick something else, or turn **Protected** off |
| Left it alone: started or stopped by someone else | You, or a program, were faster | Nothing. The rule goes on the next time |
| Did not stop it: this computer slept | It woke when the time to start had passed | Nothing |
| An idle container is not stopped | A health check keeps it busy, or a busy one needs it | Use a rule with set times |
| It stops trying to repair | A new connection did not help 3 times | Run `ferrybox docker diagnose` |
