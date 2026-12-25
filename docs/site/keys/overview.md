---
title: Keys
description: What SSH keys are, how to make or import one, and where ferrybox keeps it.
---

An SSH key lets you log in to a server without a password. The Keys page makes keys, keeps their private half safe, and shows which hosts use them.

A key has two halves. The **public** half goes on servers, and anyone may see it. The **private** half stays with you, and nobody else may have it.

## When you need it

- You log in to a server, or use GitHub over SSH.
- Your keys are plain files in `~/.ssh` and you want them in the Keychain.
- You want to know which servers a key opens.

## What you see

Open [Keys](dashboard:/keys). Each line is one key:

- **Kept in**: where the private half is. **Keychain** is the macOS Keychain. **File** is a file on disk. **Security key** is a device such as a YubiKey. **Public only** means ferrybox has no private half. **~/.ssh** is a key that ferrybox found there and did not import.
- **Used by**: the hosts that log in with it.

Click a key for its page: the public half to copy, the hosts it is on, and the details.

## Make a key

1. Choose **New key**.
2. Give it a name, such as the computer it is for.
3. Leave the type on Ed25519, and choose **Generate**.

```bash
ferrybox keys new laptop
```

Then [put it on a server](install.md).

A key on a security device can only be made in a terminal, because you have to touch the device: `ferrybox keys new -t ed25519-sk yubi`.

## Import a key you have

Choose **Import** and drop the private key file. ferrybox reads it and leaves the file where it is.

```bash
ferrybox keys import ~/.ssh/id_ed25519
```

You can also import only a `.pub` file. Then ferrybox can put it on servers, but cannot log in with it.

## Use the keys in ssh and git

A host that you add in ferrybox already uses the ferrybox agent. An **agent** is a small program that signs logins, so that ssh never sees the private key.

For all other uses, such as git, point your shell at it:

```bash
eval "$(ferrybox agent)"
```

To make this last, put that line in `~/.zshrc` or `~/.bashrc`, or put the line that `ferrybox agent -config` prints in `~/.ssh/config`.

## Hide a key

Some keys only take up space, such as one that your company manages. Choose **Hide from lists** in the key's **More** menu. The key still works.

```bash
ferrybox keys hide old-key
ferrybox keys unhide old-key
```

To find hidden keys again, choose the link that shows them, under the list, or run `ferrybox keys ls -all`.

## Take it back

- Take a key off a server: [remove it there](install.md#remove).
- Remove a key from ferrybox: **Remove** in its menu, or `ferrybox keys rm KEY`.

> [!WARNING]
> Removing a key deletes its private half for good. Servers keep the public half, but you can no longer log in with it. To keep a copy, first run `ferrybox keys export -o FILE KEY`.

A file that you imported from is never deleted. A key on a security device stays on the device.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| macOS asks about the Keychain | A new version of ferrybox reads its items | Choose **Always Allow** |
| A key cannot be removed | It is part of a [rotation](rotation.md) that is not finished | Finish or cancel the rotation |
| A login still asks for a password | The key is not on that server, or ssh uses another one | [Install it](install.md), then **Test login** on the host |
