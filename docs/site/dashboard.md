---
title: The dashboard
description: What is where in the dashboard, how to find things fast, and how to open it with HTTPS.
---

The dashboard is a web page that runs on your own computer. Open [http://127.0.0.1:7319](http://127.0.0.1:7319) and sign in with your dashboard password. Other computers cannot open it.

You need a password once. This command sets it, and later it changes it:

```bash
ferrybox password
```

You stay signed in for 7 days after your last visit, and 30 days at most.

## Home

[Home](dashboard:/) says how everything is: hosts, tunnels, backups. **Needs you** lists what waits for you, such as a host that is down or an AWS sign-in that has ended, with a button that helps.

## The side panel

| Part | Pages |
| --- | --- |
| Alerts | [Now](dashboard:/alerts/now), [Earlier](dashboard:/alerts/earlier), [Rules](dashboard:/alerts/rules), [Channels](dashboard:/alerts/channels) |
| Keys | [Keys](dashboard:/keys) |
| SSH | [Hosts](dashboard:/ssh/hosts), [Tunnels](dashboard:/tunnels), and your hosts by name |
| Apps | [Apps](dashboard:/apps), [Domains](dashboard:/apps/domains), [Hosts](dashboard:/apps/hosts) |
| Sync | [Backups](dashboard:/sync/apps), [Snapshots](dashboard:/sync/snapshots), [Connections](dashboard:/sync/connections), [Runs](dashboard:/sync/runs), [Restores and checks](dashboard:/sync/tasks), [Integrity](dashboard:/sync/integrity), [Test restores](dashboard:/sync/tests), [Storage](dashboard:/sync/storage) |
| Docker | [Overview](dashboard:/docker/overview), [Containers](dashboard:/docker/containers), [Automation](dashboard:/docker/rules), [Cleanup](dashboard:/docker/cleanup), [Colima](dashboard:/docker/colima) |
| AWS | [SSO](dashboard:/aws/sso), [Profiles](dashboard:/aws/profiles), [Databases](dashboard:/aws/databases), [Clusters](dashboard:/aws/clusters) |

Each part is an icon at the left edge, with Home above them, and [Timeline](dashboard:/timeline) and [Settings](dashboard:/settings) below. Point at an icon to see its name. A part with more than one page lists them in a panel beside the icons, and its icon takes you back to the page you were on last.

Click the icon of the part you are in to close the panel, and again to open it. While it is closed, pointing at an icon shows the pages of that part. On a phone the button at the top left opens the parts, and a tap on one shows its pages.

What the words of Sync mean is in [Sync](sync/overview.md#words).

## Guides

**Guide** at the top opens the guide of the page you are on, beside it. Links to other guides stay in that panel. **Open in the browser** shows the public page, and Esc closes the panel.

## Keyboard shortcuts

Press `?` for all of them. The list is also in the menu at the bottom of the side panel, and in [Settings, Shortcuts](dashboard:/settings/shortcuts).

| Keys | What they do |
| --- | --- |
| `⌘K` (`Ctrl K` on Linux) | Find a page, a host, a key or an app, or start an action |
| `/` | Search the list on this page. A page without a search opens the same box as `⌘K` |
| `G`, then a letter | Go to a page: `O` Home, `H` Hosts, `T` Tunnels, `K` Keys, `C` Containers, `B` Backups, `D` Databases, `A` Activity, `S` Settings |
| `R` | Read this page again |
| `⌘B` (`Ctrl B` on Linux) | Show or hide the side panel |
| `D` | Change between light and dark |

Shortcuts of one plain key do nothing while you type, in a terminal, or while a dialog or menu is open. If they get in your way, switch **Single-key shortcuts** off in Settings, Shortcuts.

## Timeline

[Timeline](dashboard:/timeline) is a list of what happened: backups, tunnels, hosts that went down, sign-ins, keys and your changes. You can show only one kind, or only problems. It goes back 90 days. Some changes have an **Undo** there.

```bash
ferrybox timeline
ferrybox timeline -problems -kind backup,host
```

## Activity

[Activity](dashboard:/activity) is what ferrybox does in the background right now, and what ended in the last 10 minutes: sign-ins, tunnels, checks, upgrades, restores. You can stop it or try it again there. The button for it is at the top.

```bash
ferrybox activity
ferrybox activity stop ID
```

Activity is **now**, Timeline is **before**.

## Notifications

The bell collects what you should know. In [Settings, Notifications](dashboard:/settings/notifications) you choose for each event: **Off**, **In-app** (only in the bell) or **Alert** (also on your desktop). **Reset** puts one back to normal. To be told on your phone, in Slack or by email, see [Alerts](alerts.md).

On a Mac, a click on a notification uses the dashboard tab that you have open. It opens a new tab only if there is none, or if you are busy in it: a dialog is open, or you typed something there. The first time, macOS asks if ferrybox may control your browser. ferrybox uses this only to find its own tab and bring it to the front. If you say no, each click opens a new tab; you can change it in System Settings, **Privacy & Security**, **Automation**. This works in Chrome, Edge, Brave, Vivaldi, Chromium and Safari, when it is your default browser.

## Questions from ssh

Sometimes ssh asks for a password while ferrybox works. ferrybox holds the question, tells you, and lists it on Home under **Needs you**. You answer or skip it on the [Keys](dashboard:/keys) page. A password that you type there is sent once and not saved.

Two kinds of questions are only answered in a terminal, with `ferrybox prompts`: whether to trust the key of a new server, and a question that is older than 2 minutes.

## Settings

- [General](dashboard:/settings/general): light or dark, if tips are shown, the terminal app that opens, keep-alive, how long a question from ssh waits, and your password. Here you can also sign out other browsers.
- [Notifications](dashboard:/settings/notifications): see above.
- [Updates](dashboard:/settings/updates): which version this is, and **Check now** for a newer one.
- [Shortcuts](dashboard:/settings/shortcuts): see above.

The version, the folders and the logs for a problem report are in [Settings, About](dashboard:/settings/about).

A few settings are only in the file `~/ferrybox/config.json`, because they decide who can reach ferrybox. Restart with `ferrybox setup` after you change them.

| Setting | What it is | Normal |
| --- | --- | --- |
| `http_addr` | Where the dashboard listens. Only this computer is allowed | `127.0.0.1:7319` |
| `push_addr` | Where [apps send backups](sync/client.md) | `127.0.0.1:7320` |
| `allowed_hosts` | More names the dashboard answers to, under `.localhost` | none |
| `dashboard_url` | The HTTPS address, see below | none |

## HTTPS

You do not need HTTPS: the dashboard never leaves your computer. But a name such as `https://ferrybox.localhost` is easier to remember.

With [alm](https://github.com/shivamdevs/alm) installed, ferrybox can set it up:

```bash
ferrybox setup --https          # asks, links the name, and restarts ferrybox
ferrybox setup --remove-https   # takes it back
```

`http://127.0.0.1:7319` goes on working. Each address has its own sign-in. ferrybox never replaces a link that is there already.

The first time, alm makes its own certificates, and macOS asks for your password to trust them.

Without alm, any local HTTPS proxy works if it keeps the `Host` header and sets `X-Forwarded-Proto: https`. Put `"dashboard_url": "https://ferrybox.localhost"` in `~/ferrybox/config.json` and run `ferrybox setup`. The name must end in `.localhost`.

> [!NOTE]
> Take HTTPS back before you change `http_addr` or remove ferrybox, so that no link is left behind.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| The page does not open | ferrybox does not run | `ferrybox status`, then `ferrybox setup` |
| You forgot the password | It is not stored anywhere | `ferrybox password` sets a new one, and signs every browser out |
| Too many wrong passwords | After five in a minute, it waits | Wait a minute |
