---
title: Install ferrybox
description: Install ferrybox on macOS or Linux, start it, keep it up to date, and remove it again.
---

ferrybox is one program. It runs in the background on your computer, and you talk to it with the dashboard or the `ferrybox` command.

## Homebrew

This is the easiest way, on macOS and on Linux.

```bash
brew install phuzle/tap/ferrybox
ferrybox setup      # makes the workspace and starts the background service
ferrybox password   # sets the password of the dashboard
```

Then open [http://127.0.0.1:7319](http://127.0.0.1:7319) and sign in.

If Homebrew says that it does not trust the tap, run `brew trust phuzle/tap` and install again.

> [!NOTE]
> Start ferrybox with `ferrybox setup`, not with `brew services`. A second service would run a second copy.

## Check that it works

```bash
ferrybox status   # what the daemon is doing
ferrybox doctor   # checks this computer, and says what to fix
```

The **daemon** is the part of ferrybox that runs in the background. It starts again by itself when you log in.

## Download

Each [release](https://github.com/Phuzle/ferrybox/releases) has a file for macOS (`arm64` for Apple silicon, `amd64` for Intel) and Linux (`amd64`, `arm64`), and a `checksums.txt`.

```bash
shasum -a 256 -c checksums.txt --ignore-missing
tar -xzf ferrybox_<version>_darwin_arm64.tar.gz
./ferrybox setup --link-fbx   # also adds the short name fbx next to it
```

If macOS refuses to open a file that a browser downloaded, run `xattr -d com.apple.quarantine ./ferrybox` once.

## In a container

The image `ghcr.io/phuzle/ferrybox` is for a Linux server that keeps the backups. On a Mac, use Homebrew: a container has no Keychain.

```bash
docker run -d --name ferrybox --network host --restart unless-stopped --stop-timeout 25 \
  --cap-drop ALL --security-opt no-new-privileges -e TZ=Europe/Berlin \
  -v ferrybox:/data ghcr.io/phuzle/ferrybox:latest
docker exec -it ferrybox ferrybox password
```

- The dashboard answers only on the server itself. Reach it from your computer with `ssh -L 17319:127.0.0.1:7319 you@example.com`, and open `http://127.0.0.1:17319`.
- Everything is in the volume `/data`, also the keys and saved passwords, as files that are not encrypted. Who can read the volume can read them.
- The container runs as user 10001. A folder that you mount instead of a volume must belong to that user. Do not use `--user`.
- `ssh` is in the image. `aws` and `kubectl` are not.
- To upgrade, pull the new image and make the container again with the same volume.

## Upgrade

With Homebrew, `brew upgrade ferrybox` is enough. ferrybox sees the new version and restarts into it when nothing important is running, such as a backup or a sign-in. Tunnels go down for a moment and come back by themselves.

You can also upgrade from ferrybox:

- In the dashboard: [Settings, Updates](dashboard:/settings/updates), then **Upgrade…**. ferrybox looks for a new version every 6 hours, and the header shows **Upgrade available**. The dialog shows how far the download is, and **Cancel** stops it until Homebrew installs.
- In a terminal: `ferrybox upgrade`. With `ferrybox upgrade -check` it only looks.

A downloaded program does not upgrade itself. Replace the file, then run `ferrybox setup`.

After an upgrade, macOS may ask again if ferrybox can use its Keychain items. Choose **Always Allow**.

## Where it keeps things

| Place | What is there |
| --- | --- |
| `~/ferrybox` | The workspace: settings (`config.json`), logs, the database and your backups |
| Keychain (macOS) | Private keys and saved passwords. On Linux they are files in the workspace |
| `~/.ssh/ferrybox` | The hosts you add in ferrybox, and backups of your SSH config |
| `~/.aws/ferrybox` | Backups and the history of changes to your AWS config |

## Remove

1. Take ferrybox out of the places it was added to. Do only what you used:

   ```bash
   ferrybox hosts unlink               # the line in ~/.ssh/config
   ferrybox aws keys restore PROFILE   # for each profile whose keys are in the Keychain
   ferrybox setup --remove-https       # the address https://ferrybox.localhost
   ```

2. Save the keys you still need: `ferrybox keys export -o FILE KEY`.
3. Stop the service: `ferrybox setup --uninstall-service`.
4. Remove the program: `brew uninstall ferrybox`.

Your backups stay in `~/ferrybox` until you delete that folder yourself.

> [!WARNING]
> Deleting `~/ferrybox` deletes every backup in it. There is no second copy.
