---
title: Tunnels
description: Reach a database or web page on a server as if it ran on your own computer.
---

A tunnel connects a port on your computer to a port on the other side of a server. You open `localhost:5432` here, and you reach the database over there.

## When you need it

- A database listens only inside the server, which is right, and you want to look at it from your laptop.
- An admin page has no public address.
- You need an [AWS database](../aws/databases.md) or something in a [Kubernetes cluster](../aws/clusters.md).

## What you see

Open [Tunnels](dashboard:/tunnels). Each line is one tunnel: its state, where it leads, the port on this computer, and what it goes through. The switch turns it on and off.

ferrybox keeps a tunnel up. If the network goes away or your computer sleeps, it connects again by itself.

| State | Meaning | What to do |
| --- | --- | --- |
| **Connected** | It works | Nothing |
| **Retrying** | The connection broke, and ferrybox tries again | Wait, or open its **Log** |
| **Port in use** | Another program has that port here | Stop that program, or make a tunnel with another port |
| **Waiting for you** | ssh asks for a password or a host key | Answer it in the dashboard or with `ferrybox prompts` |
| **Sign in to AWS** | Your AWS sign-in has ended | [Sign in again](../aws/sign-in.md) |

## Make a tunnel

1. Choose **New tunnel**, then **Through a host**.
2. Pick the host. For **Kind**, leave Local.
3. **Listen on** is the port on this computer. **Connect to** is the address as the server sees it. A database on the server itself is `localhost` and its port.
4. Choose **Save forward**.

```bash
ferrybox forwards add vps -L 5432:localhost:5432
```

Read it as: my port 5432, to `localhost:5432` as seen from `vps`.

The other two kinds:

- **SOCKS** (`-D`): a proxy for a browser. Everything it opens goes out from the server. `ferrybox forwards add vps -D 1080`
- **Remote** (`-R`): the other way round. A port on the server leads to your computer. The dashboard only gives you the command for this one: `ferrybox forwards add vps -R 8080:localhost:3000`

> [!WARNING]
> A tunnel listens only on this computer. With `-public`, other computers in your network can use it too, and so reach your database. The dashboard cannot make such a tunnel.

## Take it back

- Switch it off, and it stays in the list: the switch, or `ferrybox forwards off ID`.
- **Remove** deletes it with its history and log. There is no undo, but you can make it again: `ferrybox forwards rm ID`.

`ferrybox forwards ls` shows the IDs. Nothing changes on the server.

## What can go wrong

Open the tunnel and read its **Log**, or run `ferrybox forwards log ID -f`. It has what ssh said, with secrets hidden. It keeps the newest 500 lines of the last 30 days.

- **It is connected, but the program gets no answer.** Then the last part fails: nothing listens at the address you gave under **Connect to**. Check it on the server, and remember that it is the address as the server sees it.
- **It worked and stopped.** Look at the host first. A tunnel needs a login that works without questions.
