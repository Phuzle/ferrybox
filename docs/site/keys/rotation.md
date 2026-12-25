---
title: Rotate a key
description: Replace a key by a new one on every server that uses it, without locking yourself out.
---

Rotating a key means that a new key takes the place of an old one, on every server that uses it. ferrybox tests the new key on each server before it takes the old one away.

## When you need it

- A key is old, or was on a computer you no longer have.
- You want to go from an RSA key to an Ed25519 key.
- Somebody may have copied the key. Then see [If the key has leaked](#if-the-key-has-leaked) first.

## Rotate

1. Open the key on the [Keys](dashboard:/keys) page and choose **Rotate** in the **More** menu.
2. Let ferrybox make a new key, or pick one you have. You can also let it look for the old key on your other hosts.
3. Choose **Look at the hosts**. You see each server, and what would happen there. Nothing has changed yet.
4. Choose **Rotate on N hosts**.

```bash
ferrybox keys rotate -dry-run laptop   # the servers, and what would happen on each
ferrybox keys rotate laptop            # shows it, asks, makes laptop-2 and rotates
ferrybox keys rotate -to work laptop   # to a key that ferrybox already has
ferrybox keys rotate -scan laptop      # also look on every other host in your SSH config
```

The daemon does the work. You can close the page or the terminal.

## What you see

The page of the key shows a **Rotation** section with each server and where it is: adding the new key, testing it, removing the old key, done.

If ferrybox stops in the middle, nothing goes on by itself. Choose **Resume**: it looks at each server and goes on from what it finds. A server that is offline waits for that too.

| Button | What it does | Command |
| --- | --- | --- |
| **Resume** | Goes on with every server that is not finished | `ferrybox keys rotate -resume KEY` |
| **Cancel** | Ends the rotation. Finished servers keep the new key | `ferrybox keys rotate -cancel KEY` |
| **Skip** | No longer waits for this server | `ferrybox keys rotate -skip HOST KEY` |
| **Undo** | Puts this server back on the old key | `ferrybox keys rotate -undo HOST KEY` |

`ferrybox keys rotate -status KEY` prints where it is.

## When it leaves a server to you

| State | Why | What to do |
| --- | --- | --- |
| **Needs your edit** (`needs-edit`) | Your own `~/.ssh/config` names the old key, and ferrybox does not edit that | Change the lines it shows, then **Resume**. Until then the old key stays on the server |
| **Do it by hand** (`by-hand`) | The old line has a `command=`, or `authorized_keys` is a link to another file | Change the key there yourself, then **Skip** |
| **Change it there** (`elsewhere`) | GitHub, GitLab and the like | Change the key in its settings, then **Skip** |
| **Can't be reached**, **Failed** or **Stopped** (`offline`, `failed`, `stopped`) | See the message | **Resume** |

## Take it back

**Undo** works for a server while its old line is still there. When the old line is gone, install the old key again: `ferrybox keys install OLD-KEY HOST`.

ferrybox never deletes the old key by itself. When everything works, remove it: `ferrybox keys rm OLD-KEY`. Neither key can be removed while the rotation is unfinished.

## If the key has leaked

Do not wait for a rotation. Take the key off each server at once:

```bash
ferrybox keys uninstall laptop vps
```

Hosts whose settings still name the old key stop working until you give them another one.

## What ferrybox cannot know

- Other computers and people that use the old key, and programs with their own path to it, such as Git signing or scripts.
- A tool that writes `authorized_keys` later, such as Ansible or cloud-init. It may bring the old key back.
- If the old key still gets in after its line is gone, because the server reads keys from another file too, ferrybox warns you.

## Details

What happens on each server:

1. The line of the new key is added next to the old one, with the same options (`from=`, `restrict` and so on).
2. A login with **only the new key** must work.
3. The hosts that ferrybox manages are pointed at the new key, and `ssh HOST` must work.
4. The old line is taken out, from inside a login that only the new key could open. A second login like that must work too. If it does not, or the connection drops, or nothing is heard for 60 seconds, **the server puts the old line back by itself**.

Only the line of this one key moves. Other lines, the mode of the file and its owner stay as they are, also when somebody else edits the file at the same time. ferrybox logs in to at most four servers at once, and to one account once at a time.

If the connection ends before the server said how the removal ended, the old line may be gone for now and still come back. Resume and Undo then wait until the 60 seconds of the server are surely over (75 at most), unless the old line is there already.

Limits:

- The new key cannot be on a security device (`-sk`). A new key with a passphrase needs that passphrase saved in ferrybox.
- A server that wants a second factor cannot pass step 2, so it keeps the old key.
- Tested against OpenSSH on Alpine (busybox) and Debian 13 (dash). **Not tested:** SELinux (ferrybox runs `restorecon` where it exists), Tailscale SSH (it does not use keys, so step 2 should fail and the old key stays), hosts behind a `ProxyCommand` such as SSM, and a security key as the old key.
