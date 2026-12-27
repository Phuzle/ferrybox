---
title: Monitoring
description: Measure a server all the time, also while your computer is off, and see what it used and what happened.
---

ferrybox can put a small program on a server that measures it: processor, memory, disks, network, and each container. It measures all the time. ferrybox fetches the figures over ssh and shows them as charts.

So you see what a server used last night, even if your computer was off. It can also send you [alerts](../alerts.md) itself. No port is opened on the server, and no other company gets the figures.

## What it needs

- The server is one of your [hosts](hosts.md), and you can log in to it with a key, without typing a password.
- It runs Ubuntu 22.04 or newer, or Debian 12 or newer, on x86-64 or ARM64.
- You can become `root` there: you log in as `root`, or your user may use `sudo`. That is needed when you switch monitoring on, off, or to a newer version. It is not needed in between.

## Switch it on

In the dashboard, open the host and choose **Set up monitoring**. It opens the tab **Usage**, where you switch it on. Or:

```bash
ferrybox hosts monitor web1 on
```

ferrybox first looks at the server, and changes nothing. It shows what it will put there, and asks. If `sudo` wants your password, ferrybox asks for it, uses it once, and does not keep it.

## What is put there

| What | For |
| --- | --- |
| `/usr/local/bin/ferrybox-probe` | The program. Before it is used, the server compares it with a sum that is built into ferrybox |
| `/etc/systemd/system/ferrybox-probe.service` | Starts it, and holds it to its limits |
| `/var/lib/ferrybox-probe` | Its figures of the last 7 days, at most 11 MB, and the settings of each ferrybox, sealed: up to 1 MB more for each |
| `/etc/ferrybox-probe` | Its key. Settings from ferrybox are encrypted for this key |
| The user `ferrybox-probe` | The program runs as this user. Nobody can log in as it |
| `/var/lib/systemd/credential.secret` | systemd's own key for the server. systemd makes it if there is none yet, and encrypts the probe's key with it |

There is one more part that you can choose. It asks Docker once a minute if your containers pass their health checks. Docker answers only `root`, so this part runs as `root`, without network. It is off unless you want it:

```bash
ferrybox hosts monitor web1 on -health
```

`-health=false` takes that part away again.

## What it may do

The program reads figures that every user of the server can read. It has no rights over other programs or files, and it starts no other program. It can write only to its own folder.

The system holds it to these limits:

- 5% of one processor core, and only when nobody else needs it. Normally it uses far less than 1%.
- 32 MB of memory. If the server runs out of memory, it is ended first, before your programs.

`ferrybox hosts monitor web1 status` shows what it really uses.

## See the figures

```bash
ferrybox hosts usage web1                       # now, and the last day
ferrybox hosts usage web1 -range 30d            # 1h, 24h, 7d, 30d or 1y
ferrybox hosts usage web1 -container api        # one container
ferrybox hosts usage web1 -json                 # for a script
```

ferrybox asks the server every 10 minutes, and every 15 seconds while you have its page open. It asks at once when your computer wakes up or gets another network.

For each disk you see how much it fills up in a day, and in how many days it is full. ferrybox says so after 3 days, and it does not count a cleanup as growth.

What happened is listed too: restarts of the server, containers that ran out of memory, new containers and ones that went away, and times when the server did not answer.

## What is kept

| Where | How exact | How long |
| --- | --- | --- |
| On the server | One minute | 7 days |
| On your computer | 15 seconds | 1 day |
| | One minute | 30 days |
| | One hour | 1 year |

A server with 10 containers takes about 7 MB on your computer after a year. If your computer is off for up to 7 days, nothing is missing afterwards. After a longer time, there is a gap.

## When something is wrong

| It says | What to do |
| --- | --- |
| ssh wants a password | Your key is locked, or it is not on the server. Unlock it with `ssh-add`, or [put it there](../keys/install.md). ferrybox does not ask by itself |
| The server does not answer | ferrybox tries again by itself, less often after a while. The program on the server goes on measuring |
| The program there does not run | `ferrybox hosts monitor web1 on` starts it again |
| The program there is too old | `ferrybox hosts monitor web1 on` updates it. The figures stay |
| The server does not take your alert rules | Somebody put the program there anew. `ferrybox hosts monitor web1 on` sends your rules there again. The figures stay |
| The host leads to another server than before | If that is right, switch it on again |

If the clock of a server is wrong, ferrybox notices, and puts the times right.

## Several people, one server

Several people can monitor the same server, each with ferrybox on their own computer. The program is on the server only once.

- The figures are the same for everybody.
- Each ferrybox has its own alert rules, channels, quiet hours and snoozes. Nobody else sees or changes them in their ferrybox.
- The part that asks for health checks is shared: it is on for everybody, or for nobody.
- Everybody switches it on for themselves. That needs `root` once for each person.
- At most 8 ferryboxes can monitor one server.

If two people send to the same Slack channel, an alert arrives there twice.

The tab **Usage** says who else monitors a server.

> [!NOTE]
> Everybody should have version 0.6 of ferrybox or newer. Older ones share one set of rules, and overwrite each other's.

## Rename or remove a host

If you give a host another name in your ssh settings, its monitoring goes on under the new name. If you change its name and its address at the same time, ferrybox cannot know that.

Before you remove a host, switch its monitoring off. If the server is gone for good, end it only here:

```bash
ferrybox hosts monitor web1 off -forget
```

## Switch it off

```bash
ferrybox hosts monitor web1 off
```

ferrybox collects the last figures, stops the program, and removes it with its user, its key and its files. The figures on your computer stay. To delete them too, add `-delete-history`. They cannot be brought back.

If other people monitor the server too, this removes only your part: your rules and your channels. The program stays for the others. When the last one switches it off, the program is removed too. To take it off for everybody at once, for example because nobody uses the other ferrybox any more:

```bash
ferrybox hosts monitor web1 off -everyone
```

The others then get no alerts from this server and no new figures.

One file stays: `/var/lib/systemd/credential.secret`. Other services on the server may use it by then, and what they encrypted with it cannot be read without it. If the probe was the only one, you can delete it.

## What cannot be seen

- Which program uses the processor or the memory. ferrybox sees the whole server and each container.
- What happens inside your containers: no logs, no requests, no contents.
- The names of containers, if your user may not use Docker on the server. You see their numbers instead.
- What was before you switched it on.
- If the server is up while your computer is off. The program there cannot tell that its own server is gone. [Relay](../alerts.md) can.
