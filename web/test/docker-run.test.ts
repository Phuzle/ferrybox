import { describe, expect, test } from "bun:test"

import { images, containers, machine } from "../dev/fixtures/docker"
import { GB } from "../src/lib/docker"
import { readRunCommand, writeRunCommand, type RunCommand } from "../src/lib/docker-run-command"
import { emptyDraft, fill, fromCommand, fromContainer, limitsFor, nameFor, networksOf, notesOf, onNetwork, problemsOf, requestOf, specOf, takenBy, volumesOf, volumeUsers, withoutSecrets, type Draft, type Here } from "../src/lib/docker-run-draft"

const all = containers(Date.now())
const here: Here = { containers: all, machine, images: images(Date.now()), setups: new Map(all.map((c) => [c.name, c.setup])), home: "/Users/me" }
const draft = (x: Partial<Draft>) => fill({ ...emptyDraft, ...x }, x.image ?? "", here)
const pasted = (text: string) => {
  const c = readRunCommand(text) as RunCommand
  return fill(fromCommand(c, here), c.spec.image, here)
}
const texts = (d: Draft) => Object.values(problemsOf(fill(d, d.image, here), here)).map((p) => p.text)

describe("what is sent", () => {
  test("has every field the daemon knows, and no other", () => {
    expect(Object.keys(requestOf(draft({ image: "nginx" }), here)).sort()).toEqual(["command", "cpus", "env", "image", "memory", "mounts", "name", "network", "ports", "restart", "temporary"])
  })
  test("is what the form says", () => {
    const d = draft({
      image: "postgres:17",
      ports: [{ id: "a", host: "5440", inside: "5432" }, { id: "b", host: "5441", inside: "53/udp" }, { id: "c", host: "", inside: "" }],
      env: [{ id: "d", name: "A", value: "1=2" }, { id: "e", name: "EMPTY", value: "" }, { id: "f", name: "LATER", value: "", missing: true }, { id: "g", name: "", value: "" }],
      mounts: [{ id: "h", volume: true, from: "data", to: "/data/", readOnly: false }, { id: "i", volume: false, from: "~/x", to: "/x", readOnly: true }],
      memory: "0.5",
      cpus: "",
      restart: "on-failure",
      tries: 3,
      temporary: true,
      command: `sh -c "echo 'a b'"`,
    })
    expect(requestOf(d, here)).toEqual({
      image: "postgres:17",
      name: "postgres",
      ports: [{ host: 5440, container: 5432, protocol: "tcp", open: false }, { host: 5441, container: 53, protocol: "udp", open: false }],
      env: { A: "1=2", EMPTY: "" },
      mounts: [{ volume: "data", target: "/data" }, { folder: "/Users/me/x", target: "/x", read_only: true }],
      memory: GB / 2,
      cpus: 0,
      restart: "on-failure:3",
      temporary: true,
      command: ["sh", "-c", "echo 'a b'"],
      network: "",
    })
  })
  test("a pasted command keeps its open ports open, and only those", () => {
    expect(requestOf(pasted("docker run -p 0.0.0.0:81:80 nginx"), here).ports).toEqual([{ host: 81, container: 80, protocol: "tcp", open: true }])
    expect(requestOf(pasted("docker run -p 81:80 nginx"), here).ports[0].open).toBe(false)
  })
})

describe("filling in", () => {
  test("a local image brings its ports, one that is not here does not", () => {
    expect(draft({ image: "nginx:alpine" }).ports.map((p) => [p.host, p.inside])).toEqual([["8080", "80"]])
    expect(draft({ image: "nginx" }).ports).toEqual([])
  })
  test("memory follows what the same image used here", () => {
    expect(limitsFor("mongo:8", here)).toMatchObject({ memory: 2 * GB, cpus: 2 })
    expect(limitsFor("mongo:9", here).memory).toBe(2 * GB)
    expect(limitsFor("caddy", here).memory).toBe(GB)
  })
  test("a volume without a name gets one", () => {
    const c = readRunCommand("docker run --name db -v /var/lib/data postgres:17") as RunCommand
    expect(requestOf(fill(fromCommand(c, here), "postgres:17", here), here).mounts).toEqual([{ volume: "db-data", target: "/var/lib/data" }])
    expect(notesOf(c)).toContain("A volume without a name got one, so that you find it again.")
  })
  test("another like one gets a name, ports and volumes of its own", () => {
    const like = all.find((c) => c.name === "shop-postgres")!
    const d = fill(fromContainer(like, like.setup, here), like.image, here)
    const r = requestOf(d, here)
    expect(r).toMatchObject({ name: "shop-postgres-2", network: "shop_default", mounts: [{ volume: "shop_postgres-2", target: "/var/lib/postgresql/data" }] })
    expect(r.ports).toEqual([{ host: 5433, container: 5432, protocol: "tcp", open: false }])
    // A hidden value is asked for, not sent as empty.
    expect(d.env.find((e) => e.name === "POSTGRES_PASSWORD")).toMatchObject({ value: "", missing: true })
    expect(r.env).toEqual({ POSTGRES_USER: "shop", PGDATA: "/var/lib/postgresql/data" })
    expect(problemsOf(d, here)).toEqual({})
  })
  test("a name is not used twice", () => {
    expect([nameFor("axllent/mailpit:v1.27", here), nameFor("ghcr.io/me/app@sha256:" + "a".repeat(64), here), nameFor("", here)]).toEqual(["mailpit-2", "app", "container"])
  })
  test("networks and volumes are those of the containers", () => {
    expect(networksOf(here)).toEqual(["analytics_default", "docs_default", "media_default", "shop_default"])
    expect(onNetwork("media_default", here)).toEqual(["media-minio"])
    expect(volumesOf(here)).toEqual(["analytics_clickhouse", "shop_postgres", "shop_redis"])
    expect(volumeUsers("shop_redis", here)).toEqual(["shop-redis"])
    expect([takenBy("5432", false, here), takenBy("5432", true, here), takenBy("1", false, here)]).toEqual(["shop-postgres", undefined, undefined])
  })
})

describe("what is wrong", () => {
  test("is said for each field", () => {
    expect(texts({ ...emptyDraft })).toEqual(["Which image should it run?"])
    expect(texts({ ...emptyDraft, image: "Postgres" })).toEqual(["Image names have only small letters"])
    expect(texts({ ...emptyDraft, image: "x", name: "mailpit" })).toEqual(["There is a container named mailpit already"])
    expect(texts({ ...emptyDraft, image: "x", memory: "99", cpus: "7" })).toEqual(["Between 0.01 and 16 GB", "Between 0.01 and 6"])
    expect(texts({ ...emptyDraft, image: "x", command: "'open" })).toEqual(["A quote is never closed"])
    expect(texts({ ...emptyDraft, image: "x", network: "none", ports: [{ id: "a", host: "80", inside: "80" }] })).toEqual(["Without a network it can't have ports"])
  })
  test("a folder needs its whole path, and ~ a known home", () => {
    const d: Draft = { ...emptyDraft, image: "x", mounts: [{ id: "a", volume: false, from: "~/x", to: "/x", readOnly: false }] }
    expect(texts(d)).toEqual([])
    expect(Object.values(problemsOf(fill(d, "x", here), { ...here, home: undefined })).map((p) => p.text)).toEqual(["Write the whole path, from /"])
    expect(texts({ ...d, mounts: [{ ...d.mounts[0], from: "x" }] })).toEqual(["Write the whole path, from / or ~/"])
  })
})

test("a copied command leaves out the values of secrets", () => {
  const { spec, left } = withoutSecrets(specOf(draft({ image: "postgres:17", env: [{ id: "a", name: "POSTGRES_PASSWORD", value: "geheim" }, { id: "b", name: "TZ", value: "UTC" }] }), here))
  expect(left).toEqual(["POSTGRES_PASSWORD"])
  expect(writeRunCommand(spec)).not.toContain("geheim")
  expect(writeRunCommand(spec)).toContain("TZ=UTC")
})
