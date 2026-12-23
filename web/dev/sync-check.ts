/// <reference types="node" />
// The dashboard's Sync client (src/lib/sync.ts) against a real daemon:
// what it sends must be taken, and what comes back must have the fields the
// pages use. TestDashboardClient (internal/sync/api) starts the daemon and
// runs this with bun: BASE is the management API, TMP an empty folder,
// BLOCKED the id of a check that runs until it is cancelled.

import { mkdirSync, readFileSync, symlinkSync, writeFileSync } from "node:fs"

import type { FileList, Scrub, SnapshotDetail, SnapshotDiff, SnapshotList, SnapshotRef, SyncAppDetail, SyncApps, SyncJob, SyncTask } from "../src/lib/sync"

const base = process.env.BASE!
const tmp = process.env.TMP!
const real = globalThis.fetch
globalThis.fetch = ((u: string, init?: RequestInit) => real(u.startsWith("/") ? base + u : u, init)) as typeof fetch

const { clientEnv, downloadURL, errorCode, syncApi, syncKeys, taskPercent } = await import("../src/lib/sync")
const { ApiError, head, request } = await import("../src/lib/api")

// The TypeScript client, by a path tsc does not follow: it has its own config.
type Client = { backup(o: { job: string; tag: string; sources: { kind: string; name: string; path: string }[] }): Promise<unknown> }
const clientPath: string = "../../clients/js/src/index"
const { Ferry } = (await import(clientPath)) as { Ferry: new (o: Record<string, unknown>) => Client }

let failed = 0
const ok = (name: string, good: unknown, got?: unknown) => {
  if (good) return
  failed++
  console.log("FAIL", name, JSON.stringify(got))
}
const refused = async (code: string, p: Promise<unknown>) => {
  const got = await p.then(
    () => "no error",
    (e) => errorCode(e) ?? String(e)
  )
  ok(code, got === code, got)
}
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))
const get = <T>(key: string) => request<T>("GET", key)
const ended = async (id: string) => {
  for (;;) {
    const { task } = await get<{ task: SyncTask }>(syncKeys.task(id))
    if (task.state !== "running") return task
    await sleep(20)
  }
}

// Apps, and a backup sent with the settings the dashboard shows.
const none = await get<SyncApps>(syncKeys.apps)
ok("no apps", none.tenants.length === 0 && none.push.url, none)
const made = await syncApi.addApp("acme")
ok("add app", made.token.startsWith("fbx_") && made.tenant.name === "acme", Object.keys(made))
await refused("tenant_exists", syncApi.addApp("acme"))

const env = Object.fromEntries(
  clientEnv("acme", made.push, made.token)
    .split("\n")
    .map((l) => [l.slice(0, l.indexOf("=")), l.slice(l.indexOf("=") + 1)])
)
const ferry = new Ferry({
  url: env.FERRYBOX_URL,
  tenant: env.FERRYBOX_TENANT,
  token: env.FERRYBOX_TOKEN,
  receiptKeys: env.FERRYBOX_RECEIPT_KEYS.split(","),
  state: `${tmp}/state`,
  outbox: `${tmp}/outbox`,
})
const src = `${tmp}/src`
const odd = "a\n\u202egpj.exe #?&%.txt"
mkdirSync(`${src}/im ages`, { recursive: true })
writeFileSync(`${src}/${odd}`, "odd")
writeFileSync(`${src}/im ages/x.txt`, "x")
symlinkSync("im ages/x.txt", `${src}/link`)
for (let i = 0; i < 4; i++) {
  writeFileSync(`${src}/n.txt`, `v${i}`)
  await ferry.backup({ job: "nightly", tag: `t${i}`, sources: [{ kind: "folder", name: "files", path: src }] })
}

// What the pages read.
const app = await get<SyncAppDetail>(syncKeys.app("acme"))
ok("app", app.tenant.snapshots === 4 && app.tenant.health === "ok" && app.tenant.lastBackup && app.jobs[0].keepLast && app.push.url, app)
ok("no token in reads", !JSON.stringify([app, await get(syncKeys.apps)]).includes(made.token))
const { jobs } = await get<{ jobs: SyncJob[] }>(syncKeys.jobs)
ok("jobs", jobs.length === 1 && jobs[0].tenant === "acme" && jobs[0].newest === "t3", jobs)
const list = await get<SnapshotList>(syncKeys.snapshots("acme", "nightly"))
ok("snapshots", list.snapshots.map((s) => s.tag).join() === "t3,t2,t1,t0", list)

const t3: SnapshotRef = { app: "acme", job: "nightly", tag: "t3" }
const t0 = { ...t3, tag: "t0" }
const detail = await get<SnapshotDetail>(syncKeys.snapshot({ ...t3, tag: "latest" }))
ok("latest", detail.tag === "t3" && detail.newest && detail.previous === "t2" && detail.client.name && detail.sources[0].name === "files" && detail.symlinks === 1, detail)
const top = await get<FileList>(syncKeys.files(t3, ""))
ok("sources", top.entries[0].path === "files" && top.entries[0].type === "dir", top)
const files = await get<FileList>(syncKeys.files(t3, "files"))
const oddPath = files.entries.find((e) => e.name === odd)?.path ?? ""
ok("odd name", oddPath, files)
ok("symlink", files.entries.some((e) => e.type === "symlink" && e.target === "im ages/x.txt"), files)
ok("folder with a space", (await get<FileList>(syncKeys.files(t3, "files/im ages"))).total === 1)
const diff = await get<SnapshotDiff>(syncKeys.diff(t3, "t2"))
ok("diff", diff.changed === 1 && diff.changes[0].op === "~" && diff.changes[0].path === "files/n.txt", diff)

// Downloads, and the HEAD that asks first.
const headStatus = (path: string) =>
  head(downloadURL(t3, path)).then(
    () => 200,
    (e) => (e instanceof ApiError ? e.status : String(e))
  )
ok("HEAD", (await headStatus(oddPath)) === 200)
ok("HEAD of a symlink", (await headStatus("files/link")) === 400)
ok("HEAD of nothing", (await headStatus("files/none")) === 404)
const file = await fetch(downloadURL(t3, oddPath))
ok("download", (await file.text()) === "odd" && file.headers.get("content-disposition")?.startsWith("attachment"), file.status)
ok("download all", (await (await fetch(downloadURL(t3))).arrayBuffer()).byteLength > 1000)

// Retention asks only when snapshots would go.
const retain = (keepLast: number, token?: string) => syncApi.setRetention("acme", "nightly", { keepDays: 0, keepLast }, token)
ok("raise retention", (await retain(9)) === undefined)
const lower = await retain(2)
ok("lower retention", lower?.removes.count === 2 && lower.removes.oldest.tag === "t0" && lower.removes.newest.tag === "t1" && lower.job.keepLast === 9 && lower.keepLast === 2, lower)
await refused("confirm_stale", retain(1, lower?.confirm))
ok("retention saved", (await retain(2, (await retain(2))?.confirm)) === undefined)

// Tasks: a check, a restore, a cancel.
const check = await ended((await syncApi.verify(t3)).task.id)
ok("check", check.kind === "verify" && check.state === "done" && taskPercent(check) === 100 && check.result?.blobs, check)
const to = `${tmp}/out`
const ask = await syncApi.askRestore(t3, { to, path: "files" })
ok("restore asks", ask.to === to && ask.files === 3 && ask.symlinks === 1 && ask.snapshot.tag === "t3", ask)
const restored = await ended((await syncApi.restore(t3, { to, path: "files" }, ask.confirm)).task.id)
ok("restore", restored.state === "done" && restored.to === to && readFileSync(`${to}/files/${odd}`, "utf8") === "odd", restored)
await refused("destination_exists", syncApi.askRestore(t3, { to }))
await refused("destination_invalid", syncApi.askRestore(t3, { to: "x" }))
const { tasks } = await get<{ tasks: SyncTask[] }>(syncKeys.tasks)
ok("tasks", tasks.length === 3 && tasks[0].id === restored.id, tasks)
await syncApi.cancel({ kind: "verify", id: process.env.BLOCKED! })
const cancelled = await ended(process.env.BLOCKED!)
ok("cancel", cancelled.state === "cancelled", cancelled)
await refused("task_unknown", get(syncKeys.task("nope")))

let scrub = await syncApi.scrub()
while (scrub.running || !scrub.last) {
  await sleep(20)
  scrub = await get<Scrub>(syncKeys.scrub)
}
ok("scrub", scrub.last.bad === 0 && Array.isArray(scrub.bad) && Array.isArray(scrub.damaged), scrub)

// Removing, and what is unknown after.
const gone = await syncApi.askRemoveSnapshot(t0)
ok("remove snapshot asks", gone.snapshot.tag === "t0" && !gone.newest && !gone.only, gone)
await syncApi.removeSnapshot(t0, gone.confirm)
await refused("snapshot_unknown", get(syncKeys.snapshot(t0)))
await refused("snapshot_unknown", get(syncKeys.snapshots("acme", "nightly", "t0")))
await refused("job_unknown", get(syncKeys.snapshots("acme", "nope")))
const rotated = await syncApi.rotateToken("acme")
ok("rotate", rotated.token.startsWith("fbx_") && rotated.token !== made.token)
ok("disable", (await syncApi.setDisabled("acme", true)).tenant.disabled)
ok("enable", !(await syncApi.setDisabled("acme", false)).tenant.disabled)
const bye = await syncApi.askRemoveApp("acme")
ok("remove app asks", bye.tenant.snapshots === 3 && bye.tenant.storedBytes > 0, bye)
await syncApi.removeApp("acme", bye.confirm)
await refused("tenant_unknown", get(syncKeys.app("acme")))

console.log(failed ? `${failed} failed` : "all passed")
process.exit(failed ? 1 : 0)
