---
title: Troubleshooting
description: Common problems with ferrybox, why they happen, and what to do.
---

Start with these two. They change nothing.

```bash
ferrybox status   # does ferrybox run?
ferrybox doctor   # checks this computer, and says what to fix
```

Then look at [Home](dashboard:/): **Needs you** lists what waits. The [Timeline](dashboard:/timeline) with **Problems only** shows what went wrong before.

## The dashboard does not open

1. Run `ferrybox status`. If ferrybox does not run, start it with `ferrybox setup`.
2. If it stops again, read the end of `~/ferrybox/logs/ferrybox.log`.
3. If another program uses port 7319, change `http_addr` in `~/ferrybox/config.json` to a free one, such as `127.0.0.1:7330`. Then run `ferrybox setup`.

## I forgot the dashboard password

`ferrybox password` sets a new one. It does not ask for the old one, because you are already signed in to this computer.

## A server ssh does not know

The first time you reach a server, ssh asks if you trust its key. This protects you from somebody who pretends to be your server. ferrybox never says yes for you, and the dashboard cannot either.

1. Start again what you wanted to do, such as **Install** or **Test login**.
2. While it waits, run this in a terminal:

   ```bash
   ferrybox prompts                   # shows the question and its ID
   ferrybox prompts answer ID yes
   ```

3. Compare the fingerprint first. Your provider often shows it in its console.

Or log in once with plain `ssh HOST`, and say yes there.

## The host key has changed

ssh stops everything, and that is right. There are two reasons:

- The server was installed again, or has another server's old address. Then the old key is just out of date.
- Somebody is between you and the server.

Find out which one it is. If you know that the server is new, forget the old key:

```bash
ferrybox knownhosts check HOST   # shows both fingerprints
ferrybox knownhosts rm HOST      # asks first, and keeps a backup
```

## A server still asks for a password

- Is the key there? Open the key and look under **On these hosts**, or [install it](keys/install.md) again. If it is there, nothing changes.
- Does the host use that key? Open the host, choose **Edit**, and look at **Key**.
- Is it the right user? `root` and `deploy` have different lists of keys.
- On a server that somebody else manages, keys can be turned off or kept in another file.

## Something waits, and nothing happens

ssh may be waiting for a password. Home lists it under **Needs you**, and `ferrybox prompts` prints it. In the dashboard you have about 2 minutes to answer. After that, use `ferrybox prompts answer ID` in a terminal. A question waits up to 12 hours, and `ferrybox prompts dismiss ID` ends it.

## The page Restores and checks is empty

It shows only the last hour. Backups are under [Runs](dashboard:/sync/runs). See [Restores and checks](sync/restore.md#restores-and-checks).

## A backup fails

Open the run and read the first line. [Runs](sync/runs.md#what-can-go-wrong) explains the common ones. To test the way to the server without copying anything:

```bash
ferrybox sync check APP
```

## New backup says that the request has ended

A request is good for 15 minutes, and ends when ferrybox restarts. Send it again, and run the new command soon.

## The disk is full

See [Use less space](sync/storage.md#use-less-space). Backups stop when less than 5 GB is free.

## macOS asks about the Keychain again and again

Choose **Always Allow**, not only **Allow**. After each upgrade it asks once more, because the program has changed.

## AWS commands say that a token has expired

[Sign in again](aws/sign-in.md#sign-in-again). If ferrybox says that you are signed in and `aws` does not, look which profile the terminal uses: `echo $AWS_PROFILE`.

## Report a problem

Open [an issue on GitHub](https://github.com/Phuzle/ferrybox/issues/new). Add the version (`ferrybox version`) and what `ferrybox doctor` prints.

> [!WARNING]
> Read what you paste. Logs hide secrets, but they have the names and addresses of your servers. For a security problem, use the [private way](security.md#found-a-problem).
