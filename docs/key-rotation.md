# Rotating a key

`ferrybox keys rotate <key>` replaces a key by a new one on every server that uses it. The daemon does the work
(`ferrybox serve`), so it goes on when the terminal closes.

```bash
ferrybox keys rotate -dry-run laptop       # the servers, and what would happen on each
ferrybox keys rotate laptop                # preview, ask, make laptop-2, rotate
ferrybox keys rotate -to work laptop       # to a key ferrybox already has
ferrybox keys rotate -scan laptop          # also look for the key on every other host in your ssh config
ferrybox keys rotate -status laptop        # also -resume, -cancel, -skip <host>, -undo <host>
```

In the dashboard: open the key and choose **Rotate**. The dialog shows the same preview before anything changes, and the
key's page then shows each server's progress, with Resume, Cancel, Skip and Undo.

## What happens on a server

1. The new key's line is added next to the old one, with the same options (`from=`, `restrict`...).
2. A login with **only the new key** must work.
3. ferrybox's own hosts are pointed at the new key, and `ssh <host>` must work.
4. The old line is taken out, from inside a login that only the new key could open. A second such login must work
   too. If it does not, or the connection drops, or nothing is heard for 60 seconds, **the server puts the old line back
   by itself**.

Only the one key's line ever moves: other lines, the file's mode and its owner stay as they are, also when someone else
edits the file meanwhile. ferrybox logs in to at most four servers at once, and to one account once at a time.

If ferrybox stops in the middle, nothing goes on by itself: `-resume` looks at each server and carries on from what it
finds. A server that is offline waits for that too.

If the connection ends before the server said how the removal ended, the old line may be gone for now and still come back.
`-resume` and `-undo` then wait until the server's 60 seconds are surely over (75 at most) before they go on, unless the
old line is there already.

## When ferrybox leaves a server to you

| State | Why | What to do |
| --- | --- | --- |
| `needs-edit` | Your own `~/.ssh/config` names the old key. ferrybox does not edit it | Change the lines it shows, then `-resume` (`-status` and the dashboard say when it is ready to finish). The old key stays on the server until then |
| `by-hand` | The old line has `command=`, or `authorized_keys` is a symlink | Change the key there yourself, then `-skip` |
| `elsewhere` | GitHub, GitLab and the like | Change the key in its settings, then `-skip` |
| `offline`, `failed`, `stopped` | See the message | `-resume` |

**If the old key has leaked**, do not wait for the edit: `ferrybox keys uninstall <key> <host>` removes it at once. Hosts
that still name the old key stop working until you edit them.

The old key is never deleted from ferrybox, and neither key can be removed while the rotation is unfinished. When all is
done: `ferrybox keys rm <key>`.

## What ferrybox cannot know

- Other computers or people that use the old key, and tools with their own path to it (Git signing, scripts).
- A tool that writes `authorized_keys` later (Ansible, cloud-init) may bring the old key back.
- If the old key still gets in after its line is gone (the server reads keys from another file too), ferrybox warns.

## Limits

- The new key cannot be a security key (`-sk`), and one with a passphrase needs that passphrase saved in ferrybox.
- A server that wants a second factor cannot pass step 2, so it keeps the old key.
- Tested against OpenSSH on Alpine (busybox) and Debian 13 (dash). **Not tested:** SELinux (ferrybox runs `restorecon`
  where it exists), Tailscale SSH (it does not use keys, so step 2 should fail and the old key stay), hosts reached
  through a `ProxyCommand` such as SSM, and a security key as the old key.
