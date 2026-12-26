---
title: Docker cleanup
description: See what Docker keeps and nothing uses, and free the space.
---

Docker keeps a lot that nothing uses any more: old images, leftovers of builds, stopped containers. [Cleanup](dashboard:/docker/cleanup) lists it with its size. Nothing goes until you have seen exactly what, and said yes.

## What is in the list

The least risk comes first.

| What | What you lose | Ticked at first |
| --- | --- | --- |
| Build cache | Nothing. The next build takes longer | Yes |
| Images nothing uses | Docker downloads or builds them again when needed | Yes |
| Stopped containers | What they wrote inside themselves, and their logs. Volumes stay | No |
| Volumes nothing uses | All data in them | No |

- An image that a stopped container was made from is in use. It is not in the list until that container is gone.
- What is **protected**, part of ferrybox, or stopped by a [rule](docker-rules.md) that will start it again says so. It stays unless you tick it by itself.
- Volumes that are not on this computer's own disk are left out.

> [!WARNING]
> Docker can't download an image again that was only made here, by hand or from a file, or that its registry no longer has. Take its tick away to keep it.

## Sizes and times

Images share parts with each other and with the build cache. A size is what comes free if only that one goes, so a sum with images in it says **about**.

Docker does not write down when an image or a volume was last used. The list says when it was made instead. For the build cache and stopped containers it knows.

For a volume, ferrybox guesses from its name what is in it, and says **Probably**. It does not look inside.

To add all this up, Docker needs some seconds, or longer with a lot of images. ferrybox asks only when you open the page, and keeps the answer for a while. **Check again** asks once more.

## Free it

1. Tick what should go. For each volume, ferrybox asks by itself.
2. Choose **Free**. You see the exact list, with what cannot be undone on top.
3. Confirm.

Each item is looked at once more right before it goes. If something uses it by then, or it changed, it is skipped, and the result says why. ferrybox never removes anything by force.

You can close the page meanwhile. **Cancel the rest** stops before the next item. What is gone by then does not come back. At the end ferrybox asks Docker again, so the space it says is what really came free.

## In a terminal

```bash
ferrybox docker cleanup          # shows the list, and changes nothing
ferrybox docker cleanup -all     # not only the 10 biggest of each kind
ferrybox docker cleanup free -cache -images
ferrybox docker cleanup free -containers -volume shop_data
```

`free` takes only what you name, and asks before it starts. Each volume needs its own name and its own yes. With `-y` it does not ask, which a script needs. No option takes all volumes.

`-json` prints the list, or what became of each item.

## What can go wrong

| You see | Why | What to do |
| --- | --- | --- |
| It is in use now | A container was made from it since | Nothing. To free it, remove that container first |
| It changed since you saw it | It ran again, or got another name | Look at the list again |
| Less came free than expected | Other images share its parts | Free those too, if nothing needs them |
| The disk of this computer is as full as before | Docker's virtual machine keeps the space for itself, or gives it back later | Nothing. Docker can use it again |
| Docker stopped answering | It broke or was turned off in the middle | What was not reached is still there. Start Docker and look again |
