---
title: Server setup
description: Turn a new server into a ready one, with a user, a firewall and safer SSH, and without locking yourself out.
---

A new server usually lets everybody try to log in as root. Server setup gives it a user of your own, a firewall, safer SSH and automatic security updates. You read the whole plan before anything runs.

## When you need it

- You just rented a server and got an address and a root login.
- You want Docker, Caddy, Tailscale or Node.js on a server.

It works on **Ubuntu 22.04, 24.04 and 26.04** and **Debian 12 and 13**. On another system ferrybox can look, but does not set up.

## What you see

Open the host on the [Hosts](dashboard:/ssh/hosts) page. The section **Server setup** says how the server is. The setup itself has four parts:

1. **Found**: ferrybox logs in and reads what is there. Nothing changes.
2. **Choose**: pick the steps and addons.
3. **Review**: read each step, the ports it opens, whom it trusts, and its scripts.
4. **Run**: the steps run one after another, with their logs.

## Set up a server

First [add the server as a host](hosts.md#add-a-host) and [make a key](../keys/overview.md#make-a-key). Then:

1. Open the host and choose **Look at this server**, then **Set it up**.
2. Pick your key and the steps, then choose **Review the plan**.
3. Read it, and start it. ferrybox asks for your dashboard password again, because this is root's work on a server.

```bash
ferrybox hosts add vps -hostname 203.0.113.10 -user root   # as your provider gave it to you
ferrybox keys new deploy                                   # the key you will log in with

ferrybox setup-server -look vps                   # what is there; changes nothing
ferrybox setup-server -dry-run -key deploy vps    # the plan, and nothing else
ferrybox setup-server -key deploy vps             # look, show the plan, ask, do it
```

You can close the page or the terminal. The daemon goes on, and `ferrybox setup-server -status vps` shows where it is.

A step that is done already is left as it is. So you can run a setup again later, for example to add Docker.

## The steps

| Step | What it does | When |
| --- | --- | --- |
| `updates` | Installs all updates of the system's packages | by default |
| `user` | Adds a user with your key and sudo, to log in with instead of root | by default |
| `firewall` | Turns on ufw: only SSH and the ports you allow can be reached from outside | by default |
| `sshd` | No login for root, and none with a password. Only keys get in | by default |
| `auto-updates` | Installs security updates every day by itself | by default |
| `swap`, `hostname`, `timezone` | A swap file, the name of the server, its time zone | if you ask |
| `docker` | Docker Engine with Compose and Buildx | addon |
| `caddy` | A web server that gets HTTPS certificates by itself. Opens ports 80 and 443 | addon |
| `tailscale` | A private network between your devices. Shows a link to log in | addon |
| `node-pm2` | Node.js and pm2, which keeps Node apps running | addon |
| `dokploy` | Dokploy: runs your apps and databases from a web page. Opens ports 80 and 443 | addon |
| `coolify` | Coolify: the same idea, with many ready-made services. Opens ports 80 and 443 | addon |

`ferrybox plugins ls` lists them, and `ferrybox plugins show sshd` prints what one does, with its scripts.

```bash
ferrybox setup-server -key deploy -addons docker,caddy -swap 2G -timezone Europe/Berlin vps
```

> [!WARNING]
> The user can use sudo without a password. Whoever has the key controls the server.

## Dokploy and Coolify

Both run your apps from an admin page of their own. Pick one: they do not work together, or with Caddy, because each needs ports 80 and 443. Docker is picked with them.

```bash
ferrybox setup-server -key deploy -addons dokploy vps
```

They need a server with 2 GB of memory, free disk (15 GB for Dokploy, 10 GB for Coolify), no other web server, and a Docker without containers, volumes or a swarm. If something does not fit, the plan says what, and nothing changes.

> [!WARNING]
> Whoever opens the admin page first becomes its admin, and an admin can do anything on the server. Make the first account as soon as the setup ends.

**Open the admin page.** It is closed from outside, and you reach it through a [tunnel](tunnels.md). The last screen of the setup has a button for it, and the terminal shows the command:

```bash
# Dokploy, then open http://localhost:3000
ferrybox forwards add vps -L 3000:localhost:3000

# Coolify, then open http://localhost:8000. The other two are for live updates and the terminal in the page
ferrybox forwards add vps -L 8000:localhost:8000
ferrybox forwards add vps -L 6001:localhost:6001
ferrybox forwards add vps -L 6002:localhost:6002
```

Coolify takes the first account only in the 10 minutes after it starts. If you are later, run `sudo docker restart coolify` on the server.

**Open it to everyone.** Pick **Open the admin page to the internet** in the setup (`-input dokploy.public=true`), or do it later on the server, best after you made the first account:

```bash
sudo systemctl disable --now ferrybox-closed-dokploy.service   # for Coolify: ferrybox-closed-coolify.service
```

`sudo systemctl enable --now` with the same name closes it again. After a restart of the server, the page is closed before Docker starts. If that ever fails, Docker starts all the same, and the page is open: `systemctl status` with the same name shows it. To remove what closes it for good, disable it first, then:

```bash
sudo rm /etc/systemd/system/ferrybox-closed-dokploy.service /usr/local/lib/ferrybox/closed-dokploy.sh
```

**Coolify logs in to your server.** It gets an SSH key of its own, named `coolify` in `authorized_keys`. Whoever controls Coolify controls the server. If the login for root is off, it uses your user, which Coolify calls experimental. ferrybox does not change the SSH settings for it. If ufw is on, it gets a rule so that Coolify's own containers reach its page. If SSH is not on port 22, set the port of the server `localhost` in Coolify.

**Keep a copy of Coolify's secrets.** They are in `/data/coolify/source/.env` on the server. Without this file its database can't be read.

**What ferrybox checks.** It installs one fixed version of each, with checksums. It does not check Dokploy's PostgreSQL 16 (`postgres:16`, the newest one on Docker Hub), Coolify's web server, and later versions of Coolify: it gets them from its own server and installs them as root by itself. `-input coolify.auto_update=false` turns that off.

**What changes in Docker.** Coolify needs a change in `/etc/docker/daemon.json`, and Docker restarts for it. What is in the file stays, and the old file is kept beside it.

A Dokploy or Coolify that is on the server already is left as it is.

## The firewall closes what is open now

The firewall lets in SSH, what a rule of ufw allows already, and the ports of the addons you pick. Everything else is closed from outside, **also a website that runs now**. The plan names each port that would be closed.

To keep one open, run this on the server first, and look again. It does not turn the firewall on.

```bash
sudo ufw allow 80/tcp
```

Ports that Docker publishes stay open: Docker leads them past ufw. Only the admin pages of Dokploy and Coolify are closed by ferrybox in another way.

## You cannot be locked out by it

A wrong firewall or SSH setting can close a server for good. So ferrybox first proves that your new user can log in with your key and use sudo. Then, for the firewall and for SSH:

1. The server makes the change, and starts a timer of 90 seconds that puts everything back.
2. ferrybox logs in **on a new connection, as the new user, with only the new key**.
3. Only when that works does it tell the server to keep the change.

If the login fails, the connection drops, ferrybox is stopped or the server restarts in that time, the server puts everything back by itself.

## Take it back

**Stop** ends a setup after the step it is in. What is done stays, and **Resume** does the rest.

```bash
ferrybox setup-server -cancel vps
ferrybox setup-server -resume vps
```

There is no button that takes a finished setup back: the steps are normal changes to your server. On the server you can undo them one by one, for example `sudo ufw disable` for the firewall. Undo the SSH step only when you know that you can still log in.

The change to the host on your computer has a backup in `~/.ssh/ferrybox/backups`.

## When it stops

| It says | Meaning | What to do |
| --- | --- | --- |
| `failed` | A step ended with an error. What was done before stays, and nothing after it ran | Read the end of its log, fix the cause, then resume |
| `put back` | A new login did not work after the change, or ferrybox lost the server meanwhile | Log in as before. Check the user, the key and your provider's firewall, then resume |
| `interrupted` | ferrybox lost the server, or was stopped for more than an hour. The step may go on there | Resume. It looks at how far the server got, and nothing runs twice |
| `unknown` | It is not known how a guarded step ended | Wait two minutes, then resume |
| `cancelled` | You ended it. The step it was in came to its end | Resume does the rest |

Resume does what you said yes to, and nothing else. If ferrybox was updated since and its scripts are different, or the host leads to another server, it refuses. Then make a new plan.

**sudo asks for a password.** ferrybox never takes or sends one. Log in as root for the setup, or let your user use sudo without a password. The plan shows how.

**The login asks for a password**, on a new server without a key. The question is held for you: answer it in the dashboard or with `ferrybox prompts`. A question about the server's own key can only be answered with `ferrybox prompts`.

**A host in your own SSH config.** ferrybox never edits `~/.ssh/config`. It shows the lines to change. `ssh HOST` as root no longer works until you put them there.

## Details

**The look** is one login that reads how the server is. The check scripts lie in the memory of the server (`/run`) for the seconds they take. It runs only when you ask for it.

**The plan** is what you say yes to, with exactly these scripts. If either changes, ferrybox asks again. Right before the first change it checks that the server is still as it was. If a new service appears between the look and the start, it stops before it changes anything.

**The run**: each step runs in a systemd unit of its own on the server. A lost connection, a closed laptop or a stopped ferrybox does not end a step halfway. ferrybox finds the server again and reads on where it was.

**Wrong passwords** at the start count together with those at sign-in: after five in a minute, both wait.

More options:

| Flag | What it does |
| --- | --- |
| `-user ana` | The name of your user (default `deploy`) |
| `-key deploy` | The ferrybox key it logs in with (default: the one the host uses now) |
| `-addons a,b` | Addons to install |
| `-without firewall` | Leaves steps out |
| `-swap 2G`, `-hostname web-1`, `-timezone Europe/Berlin` | The optional steps |
| `-input step.name=value` | Any other value that a step asks for. `ferrybox plugins show` lists them |
| `-v` | Shows the log of each step while it runs |
| `-yes` | Does not ask. Only for the plan that was shown |

What it leaves on the server:

- `/etc/ferrybox/setup.json`: which steps were done, in which version and when, and the name of your user. Nothing else about you.
- `/var/lib/ferrybox/setup/<run>/`: the scripts that ran, their values and logs, for root only. You can delete it when a setup has ended.

On your computer, ferrybox keeps the logs of the last 20 setups of a host, up to 5 MB each. No password, private key or token goes to the server, into a log or into the database. The only key that is sent is the public half.

Limits:

- Tailscale shows a link to log in. ferrybox does not take an auth key.
- A server whose firewall is managed by firewalld, or by nftables rules of its own, keeps it: leave out the firewall step.
- ferrybox never restarts the server. It says when updates need that.
- The key of your user cannot be on a security device, since a login must work without a touch.
- The firewall of your provider (security groups) is outside the server, and ferrybox does not see it.
- Tested in local containers with systemd on all four systems, not on the virtual machines of a provider.
