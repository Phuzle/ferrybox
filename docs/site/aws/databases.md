---
title: AWS databases
description: Connect to an RDS or Aurora database that has no public address, through a tunnel.
---

A database in AWS usually cannot be reached from outside. The Databases page lists yours, and opens a tunnel to one, so that a program on your computer can use it.

## When you need it

- You want to look into a database with `psql`, `mysql` or a desktop app.
- You do not want to give the database a public address for that.

## What you need

- A profile that is [signed in](sign-in.md) and may list databases.
- A computer in AWS (an EC2 instance) in the same network as the database, with AWS Systems Manager on it. The tunnel goes through it.
- A role that may use `ssm:StartSession` on that instance and on the document `AWS-StartPortForwardingSessionToRemoteHost`.
- The program `session-manager-plugin`. `ferrybox aws tools -install` offers to install it.

## What you see

Open [Databases](dashboard:/aws/databases) and pick a profile. Each line is one database, with its engine and its tunnel. The list comes from AWS. **Check again** asks AWS once more, because ferrybox cannot know by itself that something changed there.

## Open a tunnel

1. Choose **Open tunnel** on the database.
2. Under **Run the tunnel as**, pick a profile that may start one. It can be another profile than the one that lists the databases.
3. Pick the instance to go through and a free port on this computer.

```bash
ferrybox aws db ls shop-ReadOnly
ferrybox aws db tunnel -aws-profile shop-Admin shop-ReadOnly orders
```

Now open the database here. The section **Connect** has a URL to copy, one for programs in Docker, and a ready command.

```bash
ferrybox aws db url shop-ReadOnly orders
ferrybox aws db url -docker shop-ReadOnly orders
```

The URL has no password in it. If the database takes IAM sign-in, `ferrybox aws db token -copy shop-ReadOnly orders` makes a short-lived token to use as the password. ferrybox does not keep it.

## Take it back

- **Close tunnel** closes it and keeps it in the list. You can open it again.
- **Remove the tunnel** deletes it. Nothing changes in AWS.

All tunnels are also on the [Tunnels](dashboard:/tunnels) page. See [Tunnels](../ssh/tunnels.md).

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| **Sign in to AWS** | The sign-in has ended | [Sign in again](sign-in.md#sign-in-again), and the tunnel comes back |
| **Not allowed by AWS** | The role may not start a session | Pick another profile under **Run the tunnel as**, or ask for `ssm:StartSession` |
| A tool is not installed | `session-manager-plugin` is missing | `ferrybox aws tools -install` |
| No instance to go through | No instance in that network has Systems Manager | Ask the person who manages AWS in your company |
| Connected, but the database does not answer | Its security group does not let the instance in | Allow the instance there, on the port of the database |
