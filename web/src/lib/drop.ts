// The host page's Drop section without React (bun test drives it): the
// checks the daemon makes too (internal/sshm: ValidDropName,
// ValidDropFolder), the names files are sent under, and the request. The
// browser sends the files' contents; no path on this computer.

import { activityKeys, type ActivityItem } from "@/lib/activity"
import { request } from "@/lib/api"
import { plural } from "@/lib/format"
import { shellLine, shellWord } from "@/lib/program"

// GET /v1/hosts/{name}/drop (sshm.DropInfo).
export type DropInfo = { folder: string; max_bytes: number; max_files: number }

// The answer to POST /v1/hosts/{name}/drop (sshm.DropStarted): the files
// are with the daemon, and activity is the job that sends them on.
export type DropStarted = { activity: string; host: string; folder: string; files: number; bytes: number }

// A file to send, and its name on the host.
export type DropFile = { file: File; name: string }

const path = (host: string) => `/v1/hosts/${encodeURIComponent(host)}/drop`

export const dropKeys = { info: path }

// dropForm is the request's body: the drop field first (the daemon checks
// it before it reads a file), then the files in the same order.
export function dropForm(files: DropFile[], folder: string, save: boolean): FormData {
  const form = new FormData()
  form.append("drop", JSON.stringify({ folder, save, files: files.map((f) => ({ name: f.name, size: f.file.size })) }))
  // A File of its own, so the name on this computer is not in the request.
  for (const f of files) form.append("file", new File([f.file], "file"))
  return form
}

export const dropApi = {
  send: (host: string, files: DropFile[], folder: string, save: boolean) =>
    request<DropStarted>("POST", path(host), dropForm(files, folder, save)),
}

// What sending a drop makes stale.
export const dropInvalidations = (host: string) => [activityKeys.list, path(host)]

// dropsOf are a host's drops in the activity list.
export function dropsOf(items: ActivityItem[] | undefined, host: string): ActivityItem[] {
  return (items ?? []).filter((i) => i.kind === "drop" && i.ref === host)
}

// removeDropCommand deletes sent files from the host again, asking about
// each. folder has no character a shell reads but ~, which means the home
// folder there (folderProblem); a plain name could start with "-".
export function removeDropCommand(host: string, folder: string, names: string[]): string {
  const at = folder.replace(/\/$/, "")
  return shellLine(["ssh", host, `rm -i -- ${names.map((n) => `${at}/${shellWord(n)}`).join(" ")}`])
}

const utf8Length = (s: string) => new TextEncoder().encode(s).length

// cleanDropName is name as the daemon takes it: slashes and control
// characters (also half characters, bidi marks and line breaks) become _,
// and so does a leading -; at most 255 bytes, keeping a short extension.
export function cleanDropName(name: string): string {
  let s = name.replace(/[/\\]|\p{Cs}|\p{Cc}|\p{Cf}|\p{Zl}|\p{Zp}/gu, "_")
  if (s.startsWith("-")) s = "_" + s.slice(1)
  if (s === "" || s === "." || s === "..") s = "_"
  return shorten(s, "")
}

// shorten cuts the part before the extension until s with suffix (put
// before the extension) fits 255 bytes.
function shorten(s: string, suffix: string): string {
  const dot = s.lastIndexOf(".")
  const ext = dot > 0 && utf8Length(s.slice(dot)) <= 32 ? s.slice(dot) : ""
  const base = Array.from(ext ? s.slice(0, dot) : s)
  while (base.length > 1 && utf8Length(base.join("") + suffix + ext) > 255) base.pop()
  return base.join("") + suffix + ext
}

// addDropFiles adds files under clean names, each its own: a second a.txt
// is a-2.txt.
export function addDropFiles(have: DropFile[], files: File[]): DropFile[] {
  const out = [...have]
  const taken = new Set(have.map((f) => f.name))
  for (const file of files) {
    const clean = cleanDropName(file.name)
    let name = clean
    for (let i = 2; taken.has(name); i++) name = shorten(clean, `-${i}`)
    taken.add(name)
    out.push({ file, name })
  }
  return out
}

// folderProblem says what is wrong with a folder on the host.
export function folderProblem(folder: string): string | undefined {
  if (!/^(~|~\/[A-Za-z0-9._@+/-]*|\/[A-Za-z0-9._@+/-]*|[A-Za-z0-9._@+][A-Za-z0-9._@+/-]*)$/.test(folder) || folder.length > 1024)
    return "Use ~/folder, /path or folder: letters, digits and . _ @ + - / only."
  if (folder.split("/").includes("..")) return "A folder with .. in it is not taken."
  return undefined
}

export const totalSize = (files: DropFile[]) => files.reduce((n, f) => n + f.file.size, 0)

// filesProblem says why files cannot be sent in one drop.
export function filesProblem(files: DropFile[], info: Pick<DropInfo, "max_bytes" | "max_files">): string | undefined {
  if (files.length > info.max_files) return `A drop is at most ${plural(info.max_files, "file")}; these are ${files.length}.`
  if (totalSize(files) > info.max_bytes)
    return `A drop is at most ${sizeText(info.max_bytes)}; these are ${sizeText(totalSize(files))}. Copy bigger files with scp.`
  return undefined
}

// sizeText is a size as the daemon writes it: "812 bytes", "3.4 MB".
export function sizeText(n: number): string {
  if (n < 1024) return plural(Math.round(n), "byte")
  const units = ["KB", "MB", "GB", "TB"]
  let v = n / 1024
  let i = 0
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024
    i++
  }
  return `${v.toFixed(1).replace(/\.0$/, "")} ${units[i]}`
}
