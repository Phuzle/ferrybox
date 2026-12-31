---
title: Apps, put an app online
description: Put an app on your own host with a domain and HTTPS, without a terminal.
---

Apps puts an app online on one of your hosts: from a template, an image or a compose file. It gets a domain and HTTPS. What runs on the host is plain Docker and Caddy, so it keeps working without ferrybox.

Apps is new. Every page says **Beta**. An update can have a short gap of a few seconds.

## Words

Example: you put a wiki online on the host `app-1`, at `wiki.example.com`.

| Word | What it is | In the example |
| --- | --- | --- |
| **App** | What you put online. Its name never changes | `wiki` |
| **Service** | One part of the app, one container | `web` and `db` |
| **Environment** | One copy of the app on one host. The first is `production` | `production` on `app-1` |
| **Version** | What runs, with every image pinned. It never changes | Version 3 |
| **Deployment** | Putting a version on the host | Version 2 to 3, 40 seconds |

A service has a kind: **Web** gets visitors through a domain, **Worker** works in the background, **Job** runs once before the new version starts (such as migrations), and **Data** is a database that a deployment never touches.

## First app

1. Under [Hosts](dashboard:/apps/hosts), pick a host and choose **Use this host for apps**. See [Hosts for apps](hosts.md).
2. Open [Apps](dashboard:/apps) and choose **New app**.
3. Pick **Template**, **Image** or **Compose file**. A private image needs a login; that comes later.
4. ferrybox reads the services. Check their kind and port, and give the app a name.
5. Give each web service a domain. See [Domains](domains.md).
6. Look at the plan, then choose **Deploy**. Nothing changes on the host before that.

## The app's page

Open an app from [Apps](dashboard:/apps). Its tabs:

- **Overview**: the version, the domain, the services and their containers, and the last deployments. **Deploy again** fetches the newest image of the same tag.
- **Versions**: every version, newest first. The last 5 stay on the host.
- **Logs**: one service's log, live. ferrybox hides your secret values in it. It can't find them when the app writes them in another form, such as base64, or when a value is shorter than 4 characters.
- **Variables**: the settings the app reads. A secret is hidden; **Show** asks for the dashboard password. A change is a new revision and runs after the next deployment. **Undo** takes a change back.
- **Domains**: see [Domains](domains.md).
- **Backups**: see [Backups of an app](backups.md).
- **Settings**: environments, **Stop**, **Start**, **Restart** and **Delete app**. A web service's port is where Caddy sends visitors: change it when the app listens on another one. The image of a template app is the template's; picking another image there comes later. Until then, make a new app from **Image** or a compose file.

## Delete an app

**Delete app** under Settings removes its containers, network, Caddy site and folder on the host. Its data stays: a volume goes only if you tick it. Type the app's name to confirm.

If the host doesn't answer, ferrybox can't remove anything there. It offers **Forget** instead: the app leaves ferrybox, with its settings and secrets. Its containers and data stay on the host, and may still run. Forget an app only when its host is gone for good; ferrybox lists what stays there.

## The list

[Apps](dashboard:/apps) shows trouble first, then apps that are deploying, then the rest by name. A line under a name says what is wrong. Search finds an app by its name or a domain.
