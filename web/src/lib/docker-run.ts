// A container on its way: what to say and do when the daemon refuses it or
// it does not stay up.

import { ApiError } from "@/lib/api"
import type { DockerRefusal, LogLine, Run } from "@/lib/docker-api"
import { sentence } from "@/lib/format"
import { thisComputer } from "@/lib/platform"

export const isOver = (r: Run) => r.ended !== null

// Fix is where the trouble is, and so what the page offers: a field of the
// form, the same again, the password, or the container that ended.
export type Fix = "image" | "name" | "ports" | "storage" | "network" | "command" | "again" | "ended" | "locked"

export type Failure = {
  fix: Fix
  title: string
  body: string
  // The end of the log of one that ended.
  log: LogLine[]
  // The port that is taken, and one that is free.
  port?: number
  free?: number
}

type Said = DockerRefusal & { exit?: number | null; log?: LogLine[] }

// failureOf is why there is no running container of that name and image.
export function failureOf(e: Said, name: string, image: string): Failure {
  const own = e.error && sentence(e.error).replace(/([^.!?])$/, "$1.")
  const say = (fix: Fix, title: string, body = own): Failure => ({ fix, title, body, log: e.log ?? [], port: e.port, free: e.free_port || undefined })
  switch (e.code) {
    case "port_taken":
      return say("ports", e.port ? `Port ${e.port} is taken` : "A port is taken", `${own} The container was not started.`)
    case "name_taken":
      return say("name", `The name ${name} is taken`)
    case "image_unknown":
      return say("image", `There is no image named ${image}`, "Check how it is written, and the version after the colon. A private image needs docker login in a terminal first.")
    case "image_login":
      return say("image", `${image} could not be downloaded`)
    case "image_arch":
      return say("image", `${image} does not run on ${thisComputer}`)
    case "image_rate":
      return say("again", "No more downloads for now")
    case "image_offline":
      return say("again", `${image} could not be downloaded`)
    case "folder_unseen":
      return say("storage", "Docker can't see that folder")
    case "no_folder":
      return say("storage", "That folder is not there")
    case "refused":
      return say("storage", "ferrybox does not do this from a web page")
    case "no_network":
      return say("network", "That network is not there")
    case "no_command":
      return say("command", "The command is not in the image")
    case "locked":
      return say("locked", "Your password first")
    case "ended":
      return say("ended", `${name} ended at once`, own ? own.replace("It ended at once, with exit code", "Exit code") : `Exit code ${e.exit ?? 0}: its command was done.`)
    case "unavailable":
      return say("again", "Docker does not answer")
  }
  return say("again", `${name} could not be started`)
}

// runFailure is failureOf for a run that is over; none for one that runs, or
// that was cancelled.
export function runFailure(r: Run): Failure | undefined {
  if (r.state !== "failed" && r.state !== "ended") return undefined
  // One that ended without an error has no code.
  const code = r.state === "ended" ? (r.code ?? "ended") : r.code
  return failureOf({ error: r.error ?? "", code, exit: r.exit, log: r.log, free_port: r.free_port }, r.name, r.image)
}

export function refusal(e: unknown): DockerRefusal {
  const body = e instanceof ApiError && e.body && typeof e.body === "object" ? (e.body as DockerRefusal) : undefined
  return { ...body, error: body?.error ?? (e instanceof Error ? e.message : String(e)) }
}
