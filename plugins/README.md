# Server setup plugins

One folder per plugin. They are embedded in the ferrybox binary (`embed.go`) and run on a server only after the user
saw them and said yes. Supported: Ubuntu 22.04 and 24.04, Debian 12 and 13.

| File | What it is |
| --- | --- |
| `plugin.json` | what the plugin is, asks for, needs and opens; checked strictly (`embed.go`). `optional`: only when asked for. `guarded`: see below |
| `check.sh` | is it done already? Exit 0: done. 1: not done. Anything else: an error. Changes nothing |
| `install.sh` | does it. Exit 0: done. Running it again changes nothing |
| `lib/*.sh` | shared by the scripts; `Plugin.Files()` lists the ones a plugin uses as its own files |

## Running a script

1. Write every file of `Plugin.Files()` into one folder, root only, keeping the names (`install.sh`, `lib/common.sh`...).
   The scripts find `lib/` next to themselves.
2. Run `sh <folder>/check.sh` or `sh <folder>/install.sh` as root, with the values below in the environment.
   No terminal and no stdin are needed. Run `install.sh` in a systemd unit of its own, so a lost connection does not
   end it halfway.
3. Progress and reasons are plain lines on stdout and stderr. A line `FERRYBOX_FACT key=value` on stdout is a fact.
   The keys: `login_url` (tailscale: open it to sign in), `reboot_needed` (`yes`; updates), and from dokploy and
   coolify `admin_page` (`tunnel` or `public`: who reaches it) and `admin_ports` (`8000,6001,6002`: the page's first).

| Variable | Value | Who needs it |
| --- | --- | --- |
| `FB_<ID>` | an input of `plugin.json`, its id in capitals; empty or not set: not given. `bool` is `true` or `false` | the plugin |
| `FB_GUARD` | the guard's id, `^[a-z0-9][a-z0-9-]{0,62}$`; for example `<run>-sshd` | `install.sh` of `firewall`, `sshd` |
| `FB_GUARD_SECONDS` | how long the guard waits, 3 to 600; default 90 | the same, optional |
| `FB_SSH_CONNECTION` | `$SSH_CONNECTION` as the server's shell shows it (read it before `sudo`, which drops it) | `firewall`, `sshd`: check and install |
| `FB_LOGIN_USER` | the user that ferrybox proves the login of: the new one, or an existing sudo user; never root | `sshd`: check and install |

An input that was not answered is not set, or empty. No input may use the id `guard`, `guard_seconds`, `ssh_connection` or `login_user`. The scripts check every value again.
`FB_LOGIN_USER` may be given to every plugin; `node-pm2` starts pm2 for that user.

## The guard (`firewall` and `sshd`)

A wrong firewall or sshd setting can lock everyone out. So `install.sh` of these two makes its change under
`lib/guard.sh`, and the server undoes it by itself unless ferrybox proves a new login and says `keep`.

    ferrybox                                  server
    run install.sh (FB_GUARD=r1-sshd)  ->     saves the files, starts the timer (90 s), makes the change
                                       <-     exit 0
    guard.sh state r1-sshd             ->     ferrybox:waiting id=r1-sshd kind=sshd left=86
    a NEW login as the user, sudo -n true
    guard.sh keep r1-sshd              ->     ferrybox:kept id=r1-sshd kind=sshd
    (the login failed:
    guard.sh put-back r1-sshd          ->     ferrybox:put_back id=r1-sshd kind=sshd why=asked)

Commands, as root, from the folder of either plugin (all copies share the state in `/var/lib/ferrybox/guard`):

| Command | Does | Exit |
| --- | --- | --- |
| `sh lib/guard.sh state ID` | says how it stands; changes nothing | 0 |
| `sh lib/guard.sh keep ID` | keeps the change, for good. May be said again when the answer was lost | 0 only with `kept` |
| `sh lib/guard.sh put-back ID` | undoes the change now, and answers when that is done. May be said again | 0 only with `put_back` |

Each answers with one line on stdout, `ferrybox:<state> id=.. kind=.. [left=..] [why=..]`:

| State | Means | What ferrybox does |
| --- | --- | --- |
| `none` | the server knows no such guard: nothing was changed under it | after exit 0 of `install.sh`: done, it was so already |
| `changing` | the change is being made; the timer runs | wait, ask again |
| `waiting left=N` | the change is made and will be undone in N seconds | prove the login, then `keep` |
| `kept` | the change stays | done |
| `putting_back` | it is being undone | wait, ask again |
| `put_back why=W` | everything is as before. W: `asked`, `time` (no word came), `reboot`, `failed` (`install.sh` could not finish) | not done |
| `stuck` | undoing did not work so far; the server goes on trying | tell the user; ask again |

Rules:

- **Any end of `install.sh` is followed by `state`**, whatever its exit status and also when it was lost. `kept` and
  `put_back` are final. No answer is "unknown", never success: connect again and ask until the state is final.
- **`waiting` is not success.** `check.sh` of the plugin says "not done" (1) until the change is kept.
- **`keep` and the timer can't both win**: one lock covers both. If the timer was first, `keep` answers
  `put_back` and exits 1. If `keep` was first, a later `put-back` answers `kept` and exits 1.
- **The timer is systemd's own** (`systemd-run --on-active`), started before anything changes. No process of ours or of
  the ssh session has to live for it. It counts from just before the change.
- **A reboot is "no word"**: before the change, the unit `ferrybox-guard-boot.service` is written and enabled. At the
  next start it puts everything back before ufw and sshd start, and removes itself. `keep` and `put-back` remove it too.
- **One guard at a time per server.** While one is pending, a second `install.sh` changes nothing, says so and exits 1;
  its `state` is `none`, and the first one goes on undisturbed.
- An id can be used again after `put_back` or `kept`; a new id per try is clearer.
- Undoing restores the files the change touches exactly (contents, mode, owner), and for the firewall whether ufw was
  on. A change that someone else makes to these same files in the 90 seconds is undone with it.
- A package that had to be installed for the change (ufw) stays installed, switched off.

## Dokploy and Coolify

Each brings a web server and an admin page whose first visitor becomes the admin. `lib/paas.sh` has what they share:

- `fit` stops before any change when the server is too small, a port is taken, or Docker is in use or in a swarm.
  `internal/serversetup/paas.go` has the same limits for the plan: change both together.
- `fetch` and `image` take only a file with the known SHA-256 and an image with the known digest. For a new version,
  change the version and all of these in `install.sh`, and read what changed upstream.
- `close_ports` keeps the admin page closed from outside: Docker publishes ports past ufw, so the unit
  `ferrybox-closed-<id>.service` drops them in the `raw` table. It refuses a port of sshd's.
- `/var/lib/ferrybox/<id>.begun` is there while an installation is not finished, so that a second try may go on.

## Tests

`go test ./plugins` runs the plugins on local containers with systemd and sshd (Ubuntu 22.04 and 24.04, Debian 12 and 13),
with real ssh logins, and undoes the guarded changes in every way above. It skips them when Docker does not answer. The four
images are made on the first run (a minute or two) and kept; after that it takes one to two minutes and needs no internet.
What hardly differs between the systems runs on two of them.

| Variable | Does |
| --- | --- |
| `FERRYBOX_NO_DOCKER=1` | only the tests of the files themselves |
| `FERRYBOX_SETUP_ALL_TESTS=1` | everything on all four systems |
| `FERRYBOX_SETUP_ONLINE_TESTS=1` | also installs updates, packages and addons from the internet: `go test -count=1 -timeout 40m -run Online ./plugins` |
| `FERRYBOX_SETUP_PAAS_TESTS=1` | installs Dokploy and Coolify for real, in a container with 3 GB of memory. One at a time: `go test -count=1 -timeout 40m -v -run RealDokploy ./plugins`, then `RealCoolify` |
