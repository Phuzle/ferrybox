---
title: Alerts
description: One list of what is wrong with your servers, hosts, Docker and backups, and where ferrybox tells you about it.
---

[Alerts](dashboard:/alerts/now) in the side panel lists what is wrong now, the worst first, and below it what is over. It has everything in one place: servers that ferrybox [monitors](ssh/monitoring.md), [hosts](ssh/hosts.md) that do not answer, [Docker](docker-alerts.md) and backups. Each alert says what happened, who was told and what you can do.

You are told once when something starts, and once when it is over. If two parts of ferrybox notice the same thing, you still hear of it once.

## Who sends an alert

| What | Who notices it | While this computer sleeps |
| --- | --- | --- |
| Disk, memory, CPU, containers, a restart | The probe on the server | The server sends it itself |
| A server that is silent | Relay, or this computer | Only Relay can tell |
| A host that does not answer, Docker, backups | This computer | You are told once it is awake |

A server that is not monitored has no probe, so nothing on it can tell you.

> [!NOTE]
> A server that is dead cannot say so. Something else has to notice, and a computer that sleeps does not. With Relay, each server checks in once a minute, and Relay tells you when it stops. Without Relay, turn on **Servers check each other**. If you have only one server and no Relay, nobody notices until this computer is awake.

## Where alerts go

Your desktop is a channel from the start. Add others in [Channels](dashboard:/alerts/channels). All rules use Relay, and the first channel that you add. For a further one, choose in **Rules** which of them use it.

| Channel | Who can read your alerts | What you need |
| --- | --- | --- |
| Relay | Only your phones | The Relay app, and a click in the browser |
| Slack, Discord | That company, and who is in the room | The address of a webhook |
| ntfy | Who runs that server, and who knows the topic's name | The address of a topic |
| Email | The mail servers on the way | An account at a mail server |
| Webhook | Who gets it | An address of your own |

Relay cannot read your alerts: ferrybox encrypts each one for your phones before it leaves the server. Relay sees when one is sent, how large it is and which topic it is for. All other channels can read the text. It has the names of your servers and containers.

ferrybox keeps the addresses and passwords of channels where it keeps your keys. They are never shown again.

**Test** sends a message from this computer and from each monitored server, and says for each if that worked.

### Connect Relay

Choose Relay, and your browser opens a page at Relay. Check that the code is the same, and approve. ferrybox makes a topic with the name ferrybox. In the Relay app, add your phone to it.

The first time, the page asks for all topics, because Relay lets only such a key make a new one. If you do not want that, make a topic at Relay first, and choose only that one on the page. This key stays on your computer. Your servers get keys for the one topic.

Relay asks how long the key is to last. Choose no end. When a key ends, no alert arrives, and Relay stops watching your servers without a word. If your key has an end, ferrybox shows it, and reminds you 14 days before. Connect again then, and each server gets a new key.

### A Relay server of your own

ferrybox connects to `https://relay.phuzle.com`. If you run a Relay server yourself, give ferrybox its address before you connect, in the variable `FERRYBOX_RELAY_URL`. The background service has to have it, not only your terminal.

On a Mac:

```sh
launchctl setenv FERRYBOX_RELAY_URL https://relay.example.com
launchctl kickstart -k gui/$(id -u)/dev.phuzle.ferrybox
```

On Linux, run `systemctl --user edit ferrybox`, add these lines, and save:

```ini
[Service]
Environment=FERRYBOX_RELAY_URL=https://relay.example.com
```

Then run `systemctl --user restart ferrybox`.

Now connect Relay as above. The page that opens must be one of your own server. If Relay was connected before, remove that channel first.

- **The address** starts with `https://` and has nothing after the name, except a port if you need one. Your servers send to it themselves, so they must reach it too, and must trust its certificate. `localhost` does not work for them.
- **How long it stays:** ferrybox reads the variable only while you connect. After that it keeps the address with the channel, and each monitored server gets it together with its key. A restart or an upgrade does not change that.
- **When you connect again**, the variable must be there again. On a Mac it is gone once you log out or restart the computer, so set it again first. On Linux it stays, also after an upgrade.

### What a server gets

A server that sends its own alerts needs to know where to. ferrybox puts that on it encrypted, and only for channels that a rule for that server uses.

- **Relay:** each server has its own key. It can send to that one topic, and nothing else. It cannot read, make keys or silence another server. If a server is broken into, ferrybox can take back its key alone.
- **Slack and Discord:** a webhook can only post in its one room. It cannot read.
- **ntfy:** the address of the topic. Who has it can also read the topic, unless you use a token that may only write.
- **Email:** the password of the mail account. Use one that is only for this, and that can only send.
- **Webhook:** the address and the secret to sign with.

Whoever is root on a server can read what is on it. That is why Relay is the best choice for servers: what one server has is of no use for anything else. If you switch monitoring off for a server, or remove the channel, ferrybox takes its Relay key back. A webhook's address you have to change where you made it.

### Webhooks

ferrybox sends a `POST` with JSON. The header `Ferrybox-Signature` proves that it came from ferrybox:

```text
Ferrybox-Signature: t=1767225600,v1=54ef2ce91e2e4fd53b0b40b072dae96bc3111edeac3c4a3fd5735b97a94353c0
```

`t` is the time in seconds. `v1` is an HMAC-SHA256 over the time, a dot and the body, with your secret as the key. This is how to check the one above, for the secret `0123456789abcdef` and the body `{"id":"1"}`:

```sh
printf '1767225600.{"id":"1"}' | openssl dgst -sha256 -hmac 0123456789abcdef
```

Refuse calls that are older than a few minutes. The same alert has the same `id` when it is sent again.

## Rules

[Rules](dashboard:/alerts/rules) say when you are told, and where. These are there from the start:

| When | How long | Also in quiet hours |
| --- | --- | --- |
| A disk is 85% full | 10 minutes | Yes |
| A disk will be full within 14 days | | No |
| Memory is 92% used | 10 minutes | No |
| The CPU is 90% busy | 30 minutes | No |
| Something was ended for lack of memory | At once | No |
| The server restarted | At once | No |
| A container ended 3 times in 10 minutes | | Yes |
| A container fails its health check | | No |
| A host does not answer | 5 minutes | Yes |
| A backup fails or is late | | No |
| Docker has an alert | | Its own setting |

Change the figures, choose the hosts and channels, or switch a rule off. Add a second rule of the same kind for a server that is different. A server gets changed rules at its next visit, and the page says which ones do not have them yet.

Whether the last three are shown on your desktop is the same switch as in [Settings](dashboard:/settings/notifications).

## Quiet hours

In quiet hours only urgent alerts are told. The others wait. What still goes on in the morning is told then, and what was over by then only stands in the list. This holds for all channels, for servers too. The hours are those of this computer, also when the clock changes for summer.

Changing them here changes them for Docker as well, and the other way round.

**Snooze** keeps one alert quiet for a time. If it still goes on then, you are told again. **Always** means that you are never told of this again: this kind, for this server and this container or disk.

## When a channel takes nothing

ferrybox tries again for half an hour, and for a day while the alert goes on. It says so in **Channels**, and tells you in your other channels. A server does the same for its own.

## In a terminal

```sh
ferrybox alerts
ferrybox alerts show probe:web1:12
ferrybox alerts snooze probe:web1:12 2h
ferrybox alerts rules
ferrybox alerts rules set disk -value 90 -hosts web1,web2
ferrybox alerts channels add relay
ferrybox alerts channels add slack
ferrybox alerts test slack-ab12cd34
ferrybox alerts settings -quiet 22:00-07:30 -peers yes
```

An address or a password is asked for, or read from standard input. It is never an argument, as those end up in your shell's history. Add `-json` for scripts.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| No alert on your phone | No phone has the topic | Add it in the Relay app, then use **Test** |
| Relay says there are too many keys | Your plan there has a limit, and each server needs one | Remove keys you do not use, or change the plan |
| A server has not taken the new rules | ferrybox cannot reach it now | It gets them once it answers |
| Not known now | The server, or Docker, does not answer | Nobody can say if it goes on. Look at the server |
| An alert from long ago is gone | ferrybox keeps them for a year, and at most 5000 | Nothing |
