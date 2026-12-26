# The Mac that runs the macOS tests

GitHub's own Macs can take hours to come, so `Go (macOS)` in `ci.yml` runs on a Mac of @shivam's. GitHub advises
against self-hosted runners for public repositories: a pull request can hold any code. These limits keep strangers' code
off that Mac, and keep the tests away from everything else on it.

| Limit | Where |
| --- | --- |
| Pull requests from outside run nothing until @shivam approves | Settings > Actions > General: "Require approval for all external contributors" |
| The job is for pushes to `main` only | `if:` in `ci.yml` |
| The runner refuses any other event, branch or workflow | `only-main.sh`, a hook that root owns and jobs can't change |
| Jobs run as `ferrybox-ci`: no password, not an admin, no login Keychain, no way into the owner's home folder | `scripts/ci-runner-macos.sh` |
| No secrets: releases, npm, the image and the docs stay on GitHub's machines | `release.yml`, `npm.yml`, `docs.yml` |
| The Keychain and Docker tests are off | `FERRYBOX_KEYCHAIN_TESTS=0`, `FERRYBOX_NO_DOCKER=1` |

**Before approving a pull request from outside, look at its changes in `.github/`.** A pull request can change the
workflow file, and the approval is what stands before the runner. The hook refuses it too, but a hook is not a wall.

What is left: a job can use the network, read what every account of that Mac can read, and leave files in its own
account for the next job. Code gets there only through `main`.

## Set it up

On that Mac, from your own admin account:

1. Remove a runner that is there already. In its folder: `./svc.sh uninstall` if it runs as a service (or stop
   `./run.sh`), then `./config.sh remove`.
2. Run `./ci-runner-macos.sh` (from `scripts/`). It says what it will do and asks.
3. `./ci-runner-macos.sh --check` shows the limits at any time. After a change to the script, `--update` writes them
   again and restarts the runner. `--remove` takes all of it away.

The Mac must be awake to take a job. A job waits for up to 24 hours.
