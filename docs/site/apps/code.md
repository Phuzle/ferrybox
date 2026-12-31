---
title: Code and images
description: Put an app online from a repo or a folder, and add logins for private images.
---

An app's compose file can come from a repo. [Code and images](dashboard:/apps/code) lists what ferrybox signs in with to fetch it and private images.

## Code

In **New app**, pick **Code**, then where it is:

| Way | For | It uses |
| --- | --- | --- |
| **GitHub, with gh** | Your repos on github.com | The GitHub CLI's sign-in on this Mac |
| **A folder on this Mac** | A repo you have here | What is committed there, never unsaved changes |
| **GitHub App** | Repos you pick on github.com, without gh | An app of your own on GitHub, see [below](#the-github-app) |
| **Git address** | GitLab, Gitea, your own server | Your ssh keys, or nothing for a public repo over https |

The repo needs a `compose.yaml` (or `compose.yml`, `docker-compose.yaml`, `docker-compose.yml`) at its top, whose services use ready images. Building an app from its code comes later: until then, a service with only `build:` stops the plan and says so.

To change where an app's compose file comes from, open the app's **Settings** and choose **Change**. What runs stays until the next deployment.

### What ferrybox does with a repo

- It fetches one branch's newest commit, reads the compose file, and deletes its copy. Nothing in the repo runs on this Mac: no hooks, no filters, no submodules, no Git LFS.
- It goes only over https or ssh. A server that sends it to another kind of address is not followed.
- It refuses a repo with a link that leads out of it, one larger than 500 MB, and one that takes longer than 10 minutes.
- Forks and pull requests are never deployed. With a git address ferrybox can't see whether a repo is a fork, so check whose repo it is.
- A server ferrybox reaches over ssh must be known to this Mac: connect to it once in a terminal and check its key.

Picking code asks for the dashboard password, because ferrybox reads it with your keys and logins.

### New commits

ferrybox looks each minute for a new commit on the branch. In the app's **Settings**, under **New commits**, choose for each environment what it does:

- **Tell me**, the default: you get a notification, and the app's **Overview** says so. Nothing is deployed until you deploy it.
- **Deploy newer images**: ferrybox deploys the commit by itself, but only when nothing in the compose file changed except the version of an image it already used. A commit that changes anything else, such as a folder of the host, a port or a new service, waits for you, and ferrybox says why.

Turning on **Deploy newer images** asks for the dashboard password and a yes, since everyone who can push to that branch can then change which version runs. It goes back to **Tell me** when you change where the app comes from. ferrybox does not deploy by itself while the environment is stopped, or when its last deployment did not end well.

### The GitHub App

With an app of your own, ferrybox reads only the repos you pick, and marks each commit it deployed on GitHub with how the deployment went. You make it once:

1. Open [Code and images](dashboard:/apps/code) and choose **Make the app**. For the repos of an organization, type its name.
2. GitHub shows what the app may do: read code, and write commit statuses. Say yes there, and GitHub brings you back.
3. Choose **Pick repos** and pick the ones ferrybox may read.

The app is private, and only the account that owns it can use it. GitHub never calls this Mac: ferrybox asks GitHub. The app's key is in this Mac's secret store.

**Remove** deletes the key here. ferrybox refuses while an app still comes from it. Delete the app on GitHub too: ferrybox shows you where.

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
