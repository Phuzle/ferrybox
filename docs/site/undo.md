---
title: Undo
description: Every change ferrybox makes, how to take it back in the dashboard and in a terminal, and what cannot be taken back.
---

ferrybox changes things on this computer, on your servers and in your AWS files. This page says how to take each change back.

Before ferrybox changes one of your own config files, it makes a backup. After a change that can be taken back at once, the message on the screen has an **Undo** button. If you missed it, look in the [Timeline](dashboard:/timeline): some changes have **Undo** there too.

## Table

Words in capitals are for you to fill in. `ferrybox forwards ls` shows the ID of a tunnel, and `ferrybox aws history` the ID of a change.

### Keys and servers

| Change | In the dashboard | Command |
| --- | --- | --- |
| Put a key on a server | The key or the host, [**Remove from host**](keys/install.md#remove) | `ferrybox keys uninstall KEY HOST` |
| Made or imported a key | The key, **More**, **Remove** | `ferrybox keys rm KEY` |
| Hid a key | The key, **More**, **Show in lists** | `ferrybox keys unhide KEY` |
| Rotated a key on a server | The key, **Rotation**, **Undo**, while the old line is there | `ferrybox keys rotate -undo HOST KEY` |
| Set a server up | **Stop** ends it after a step. No undo for finished steps, see [below](#what-cannot-be-taken-back) | `ferrybox setup-server -cancel HOST` |
| Switched monitoring on | The host, **Usage**, **Switch off** | `ferrybox hosts monitor HOST off` |
| Sent files to a server | The host, **Take the files back**, shows the command, until you leave the page | `ssh HOST rm FILE` |

### Hosts and SSH config

| Change | In the dashboard | Command |
| --- | --- | --- |
| Added a host | The host, **More**, **Remove** | `ferrybox hosts rm HOST` |
| Changed a host | The host, **More**, **Edit** | `ferrybox hosts edit HOST` |
| Added the Include line | [Hosts](dashboard:/ssh/hosts), **Remove the line** | `ferrybox hosts unlink` |
| Took over a host from your own config | No button. Your old lines are still there as comments | `ferrybox hosts rm HOST`, then remove the `# moved to ferrybox:` marks |
| Put a host in a group | No button | `ferrybox hosts edit HOST -group ""` |
| Turned keep-alive on | [Settings, General](dashboard:/settings/general) | `ferrybox hosts keepalive off` |
| Saved a server's password | No button | `ferrybox hosts password rm HOST` |
| Set login commands | No button | `ferrybox hosts login HOST -clear` |
| Removed a host's known key | No button | Copy the backup back from `~/.ssh/ferrybox/backups` |
| Trusted a new server | The host, **Details**, shows the command | `ferrybox knownhosts rm HOST` |

### Tunnels

| Change | In the dashboard | Command |
| --- | --- | --- |
| Switched a tunnel on or off | The switch | `ferrybox forwards off ID`, `ferrybox forwards on ID` |
| Added a tunnel | The tunnel, **Remove** | `ferrybox forwards rm ID` |

### Backups

| Change | In the dashboard | Command |
| --- | --- | --- |
| Asked for a new backup | **Take it back**, before you approve | Say no to `ferrybox approve CODE` |
| Added a connection | The connection, **Remove**, shows the command | `ferrybox sync connections rm NAME` |
| Added an app that ferrybox fetches | The app, **Stop backing it up**, shows the command | `ferrybox sync apps rm APP` |
| Added a job | The job, **More**, **Remove**, shows the command | `ferrybox sync jobs rm APP/JOB` |
| Set a schedule | The job, **Schedule**, or **Pause** | `ferrybox sync schedule rm APP/JOB` |
| Started a run | The run, **Cancel** | `ferrybox sync runs cancel ID` |
| Disabled an app | The app, **More**, **Enable** | `ferrybox apps enable APP` |
| Restored a backup | Delete the new folder | `rm -r FOLDER` |
| Set how long snapshots are kept | The job, **Retention**. What is gone stays gone | `ferrybox snapshots keep APP/JOB -days 30 -last 7` |
| Turned test restores on | [Test restores](dashboard:/sync/tests), **Never** | `ferrybox sync tests schedule APP off` |

### Apps

| Change | In the dashboard | Command |
| --- | --- | --- |
| Made, changed or deleted a DNS record | The zone on [Domains](dashboard:/apps/domains), **Undo** | At the provider |
| Connected a DNS provider | [Domains](dashboard:/apps/domains), the bin of the provider. Delete the token at Cloudflare too | |

### AWS and Kubernetes

| Change | In the dashboard | Command |
| --- | --- | --- |
| Added, changed or deleted a session or a profile | [Config history](dashboard:/aws/history), **Revert…** | `ferrybox aws revert ID` |
| Moved keys to the Keychain | The profile, **Put back in the file** | `ferrybox aws keys restore PROFILE` |
| Set a default profile | [Profiles](dashboard:/aws/profiles), **Clear default** | `ferrybox aws default -clear` |
| Signed in | The session, **Sign out** | `aws sso logout` ends all sign-ins |
| Added a cluster to the kubeconfig | [Contexts](dashboard:/aws/contexts), the menu of the row, **Remove from kubeconfig…** | `kubectl config delete-context NAME` |
| Changed the current context | [Contexts](dashboard:/aws/contexts), **Use** on the one before | `ferrybox kube use CONTEXT` |

### ferrybox itself

| Change | In the dashboard | Command |
| --- | --- | --- |
| Started the background service | No button | `ferrybox setup --uninstall-service` |
| Turned HTTPS on | No button | `ferrybox setup --remove-https` |
| Added the short name `fbx` | No button | Delete the link: `rm "$(command -v fbx)"` |
| Changed a notification | [Notifications](dashboard:/settings/notifications), **Reset** | |
| Changed the password | [Settings, General](dashboard:/settings/general), **Change password** | `ferrybox password` |
| Upgraded ferrybox | No way back | |

To remove ferrybox completely, see [Install](install.md#remove).

## What cannot be taken back

> [!WARNING]
> Think twice before these. ferrybox asks you first, but it keeps no copy.

- **Removing a key.** Its private half is deleted. Export it before, if you may need it: `ferrybox keys export -o FILE KEY`.
- **Removing a snapshot, or an app with its backups.** Giving up old snapshots with **Retention** is the same.
- **A new token for an app.** The old one stops working at once.
- **Removing a tunnel** deletes its history and log. The tunnel itself you can add again.
- **The steps of a [server setup](ssh/server-setup.md#take-it-back).** Updates, packages and the new user stay on the server. You can undo each one there by hand. A firewall or SSH change that locks you out takes itself back within 90 seconds.
- **Deleting a retired receipt key** (`ferrybox apps keys rm`). Its signature is gone from every receipt.
- **A backup is not a way back for the app.** Loading old data into a live app is your step. ferrybox does not touch the app.

## Where the backups of your files are

| File | Backups in | Put back with |
| --- | --- | --- |
| `~/.ssh/config`, `known_hosts` | `~/.ssh/ferrybox/backups` | Copy it back |
| `~/.aws/config`, `~/.aws/credentials` | `~/.aws/ferrybox/backups` | `ferrybox aws revert ID` |
| `~/.kube/config` | `~/.kube/ferrybox/backups` | Copy it back |

For the AWS files, ferrybox keeps the newest 50 changes, for 90 days at most, and deletes older backups with them. The other backups stay until you delete them.
