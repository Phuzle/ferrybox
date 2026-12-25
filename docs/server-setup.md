# Setting up a new server

`ferrybox setup-server <host>` turns a new server into a ready one: updates, a user of your own with your key, a firewall,
no login for root or with a password, and automatic security updates. Addons (Docker, Caddy, Tailscale, Node with pm2) can
go on top. The daemon does the work (`ferrybox serve`), so it goes on when the terminal closes.

It works on **Ubuntu 22.04 and 24.04** and **Debian 12 and 13**. On any other system ferrybox can look, but refuses to set up.

```bash
ferrybox hosts add vps -hostname 203.0.113.10 -user root     # as your provider gave it to you
ferrybox keys new deploy                                     # the key you will log in with

ferrybox setup-server -look vps                    # what is there; changes nothing
ferrybox setup-server -dry-run -key deploy vps     # the plan, and nothing else
ferrybox setup-server -key deploy vps              # look, show the plan, ask, do it
ferrybox setup-server -key deploy -addons docker,caddy -swap 2G -timezone Europe/Berlin vps
ferrybox setup-server -status vps                  # also -resume, -cancel

ferrybox plugins ls                                # every step and addon
ferrybox plugins show sshd                         # what one does, with its scripts
```

In the dashboard: open the host and choose **Set up**. The start asks for the dashboard password again, since it gives root's
work on a server to whoever sits at the browser. Wrong tries count together with those at sign-in: after five in a minute,
both wait.

| Flag | |
| --- | --- |
| `-user ana` | the name of your user (default `deploy`) |
| `-key deploy` | the ferrybox key it logs in with (default: the one the host uses now) |
| `-addons a,b` | addons to install |
| `-without firewall` | leave steps out |
| `-swap 2G`, `-hostname web-1`, `-timezone Europe/Berlin` | the optional steps |
| `-input step.name=value` | any other value that a step asks for; `plugins show` lists them |
| `-v` | show each step's log while it runs |
| `-yes` | do not ask; only for the plan that was shown |

## What happens

1. **The look.** One login that reads how the server is. Nothing on it changes: the check scripts lie in the server's memory
   (`/run`) for the seconds they take. It runs only when you ask for it.
2. **The plan.** Every step with the ports it opens, whose software it trusts, and what becomes of the host in your ssh
   configuration. Your yes is for exactly this plan and these scripts. If either changes, ferrybox asks again. Right before
   the first change it checks that the server is still as it was.
3. **The run.** The steps run one after another, each in a systemd unit of its own on the server. A lost connection, a closed
   laptop or a stopped ferrybox does not end a step halfway: ferrybox finds the server again and reads on where it was.
4. **Afterwards.** A host that ferrybox manages gets the new user and key, after a backup in `~/.ssh/ferrybox/backups`. A host in
   your **own** `~/.ssh/config` is never edited: ferrybox shows the lines, and `ssh <host>` as root no longer works until
   you put them there.

A step that is done already is left as it is, so you can run a setup again at any time.

## The firewall closes what is open now

The firewall step lets in SSH, what a rule of ufw's allows already, and the ports of the addons you pick. Everything else is
closed from outside, **also a website that runs now**. The look finds the services that others can reach, and the plan names
each port that would be closed. To keep one open, run `sudo ufw allow 80/tcp` on the server first (this does not turn ufw on),
and look again. If a new service appears between the look and the start, ferrybox stops before it changes anything.

Ports that Docker publishes stay open: Docker leads them past ufw.

## You cannot be locked out by it

A wrong firewall or SSH setting can close a server for good. So before the first of these changes, ferrybox proves that your
user can log in with your key and use sudo. Then, for each of the two steps:

- the server makes the change, and starts a timer of 90 seconds that puts everything back;
- ferrybox logs in **on a new connection, as the new user, with only the new key**;
- only when that works does it tell the server to keep the change.

If the login fails, the connection drops, ferrybox is stopped or the server restarts in that time, the server puts everything
back by itself, and the step says **put back**. If ferrybox cannot find out how it ended, it says **not known**, never done.

## When it stops

| It says | Meaning | What to do |
| --- | --- | --- |
| `failed` | A step ended with an error. What was done before stays, nothing after it ran | Read the end of its log, fix the cause, `-resume` |
| `put back` | A new login did not work after the change, or ferrybox lost the server meanwhile | Log in as before. Check the user, the key and your provider's firewall, then `-resume` |
| `interrupted` | ferrybox lost the server, or was stopped for more than an hour. The step may go on there | `-resume`: it looks at how far the server got. Nothing runs twice |
| `unknown` | It is not known how a guarded step ended | Wait two minutes, then `-resume` |
| `cancelled` | You ended it. The step it was in came to its end | `-resume` does the rest |

`-resume` does what you said yes to and nothing else. If ferrybox was updated since and its scripts are different, or the host
leads to another server, it refuses: make a new plan.

**sudo asks for a password.** ferrybox never takes or sends one. Log in as root for the setup, or let your user use sudo
without a password; the plan shows how.

**The login asks for a password** (a new server without a key). ssh's question is held for you: answer it with
`ferrybox prompts` or on the dashboard. (Whether to trust a server's host key can only be answered with `ferrybox prompts`.) After the user step, ferrybox logs in with your key.

## What it leaves on the server

- `/etc/ferrybox/setup.json`: which steps were done, in which version and when, and the name of your user. Nothing else about you.
- `/var/lib/ferrybox/setup/<run>/`: the scripts that ran, their values and logs, for root only. You can delete it when a setup has ended.

On your computer, ferrybox keeps the logs of a host's last 20 setups in its workspace, up to 5 MB each. No password, private
key or token goes to the server, into a log or into the database: the only key that is sent is the public half.

## Limits

- Tailscale shows a link to log in; ferrybox does not take an auth key.
- A server whose firewall is managed by firewalld or by nftables rules of its own keeps it: leave out the firewall step.
- ferrybox never restarts the server. It says when updates need that.
- The key of your user cannot be on a security key, since a login must work without a touch.
- Your provider's own firewall (security groups) is outside the server, and ferrybox does not see it.
- Tested in local containers with systemd on all four systems, not on a provider's virtual machines.
