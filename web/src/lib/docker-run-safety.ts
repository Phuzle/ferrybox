// Which folders of this computer a container may not be given from a web page.
// The daemon checks again, after it followed every link in the path.

import { thisComputer } from "@/lib/platform"

// tidy is a path without what changes nothing, in small letters, as a Mac's
// disk takes both. The home folder is ~.
function tidy(path: string): string {
  const parts: string[] = []
  for (const p of path.trim().toLowerCase().split("/")) {
    if (p === "..") {
      if (parts[0] === "~" && parts.length === 1) parts.splice(0, 1, "users")
      else parts.pop()
    } else if (p && p !== ".") parts.push(p)
  }
  const whole = `${parts[0] === "~" ? "" : "/"}${parts.join("/")}`
  return whole
    .replace(/^\/(system\/volumes\/data|volumes\/macintosh hd|private)(?=\/|$)/, "")
    .replace(/^\/(?:users\/(?!shared(?:\/|$))|home\/)[^/]+|^\/root(?=\/|$)/, "~") || "/"
}

const everything = new Set(["/", "/users", "/home", "/system", "/system/volumes", "/volumes"])
// Where Docker's socket is, and the folders around it.
const docker = /(^|\/)(docker|containerd|podman)([\w.-]*)\.sock$|^\/(var(\/run)?|run)$|^~\/\.(docker|colima|lima|orbstack)(\/|$)|^~\/library\/containers\/com\.docker/

export function unsafeFolder(path: string): string | undefined {
  const p = tidy(path)
  if (docker.test(p)) return "This is where Docker's own socket is. Who has it controls Docker, and every other container."
  if (everything.has(p)) return `This would give the container everything on ${thisComputer}. Pick a folder inside it.`
  if (p === "~") return "This would give the container your whole home folder, with its keys and passwords. Pick a folder inside it."
  return undefined
}

export const inTerminal = "ferrybox does not do this from a web page. It works in a terminal."
