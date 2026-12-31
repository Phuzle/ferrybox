---
title: Deployments
description: What happens when ferrybox puts a version on a host, and what a lost connection means.
---

A deployment puts a version of an app on its host. Before it starts you see the plan: what ferrybox will do, in order. Nothing changes before you choose **Deploy**.

## Steps

1. **Waiting**: one deployment at a time on a host.
2. **Checking**: the host has room for one more copy, and its ports are free.
3. **Fetching images**: every image, pinned to its digest.
4. **Switching**: the old containers stop and the new ones start. Visitors see an "Updating" page for a few seconds.
5. **Live**: the new version serves.

The page shows each step and the host's log, live.

## How it can end

| State | What it means |
| --- | --- |
| **Live** | The new version serves |
| **Stopped** | It stopped before the switch. The old version never stopped |
| **Went back** | The new version failed after the switch. The old version serves again |
| **Broken** | Going back failed too. Choose **Bring version N back**, or look at the host |
| **Not known** | ferrybox lost the host. See below |

## Lost connection

A small helper on the host runs the deployment, so it goes on when this Mac sleeps or the network drops. The helper writes how it ended. When the host answers again, ferrybox reads that and the page shows the end.

If the helper itself stopped before the end, the page says so. Choose **Bring version N back** to start the old version again.

Or choose **Take it as it is**. ferrybox looks at the host and says which version runs there. When you say yes, that version is the current one, and you can deploy again. No version is started or stopped.

## Stop

While a deployment waits, checks or fetches, **Stop** ends it. The old version keeps running.
