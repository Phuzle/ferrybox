---
title: Code and images
description: Logins for private images, how ferrybox keeps them, and what a host gets.
---

[Code and images](dashboard:/apps/code) lists what ferrybox signs in with to fetch what your apps are made from.

## Image logins

A public image needs no login. For a private one, ferrybox needs a user name and a token of its registry, such as `ghcr.io`.

1. Make a token that may only read images. On GitHub: **Settings**, **Developer settings**, **Personal access tokens**, **Tokens (classic)**, and tick only `read:packages`.
2. Open [Code and images](dashboard:/apps/code) and choose **Add login**. New app and the plan offer it too when an image needs one.
3. Type the registry, the user name and the token, and the token's last day if it has one.

ferrybox tries the login at the registry first and saves nothing if it is refused. There is one login for each registry: **New token** puts another in its place.

ferrybox tells you 14 days before a token ends, and once when it has ended. What runs goes on running; only fetching a private image fails.

## Where a login goes

- **On this Mac**: in the secret store, never in ferrybox's database or its log. The dashboard never shows it again.
- **To the registry**: only when an image can't be read without it, and only over HTTPS.
- **To a host**: only for a deployment that needs it, in memory (`/run`), in a folder that systemd removes when the deployment ends, also when it fails or is killed. It is gone as soon as the images are there. The host's own Docker login (`~/.docker/config.json`) is not read or changed.

Someone who is root on the host while the images are fetched could read the login. Use a token that can only read.
