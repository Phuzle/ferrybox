import { beforeEach, describe, expect, test } from "bun:test"

import * as fixtures from "../dev/fixtures/started"
import type { AWSProfile, HostStatus } from "../src/lib/api"
import type { Forward } from "../src/lib/aws-databases"
import { allNeededDone, keepSteps, keptSteps, learnt, nextStep, showsSteps, stepCommands, stepsFrom, type StepId, type StepSources } from "../src/lib/get-started"
import type { FoundKey, KeyDetail, KeyList } from "../src/lib/keys-api"
import type { PullApp } from "../src/lib/pulls"
import type { TestSchedules } from "../src/lib/restore-tests"
import type { SyncApp } from "../src/lib/sync"

const host = (more: Partial<HostStatus> = {}) => ({ name: "vps", health: { state: "up" }, ...more }) as HostStatus
const keys = (own: Partial<KeyDetail>[] = [], found: Partial<FoundKey>[] = []): KeyList => ({ keys: own.map((k) => ({ id: "k1", hosts: [], location: "store", ...k }) as KeyDetail), ssh_dir: found.map((f) => ({ Path: "/Users/you/.ssh/id_ed25519", PubPath: "/Users/you/.ssh/id_ed25519.pub", HasPrivate: true, ...f }) as FoundKey), secret_store: "keychain" })
const app = (more: Partial<SyncApp> = {}) => ({ name: "blog", disabled: false, snapshots: 0, ...more }) as SyncApp
const tested = (state?: string) => ({ apps: [{ tenant: "blog", often: "off", next: "", due: false, last: state ? { state } : null, jobs: [] }], running: null }) as unknown as TestSchedules
const nothing: StepSources = { hosts: [], keys: keys(), forwards: [], apps: [], pulls: [], tests: { apps: [], running: null }, aws: [], drafts: true }

const done = (s: StepSources, seen?: StepId[]) => stepsFrom(s, seen).filter((x) => x.done).map((x) => x.id)
const step = (s: StepSources, id: StepId) => stepsFrom(s).find((x) => x.id === id)!

describe("the steps", () => {
  test("a new user has all of them to do, the first one first", () => {
    const steps = stepsFrom(nothing)
    expect(steps.map((s) => s.id)).toEqual(["host", "key", "install", "tunnel", "backup", "test", "aws"])
    expect(done(nothing)).toEqual([])
    expect(nextStep(steps)?.id).toBe("host")
    // They wait for an earlier one, and say for which.
    expect(steps.filter((s) => !s.href).map((s) => [s.id, s.wait])).toEqual([["install", "Needs a host"], ["test", "Needs a backup"]])
    expect(steps.filter((s) => s.optional).map((s) => s.id)).toEqual(["tunnel", "aws"])
  })

  test("just started: a host, a key file and an AWS sign-in count, an app without a backup does not", () => {
    const f = fixtures.started(Date.now())
    const s: StepSources = { ...nothing, hosts: f.hosts.hosts, keys: { keys: f.keys, ssh_dir: f.sshDir, secret_store: f.secretStore }, apps: [app()], tests: tested(), aws: f.aws.status.profiles }
    expect(done(s)).toEqual(["host", "key", "aws"])
    expect(nextStep(stepsFrom(s))?.id).toBe("install")
    // A key file cannot be installed: the host's page can test it.
    expect(step(s, "install").href).toBe("/ssh/hosts/vps")
    expect(step(s, "backup").href).toBe("/sync/apps/blog")
  })

  test("a file without its private half is no key", () => {
    expect(done({ ...nothing, keys: keys([], [{ HasPrivate: false }]) })).toEqual([])
    expect(done({ ...nothing, keys: keys([], [{}]) })).toEqual(["key"])
  })

  test("a key is on a host when something proves it", () => {
    const s = { ...nothing, hosts: [host()], keys: keys([{}]) }
    expect(done(s)).toEqual(["host", "key"])
    expect(step(s, "install").href).toBe("/keys/k1")
    const on = (more: StepSources) => done({ ...s, ...more }).includes("install")
    expect(on({ keys: keys([{ hosts: ["vps"] }]) })).toBeTrue()
    expect(on({ hosts: [host({ identity_files: ["/Users/you/.ssh/ferrybox/pubkeys/k1.pub"] })], keys: keys([{ id: "k1" }]) })).toBeFalse()
    expect(on({ hosts: [host({ identity_files: ["~/.ssh/id_ed25519"] })], keys: keys([], [{}]) })).toBeTrue()
    expect(on({ hosts: [host({ login_check: { result: "ok", duration_ms: 1, checked_at: "" } })] })).toBeTrue()
    expect(on({ hosts: [host({ login_check: { result: "auth_failed", duration_ms: 1, checked_at: "" } })] })).toBeFalse()
    expect(on({ pulls: [{ host: "vps", jobs: [{ lastRun: { state: "done" } }] }] as unknown as PullApp[] })).toBeTrue()
    // host "" is this computer: no login.
    expect(on({ pulls: [{ host: "", jobs: [{ lastRun: { state: "done" } }] }] as unknown as PullApp[] })).toBeFalse()
    expect(on({ forwards: [{ host: "vps", state: "connected" }] as Forward[] })).toBeTrue()
    expect(on({ forwards: [{ host: "dev", via: "ssm", state: "connected" }] as Forward[] })).toBeFalse()
  })

  test("a backup and a test of it", () => {
    const s = { ...nothing, apps: [app({ snapshots: 2 })], tests: tested() }
    expect(done(s)).toEqual(["backup"])
    expect(step(s, "test").href).toBe("/sync/tests")
    expect(done({ ...s, tests: tested("running") })).toEqual(["backup"])
    expect(done({ ...s, tests: tested("done") })).toEqual(["backup", "test"])
    // An older daemon cannot take a backup set up in the browser.
    expect(step({ ...nothing, drafts: false }, "backup").href).toBe("/sync/apps?new=app")
    expect(step(nothing, "backup").href).toBe("/sync/new")
  })

  test("what could not be read is neither done nor to do", () => {
    expect(stepsFrom({ ...nothing, keys: undefined, tests: undefined }).map((s) => s.id)).toEqual(["host", "tunnel", "backup", "aws"])
    expect(stepsFrom({})).toEqual([])
  })

  test("a sign-in that ended goes to its page, and was done once", () => {
    const aws = [{ profile: "dev", kind: "sso", sso_session: "work", healthy: false, needs_sign_in: true }] as AWSProfile[]
    expect(done({ ...nothing, aws })).toEqual([])
    expect(step({ ...nothing, aws }, "aws").href).toBe("/aws/sso/work")
    expect(done({ ...nothing, aws }, ["aws"])).toEqual(["aws"])
    // Nothing of AWS is left: that it was there once does not count.
    expect(done(nothing, ["aws", "install"])).toEqual([])
  })
})

describe("whether they show", () => {
  const ready: StepSources = { ...nothing, hosts: [host()], keys: keys([{ hosts: ["vps"] }]), apps: [app({ snapshots: 1 })], tests: tested("done") }
  beforeEach(() => keepSteps({ seen: [] }))

  test("they go by themselves once the needed ones are done, and stay away", () => {
    const steps = stepsFrom(ready)
    expect(allNeededDone(steps)).toBeTrue()
    expect(showsSteps({ seen: [] }, steps)).toBeFalse()
    const kept = learnt({ seen: [] }, steps, true)
    expect(kept).toEqual({ mode: "done", seen: ["install"] })
    // A host that is taken out later does not bring them back.
    expect(showsSteps(kept, stepsFrom(nothing))).toBeFalse()
  })

  test("all done is not kept while something is not read", () => {
    expect(learnt({ seen: [] }, stepsFrom({ ...ready, tests: undefined }), false).mode).toBeUndefined()
    expect(learnt({ seen: [] }, [], true)).toEqual({ seen: [] })
  })

  test("the same is kept again as it is, so that nothing loops", () => {
    const kept = learnt({ seen: [] }, stepsFrom(ready), true)
    expect(learnt(kept, stepsFrom(ready), true) === kept).toBeTrue()
  })

  test("hidden stays hidden, and the command box brings them back", () => {
    const steps = stepsFrom(nothing)
    expect(showsSteps({ seen: [] }, steps)).toBeTrue()
    expect(showsSteps({ mode: "hidden", seen: [] }, steps)).toBeFalse()
    // Asked for, they show although all is done.
    expect(showsSteps({ mode: "shown", seen: [] }, stepsFrom(ready))).toBeTrue()
    expect(stepCommands()[0].label).toBe("Show Get started")
    keepSteps({ mode: "hidden", seen: ["aws"] })
    expect(keptSteps()).toEqual({ mode: "hidden", seen: ["aws"] })
  })
})
