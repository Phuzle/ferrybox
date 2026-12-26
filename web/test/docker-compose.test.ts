import { describe, expect, test } from "bun:test"

import { activityInvalidations } from "../src/lib/activity"
import { changesOf, composeAt, diffOf, draftOf, emptyDraft, envFile, goodName, imageWords, isEmptyDraft, jobOver, jobText, jobTitle, looksCompose, madeWords, mainFile, nameFor, ownOf, planWords, portWords, requestOf, sameThings, serviceWords, takeFiles, toFill, withFile, withPort, withShown, type ComposeJob, type ComposeList, type Plan, type PlanService } from "../src/lib/docker-compose"

const file = (name: string, text: string, size = text.length) => ({ name, size, text: async () => text })
const main = (text = "") => [{ name: mainFile, text }]

describe("files that are chosen or dropped", () => {
  test("the YAML file is the compose file, .env has its place, the rest keeps its name", async () => {
    const got = await takeFiles(main(), [file("api.env", "A=1\r\nB=2"), file(".env", "TAG=1"), file("stack.yml", "\ufeffservices: {}")])
    expect(got.problem).toBeUndefined()
    expect(got.files).toEqual([{ name: mainFile, text: "services: {}" }, { name: envFile, text: "TAG=1" }, { name: "api.env", text: "A=1\nB=2" }])
    expect(got.open).toBe(mainFile)
  })
  test("a second YAML file is one of the others, unless it is named like a compose file", () => {
    expect(nameFor("prometheus.yml", main("services: {}"), true)).toBe("prometheus.yml")
    expect(nameFor("docker-compose.prod.yaml", main("services: {}"), true)).toBe(mainFile)
    expect(nameFor("prometheus.yml", main(), true)).toBe(mainFile)
    expect(nameFor("prometheus.yml", main(), false)).toBe("prometheus.yml")
  })
  test("the one that is named so wins", async () => {
    const got = await takeFiles(main(), [file("alerts.yml", "groups: []"), file("compose.yml", "services: {}")])
    expect(got.files.map((f) => f.name)).toEqual([mainFile, "alerts.yml"])
    expect(got.files[0].text).toBe("services: {}")
  })
  test("one that was asked for gets that name", async () => {
    const got = await takeFiles(main("x"), [file("my copy.txt", "listen 80;")], "nginx/default.conf")
    expect(got.files[1]).toEqual({ name: "nginx/default.conf", text: "listen 80;" })
  })
  test("no big ones, no binaries, no odd names", async () => {
    expect((await takeFiles(main(), [file("a.yml", "x", 300 * 1024)])).problem).toContain("too big")
    expect((await takeFiles(main(), [file("a.yml", "a\0b")])).problem).toContain("not a text file")
    expect((await takeFiles(main(), [file("a:b", "x")])).problem).toContain("name")
    expect(["a.env", "nginx/default.conf"].every(goodName)).toBe(true)
    expect(["../a", "/etc/x", "a//b", "", "a/b/c/d/e/f"].some(goodName)).toBe(false)
  })
})

test("a compose file is told from a command and an image", () => {
  expect(looksCompose("name: x\nservices:\n  web: {}")).toBe(true)
  expect(["postgres:17", "docker run -d nginx", "services:", "# my services: two\nx"].some(looksCompose)).toBe(false)
})

test("what is sent", () => {
  const d = { ...emptyDraft, name: " shop ", files: [...main("x"), { name: envFile, text: "A=1" }, { name: "b.env", text: "" }], values: { P: "1", Q: "" } }
  expect(requestOf(d)).toEqual({ name: "shop", file: "x", env: "A=1", files: [{ name: "b.env", text: "" }], values: { P: "1" }, profiles: null, open_ports: false, edit: false })
  expect(requestOf(d, "blog")).toMatchObject({ name: "blog", edit: true })
  expect(isEmptyDraft(emptyDraft)).toBe(true)
  expect(isEmptyDraft(d)).toBe(false)
  expect(draftOf({ name: "shop", made: "", changed: "", profiles: ["a"], open_ports: true, services: [], file: "x", env: "\n", files: [], hidden: 0, folder: "" })).toEqual({ name: "shop", files: main("x"), values: {}, profiles: ["a"], open: true })
})

describe("what changed", () => {
  const marks = (a: string, b: string) => diffOf(a, b).map((l) => ({ same: " ", gone: "-", new: "+" })[l.kind] + l.text)
  test("line by line", () => {
    expect(marks("a\nb\nc\nd\n", "a\nx\nc\nd\ne\n")).toEqual([" a", "-b", "+x", " c", " d", "+e"])
    expect(marks("", "a\nb")).toEqual(["+a", "+b"])
    expect(marks("a\na\nb", "a\nb")).toEqual([" a", "-a", " b"])
    expect(diffOf("a\nb\nc", "b\nc").at(-1)).toEqual({ kind: "same", text: "c", was: 3, now: 2 })
  })
  test("each file, with a few lines around", () => {
    const long = Array.from({ length: 30 }, (_, i) => `l${i}`)
    const other = long.map((l, i) => (i === 3 || i === 25 ? `${l}!` : l))
    const all = changesOf([...main(long.join("\n")), { name: envFile, text: "A=1" }, { name: "same", text: "s" }], [...main(other.join("\n")), { name: "same", text: "s\n" }, { name: "new", text: "n" }])
    expect(all.map((c) => [c.name, c.kind, c.hunks.length])).toEqual([[mainFile, "changed", 2], ["new", "added", 1], [envFile, "removed", 1]])
    expect(all[0].hunks[0].map((l) => l.text)).toEqual(["l1", "l2", "l3", "l3!", "l4", "l5"])
  })
  test("two long files with nothing in common are quick", () => {
    const a = Array.from({ length: 4000 }, (_, i) => `a${i}`).join("\n")
    expect(diffOf(a, a.replaceAll("a", "b"))).toHaveLength(8000)
  })
  test("values that are shown go into a text that was changed", () => {
    const shown = "A_KEY=•••\nTAG=1\nB_KEY=•••\nPEM=\"•••\n"
    const full = "A_KEY=one\nTAG=1\nB_KEY=two\nPEM=\"x\ny\"\n"
    expect(withShown(shown, shown, full)).toBe(full)
    expect(withShown("NEW=1\nA_KEY=•••\nTAG=2\nB_KEY=mine\nPEM=\"•••\n", shown, full)).toBe("NEW=1\nA_KEY=one\nTAG=2\nB_KEY=mine\nPEM=\"x\ny\"\n")
  })
})

const service = (name: string, x: Partial<PlanService> = {}): PlanService => ({ name, image: name, here: true, on: true, profiles: [], containers: [name], command: [], ports: [], mounts: [], memory: 0, cpus: 0, restart: "no", once: false, health: false, needs: [], ...x })
const plan = (x: Partial<Plan> = {}): Plan => ({ name: "shop", name_from: "file", ok: true, errors: [], refused: [], missing: [], warnings: [], variables: [], services: [service("web")], profiles: [], volumes: [], networks: [], asks_open: false, ...x })

describe("a plan", () => {
  test("in one line", () => {
    expect(planWords(plan())).toBe("1 container, no download")
    const p = plan({ services: [service("web", { here: false, containers: ["a", "b"] }), service("api", { here: false, image: "web" }), service("off", { on: false, here: false })], volumes: [{ name: "v", exists: false }] })
    expect(planWords(p)).toBe("3 containers, 1 volume, 1 image to download")
  })
  test("ports", () => {
    expect(portWords({ host: 80, container: 8080, protocol: "tcp" })).toBe("80 → 8080")
    expect(portWords({ host: 0, container: 53, protocol: "udp" })).toBe("a free port → 53/udp")
    expect(portWords({ range: "80-90", container: 80, protocol: "tcp" })).toBe("80-90 → 80")
  })
  test("another port on its line", () => {
    const at = { line: 2, port: 80, free_port: 81, text: "" }
    expect(withPort("ports:\n  - 80:80", at)).toBe("ports:\n  - 81:80")
    expect(withPort("ports:\n  - 127.0.0.1:80:80", at)).toBe("ports:\n  - 127.0.0.1:81:80")
    expect(withPort("x:\n  ports: [\"8080:80\", \"80:8080\"]", at)).toBe("x:\n  ports: [\"8080:80\", \"81:8080\"]")
    expect(withPort("- target: 80\n  published: \"80\"", at)).toBe("- target: 80\n  published: \"81\"")
    expect(withPort("ports:\n  - ${PORT}:80", at)).toBeUndefined()
  })
  test("a yes to one is a yes to the same thing only", () => {
    expect(sameThings(plan({ confirm: "a" }), plan({ confirm: "b" }))).toBe(true)
    expect(sameThings(plan(), plan({ services: [service("web", { image: "other" })] }))).toBe(false)
    expect(sameThings(plan(), plan({ ok: false }))).toBe(false)
  })
  test("a field stays for what was filled in", () => {
    const v = (name: string, set: boolean) => ({ name, set, required: true, secret: false })
    expect(toFill(plan({ variables: [v("A", true), v("B", false), v("C", true)] }), { C: "x" }).map((x) => x.name)).toEqual(["B", "C"])
  })
})

const job = (x: Partial<ComposeJob>): ComposeJob => ({ id: "j", kind: "up", project: "shop", state: "running", started: "", ended: null, cancellable: false, images: [], services: [], made: { containers: [], volumes: [], networks: [] }, notes: [], ...x })

describe("a job in words", () => {
  test("nothing is left unsaid when it fails", () => {
    expect(jobText(job({ state: "failed", error: "No image." }))).toBe("No image. Nothing was made.")
    expect(jobText(job({ kind: "edit", state: "failed", error: "No image." }))).toBe("No image. What was there before still is.")
    expect(jobText(job({ state: "cancelled", made: { containers: ["a"], volumes: [], networks: [] } }))).toBe("What was made by then is still there.")
    expect(jobText(job({ state: "trouble", error: "x", services: [{ name: "api", image: "a", state: "failed", containers: [], exit: 1, log: [] }] }))).toBe("api failed.")
    expect(madeWords(job({ made: { containers: ["a", "b"], volumes: ["v"], networks: [] } }))).toBe("2 containers, 1 volume")
  })
  test("titles", () => {
    expect(jobTitle(job({ state: "pulling" }))).toBe("Starting shop")
    expect(jobTitle(job({ kind: "update", state: "failed" }))).toBe("shop was not updated")
    expect(jobTitle(job({ state: "trouble" }))).toBe("Not all of shop works")
  })
  test("a download", () => {
    const i = { image: "a", state: "pulling" as const, done: 0, total: 0, layers_done: 0, layers: 0 }
    expect(imageWords(i)).toBe("Looking for it")
    expect(imageWords({ ...i, done: 1024 ** 2, total: 2 * 1024 ** 2 })).toBe("1 MB of 2 MB")
  })
})

describe("on a server", () => {
  test("its keys and what is read again are those of one place", () => {
    const here = composeAt("")
    const there = composeAt("harbor")
    expect(here.keys.list).toBe("/v1/docker/compose")
    expect(there.keys.project("a b")).toBe("/v1/docker/compose/projects/a%20b?at=harbor")
    expect(there.keys.job("j")).toBe("/v1/docker/compose/jobs/j?at=harbor")
    expect([here.keys.list, here.keys.project("shop"), "/v1/docker/containers", "/v1/activity"].every(here.changed)).toBe(true)
    expect([there.keys.list, there.keys.project("shop"), "/v1/docker/containers?at=harbor", "/v1/activity"].every(there.changed)).toBe(true)
    expect([here.keys.job("j"), "/v1/docker/images", there.keys.list, there.keys.project("shop")].some(here.changed)).toBe(false)
    expect([here.keys.list, here.keys.project("shop"), "/v1/docker/containers", "/v1/docker/compose?at=quay"].some(there.changed)).toBe(false)
    expect(composeAt("harbor")).toBe(there)
  })
  test("Activity reads its part of the place again", () => {
    expect(activityInvalidations({ kind: "docker-compose", link: "/docker/containers?project=notes&at=harbor" })).toEqual(["/v1/activity", "/v1/docker/compose?at=harbor", "/v1/docker/containers?at=harbor"])
    expect(activityInvalidations({ kind: "docker-run", link: "/docker/containers?run=1" })).toEqual(["/v1/activity", "/v1/docker/containers"])
  })
  test("titles say the server", () => {
    expect(jobTitle(job({ state: "starting" }), "harbor")).toBe("Starting shop on harbor")
    expect(jobTitle(job({ state: "trouble" }), "harbor")).toBe("Not all of shop on harbor works")
  })
})

test("not known is never done, and never says that nothing happened", () => {
  const j = job({ state: "unknown", error: "The connection to Docker on harbor broke.", services: [{ name: "pad", image: "a", state: "unknown", containers: [], exit: null, log: [] }] })
  expect(jobOver({ ...j, ended: "2026-12-26T10:00:00Z" })).toBe(true)
  expect(jobTitle(j, "harbor")).toBe("It is not known how shop on harbor is")
  expect(jobTitle({ ...j, kind: "remove" })).toBe("It is not known what of shop is gone")
  expect(jobText(j)).toBe("The connection to Docker on harbor broke.")
  expect(jobText(job({ kind: "remove", state: "failed", error: "It did not stop." }))).toBe("It did not stop.")
  expect(serviceWords.unknown.tone).toBe("warn")
  // While it is asked again, that is what is said.
  expect(jobText(job({ state: "starting", waits: "The connection broke. ferrybox tries again." }))).toBe("The connection broke. ferrybox tries again.")
})

test("a project made elsewhere is not ours, also when a file of its name is kept here", () => {
  const p = (name: string, containers: number) => ({ name, containers, made: "", changed: "", profiles: [], open_ports: false, services: [], files: [] })
  const list: ComposeList = { program: { ok: true }, projects: [p("notes", 2), p("depot", 0)], others: [{ name: "depot", folder: "/srv/depot", files: [] }] }
  expect([...ownOf(list).keys()]).toEqual(["notes"])
  expect(ownOf(undefined).size).toBe(0)
})

test("a new file goes behind the others, and over one of its name", () => {
  expect(withFile(main("a"), { name: "b", text: "" }).map((f) => f.name)).toEqual([mainFile, "b"])
  expect(withFile(main("a"), { name: mainFile, text: "c" })).toEqual(main("c"))
})
