---
title: Hosts for apps
description: Use one of your hosts for apps, and what ferrybox changes on it.
---

ferrybox puts apps only on hosts you chose. [Hosts](dashboard:/apps/hosts) lists your SSH hosts and whether they take apps.

## Use this host for apps

1. Open a host under [Hosts](dashboard:/apps/hosts) and choose **Use this host for apps**.
2. ferrybox looks first and changes nothing: the sudo login, Docker, ports 80 and 443, disk and memory.
3. It shows what it will do: install Docker if it is missing, make `/opt/ferrybox`, start Caddy in a container on ports 80 and 443, and add a small helper.
4. Choose **Use it for apps**.

## Cannot be used

If a program that ferrybox did not start holds port 80 or 443 (often nginx or Apache), the host cannot be used. ferrybox never stops or changes what it did not start. Free the ports yourself, then check again.

## Does not answer

When a host does not answer, its apps go on running. ferrybox shows what it saw last, says how long ago that was, and asks again by itself. **Try again** asks at once.

## On the host

- `/opt/ferrybox/apps/<app>/<environment>/`: the versions, the variables (only root can read them) and each deployment's state.
- `/opt/ferrybox/caddy/`: Caddy's sites.
- One Docker network per environment. Containers carry labels that start with `com.phuzle.ferrybox.`.
