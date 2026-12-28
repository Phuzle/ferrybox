---
title: The command line
description: The commands of ferrybox by topic, how to get help for each one, and completion for your shell.
---

Everything in ferrybox has a command. `fbx` is a short name for `ferrybox`.

## Get help

Add `-h` to any command. It lists the options and does nothing else.

```bash
ferrybox -h
ferrybox keys -h
ferrybox keys install -h
```

Three things that hold for all commands:

- Options come with one dash: `-key laptop`. Two dashes work too.
- Commands that delete something ask first. `-y` says yes at once.
- Most lists have `-json`, for scripts.

Most commands need ferrybox to run in the background. `ferrybox status` says if it does.

## Keys

See [Keys](keys/overview.md).

| Command | What it does |
| --- | --- |
| `ferrybox keys ls` | Lists your keys |
| `ferrybox keys new NAME` | Makes a key |
| `ferrybox keys import FILE` | Imports a key file |
| `ferrybox keys pub KEY` | Prints the public half |
| `ferrybox keys export KEY` | Prints the private half. It asks first |
| `ferrybox keys install KEY HOST` | Puts a key on a server |
| `ferrybox keys uninstall KEY HOST` | Takes it off again |
| `ferrybox keys rotate KEY` | Replaces a key on every server |
| `ferrybox keys rm KEY` | Deletes a key |
| `ferrybox agent` | Prints the lines that let ssh and git use your keys |

## Hosts and tunnels

See [Hosts](ssh/hosts.md), [Tunnels](ssh/tunnels.md), [Server setup](ssh/server-setup.md) and [Monitoring](ssh/monitoring.md).

| Command | What it does |
| --- | --- |
| `ferrybox hosts ls` | Lists your servers and their health |
| `ferrybox hosts add NAME` | Adds one |
| `ferrybox hosts link` | Lets plain ssh see them |
| `ferrybox hosts check HOST` | Tests the login |
| `ferrybox ssh HOST` | Connects. `-open` uses a new window |
| `ferrybox drop HOST FILE` | Copies files there |
| `ferrybox forwards ls` | Lists tunnels |
| `ferrybox forwards add HOST -L 5432:localhost:5432` | Adds one |
| `ferrybox setup-server HOST` | Sets a new server up |
| `ferrybox hosts monitor HOST on` | Measures a server, also while this computer is off. `off` ends that |
| `ferrybox hosts monitor HOST status` | Says how that goes |
| `ferrybox hosts usage HOST` | What a server uses, now and before. `-range 7d` goes further back |
| `ferrybox prompts` | Lists questions of ssh that wait for you |
| `ferrybox knownhosts check HOST` | Compares the key of a server |

## Backups

See [Sync](sync/overview.md).

| Command | What it does |
| --- | --- |
| `ferrybox approve CODE` | Sets up a backup from the dashboard |
| `ferrybox apps ls` | Lists all your apps, and what their backups use |
| `ferrybox apps add APP` | Adds an app that sends its own backups, and shows its token |
| `ferrybox sync connections ls` | Lists the servers that backups come from |
| `ferrybox sync apps ls` | Lists only the apps that ferrybox fetches over ssh, with their jobs |
| `ferrybox sync run APP/JOB` | Runs a backup now |
| `ferrybox sync runs ls` | Lists runs |
| `ferrybox sync schedule ls` | Shows when jobs run, and which are late |
| `ferrybox snapshots ls APP/JOB` | Lists snapshots |
| `ferrybox restore APP/JOB -to FOLDER` | Restores one |
| `ferrybox sync test APP` | Tests that a backup can be restored |
| `ferrybox snapshots scrub` | Shows the last integrity check |

## AWS

See [AWS sign-in](aws/sign-in.md), [Databases](aws/databases.md) and [Clusters](aws/clusters.md).

| Command | What it does |
| --- | --- |
| `ferrybox aws login SESSION` | Signs in |
| `ferrybox aws status` | Says who each profile is, and when it ends |
| `ferrybox aws db ls PROFILE` | Lists databases |
| `ferrybox aws db tunnel PROFILE DATABASE` | Opens a tunnel to one |
| `ferrybox aws eks ls PROFILE` | Lists clusters |
| `ferrybox kube contexts` | Lists what kubectl knows |
| `ferrybox aws history` | Lists changes to your AWS files |
| `ferrybox aws revert ID` | Takes one back |

## Docker

See [Docker](docker.md).

| Command | What it does |
| --- | --- |
| `ferrybox docker status` | Says if Docker answers |
| `ferrybox docker diagnose` | Says what is wrong with it, and what to do |
| `ferrybox docker containers` | Lists containers, with what they use |
| `ferrybox docker history NAME` | Shows what a container used |
| `ferrybox docker usage` | Shows what ferrybox itself uses |
| `ferrybox docker logs NAME` | Prints a container's log. `-f` goes on |
| `ferrybox docker start NAME` | Starts containers |
| `ferrybox docker stop NAME` | Stops them |
| `ferrybox docker restart NAME` | Restarts them |
| `ferrybox docker rm NAME` | Removes stopped ones. Volumes stay |
| `ferrybox docker limits NAME` | Changes how much memory and CPU one may use |
| `ferrybox docker run IMAGE` | Makes and starts a new container |
| `ferrybox docker compose up FILE` | Starts a project from a compose file, or changes it |
| `ferrybox docker compose ls` | Lists the projects that were started from here |
| `ferrybox docker compose update NAME` | Uses newer images |
| `ferrybox docker compose down NAME` | Removes a project. Volumes stay |
| `ferrybox docker repair` | Brings the connection to Docker back, without a restart |
| `ferrybox docker colima` | Says if Colima runs, and with which settings |
| `ferrybox docker colima start` | Starts it, and the containers that ran before |
| `ferrybox docker colima stop` | Stops it, after a question. `restart` starts it again |
| `ferrybox docker colima set` | Changes its processors, memory and disk |
| `ferrybox docker cleanup` | Lists what Docker keeps and nothing uses |
| `ferrybox docker cleanup free` | Removes what you name of it, after a question |
| `ferrybox docker servers` | Lists the servers whose Docker ferrybox looks after |
| `ferrybox docker servers add HOST` | Adds one, over ssh |
| `ferrybox docker servers remove HOST` | Forgets it. Nothing changes on the server |

With `--on HOST`, each of these is about Docker on that server. See [Docker on servers](docker-servers.md).

## Alerts

See [Alerts](alerts.md).

| Command | What it does |
| --- | --- |
| `ferrybox alerts` | Lists what is wrong, and what was |
| `ferrybox alerts show ID` | Says what happened, who was told and what to do |
| `ferrybox alerts snooze ID 2h` | Keeps one quiet for a time, or `always` |
| `ferrybox alerts wake ID` | Tells of it again |
| `ferrybox alerts rules` | Lists when you are told. `set`, `on`, `off`, `add` and `rm` change it |
| `ferrybox alerts channels` | Lists where alerts go |
| `ferrybox alerts channels add KIND` | Adds Relay, Slack, Discord, ntfy, email or a webhook |
| `ferrybox alerts test CHANNEL` | Sends a test from here and from each server |
| `ferrybox alerts settings` | Shows or changes quiet hours |

## ferrybox itself

| Command | What it does |
| --- | --- |
| `ferrybox setup` | Starts the background service, or restarts it |
| `ferrybox status` | Says what it is doing |
| `ferrybox doctor` | Checks this computer |
| `ferrybox activity` | Lists what runs in the background |
| `ferrybox timeline` | Lists what happened |
| `ferrybox password` | Sets the dashboard password |
| `ferrybox upgrade` | Upgrades, with Homebrew |

## Completion

With completion, the Tab key finishes commands and the names of your hosts, keys and apps. Homebrew sets it up for you. To do it yourself:

```bash
source <(ferrybox completion bash)                                    # bash: put it in ~/.bashrc
ferrybox completion zsh > "${fpath[1]}/_ferrybox"                      # zsh: then start a new shell
ferrybox completion fish > ~/.config/fish/completions/ferrybox.fish    # fish
```

## Take it back

[Undo](undo.md) has the command that takes back each change.
