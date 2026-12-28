// Server setup's pure parts (lib/server-setup, M4b): what a look means, what
// can be picked, the request it makes, the yes that starts it, and how a run
// and its log read.

import { describe, expect, test } from "bun:test"

import { itemLink, kindInfo, type ActivityItem } from "@/lib/activity"
import { ApiError } from "@/lib/api"
import { changeInvalidations, invalidationsFor } from "@/lib/query-events"
import type { StepLog } from "@/lib/server-setup"
import {
  askStart,
  blockedBy,
  canResume,
  canSetUp,
  choiceProblems,
  confirmStart,
  findings,
  focusStep,
  askedHostKey,
  adminPage,
  adminTunnels,
  guardLeft,
  passwordProblem,
  hasChoiceProblems,
  inputProblem,
  isLocked,
  logLines,
  loginURL,
  mergeLog,
  needNames,
  openedPorts,
  pick,
  pickedPlugins,
  planRequest,
  questions,
  runWords,
  said,
  setupPath,
  staleLook,
  startChoice,
  tunnelTo,
  verdict,
  type Choice,
  type Look,
  type Plan,
  type RunStep,
  type SetupRun,
} from "@/lib/server-setup"
import { plugins as all } from "../dev/setup-plugins"

const look = (over: Partial<Look> = {}): Look => ({
  at: "2026-12-25T10:00:00Z",
  os: {
    id: "ubuntu",
    version: "24.04",
    name: "Ubuntu 24.04.3 LTS",
    supported: true,
    why: "",
  },
  arch: "x86_64",
  user: "root",
  root: true,
  sudo: "none",
  new: true,
  reasons: ["root is the only login user"],
  ssh: { ports: [22], root_login: "yes", password_login: true },
  firewall: "none",
  docker: false,
  swap_mb: 0,
  hostname: "vps",
  timezone: "Etc/UTC",
  reboot_needed: false,
  applied: [],
  steps: {},
  ...over,
})
const sudoer = { user: "deploy", root: false, sudo: "free" } as const
const keys = [{ name: "laptop" }, { name: "deploy" }]
const ids = (c: Choice) => pickedPlugins(all, c).map((p) => p.id)
const start = (l = look()) => startChoice(all, l, keys, "deploy")
const by = (id: string) => all.find((p) => p.id === id)!

describe("what a look says", () => {
  test("each kind of server", () => {
    expect(verdict(look()).id).toBe("new")
    expect(verdict(look({ new: false })).id).toBe("used")
    expect(
      verdict(
        look({
          applied: [
            { id: "updates", version: "1", at: "2026-12-01T00:00:00Z" },
          ],
        })
      ).id
    ).toBe("ready")
    const old = verdict(
      look({
        os: {
          id: "centos",
          version: "7",
          name: "CentOS 7",
          supported: false,
          why: "",
        },
      })
    )
    expect([old.id, old.stop]).toEqual(["unsupported", true])
    expect(old.why).toContain("CentOS 7")
  })
  test("sudo that wants a password stops it, whatever else was found", () => {
    const v = verdict(look({ user: "me", root: false, sudo: "password" }))
    expect([v.id, v.stop]).toEqual(["sudo", true])
    expect(v.title).toBe("sudo asks me for a password")
    expect(verdict(look({ ...sudoer })).stop).toBeFalse()
  })
  test("sshd settings that could not be read are not called on or off", () => {
    const f = findings(
      look({ ssh: { ports: [22], root_login: "", password_login: false } })
    )
    for (const label of ["Root login", "Password login"])
      expect(f.find((x) => x.label === label)?.value).toBe("Not known")
  })
  test("a server that cannot be set up is promised nothing", () => {
    const f = findings(
      look({
        os: {
          id: "centos",
          version: "7",
          name: "CentOS 7",
          supported: false,
          why: "",
        },
      })
    )
    expect(f.some((x) => x.note?.includes("setup"))).toBeFalse()
  })
  test("a run after the look makes it old", () => {
    const run = {
      id: "r",
      host: "vps",
      state: "done",
      guard_seconds: 90,
      stopping: false,
      started: "2026-12-25T10:05:00Z",
      ended: "2026-12-25T10:09:00Z",
      steps: [],
    } satisfies SetupRun
    expect(staleLook({ look: look(), runs: [run] })).toBeTrue()
    expect(
      staleLook({ look: look({ at: "2026-12-25T10:10:00Z" }), runs: [run] })
    ).toBeFalse()
    expect(staleLook({ look: null, runs: [run] })).toBeFalse()
  })
  test("not for git hosts", () => {
    expect(canSetUp({ user: "git", hostname: "github.com" })).toBeFalse()
    expect(canSetUp({ user: "root", hostname: "203.0.113.4" })).toBeTrue()
  })
})

describe("choosing", () => {
  test("starts with the base steps and the host's key, nothing optional", () => {
    const c = start()
    expect(ids(c)).toEqual([
      "updates",
      "user",
      "firewall",
      "sshd",
      "auto-updates",
    ])
    expect(c.key).toBe("deploy")
    expect(c.inputs.user.name).toBe("deploy")
  })
  test("what is done is not picked and cannot be", () => {
    const l = look({
      ...sudoer,
      steps: {
        updates: "todo",
        user: "done",
        firewall: "done",
        sshd: "done",
        "auto-updates": "done",
        hostname: "done",
      },
    })
    const c = start(l)
    expect(ids(c)).toEqual(["updates"])
    expect(isLocked(l, by("firewall"))).toBeTrue()
    expect(ids(pick(all, l, c, "firewall", true))).toEqual(["updates"])
    // Another host name is another matter.
    expect(isLocked(l, by("hostname"))).toBeFalse()
  })
  test("root's login only goes off with another user to log in as", () => {
    const l = look()
    const c = pick(all, l, start(l), "user", false)
    expect(ids(c)).toEqual(["updates", "firewall", "auto-updates"])
    expect(ids(pick(all, l, c, "sshd", true))).toContain("user")
    // A user with sudo is there already.
    const own = look({ ...sudoer })
    expect(ids(pick(all, own, start(own), "user", false))).toContain("sshd")
  })
  test("a step brings what it needs, and goes with it", () => {
    const l = look()
    expect(needNames(all, l, by("traefik"))).toEqual(["Docker"])
    const c = pick(all, l, start(l), "traefik", true)
    expect(ids(c)).toContain("docker")
    const less = pick(all, l, c, "docker", false)
    expect(ids(less)).not.toContain("traefik")
    // Docker is there: nothing to bring.
    expect(
      needNames(all, look({ steps: { docker: "done" } }), by("traefik"))
    ).toEqual([])
  })
  test("conflicts say with what, from both sides", () => {
    const l = look()
    const c = pick(all, l, start(l), "caddy", true)
    expect(blockedBy(all, l, c, by("traefik"))).toBe(
      "Does not work with Caddy, which you picked"
    )
    expect(ids(pick(all, l, c, "traefik", true))).not.toContain("traefik")
    const has = look({ steps: { traefik: "done" } })
    expect(blockedBy(all, has, start(has), by("caddy"))).toBe(
      "Does not work with Traefik, which is on this server"
    )
  })
  test("a server that is too small says so before a plan", () => {
    const l = look({ blocked: { dokploy: "Needs 2 GB of memory" } })
    expect(blockedBy(all, l, start(l), by("dokploy"))).toBe(
      "Needs 2 GB of memory"
    )
    expect(blockedBy(all, l, start(l), by("coolify"))).toBeUndefined()
    const there = look({ ...l, steps: { dokploy: "done" } })
    expect(blockedBy(all, there, start(there), by("dokploy"))).toBeUndefined()
    const c = pick(all, look(), start(), "dokploy", true)
    expect(ids(c)).toContain("docker")
    expect(blockedBy(all, look(), c, by("coolify"))).toContain("Dokploy")
  })
  test("another firewall is left alone, and another system refused", () => {
    const l = look({ firewall: "firewalld" })
    expect(blockedBy(all, l, start(l), by("firewall"))).toContain("firewalld")
    expect(ids(start(l))).not.toContain("firewall")
    const only = { ...by("docker"), os: ["debian"] }
    expect(blockedBy(all, look(), start(), only)).toBe(
      "Not for Ubuntu 24.04.3 LTS"
    )
  })
  test("ports are told once, tcp without saying so", () => {
    expect(openedPorts([by("caddy"), by("traefik"), by("tailscale")])).toEqual([
      "80",
      "443",
      "41641/udp",
    ])
  })
})

describe("what was filled in", () => {
  const user = questions(by("user"))[0]
  test("the public key is not asked for: the picked key gives it", () => {
    expect(questions(by("user")).map((i) => i.id)).toEqual(["name"])
  })
  test("user names", () => {
    for (const ok of ["deploy", "a", "a-b_1", "a".repeat(31)])
      expect(inputProblem("user", user, ok)).toBeUndefined()
    for (const bad of [
      "",
      "root",
      "Deploy",
      "_app",
      "-a",
      "a".repeat(32),
      "1st",
      "a b",
      "a;reboot",
      "a\nb",
    ])
      expect(inputProblem("user", user, bad)).toBeDefined()
  })
  test("hosts, emails, selects", () => {
    const [domain, email] = questions(by("caddy"))
    expect(inputProblem("caddy", domain, "")).toBeUndefined()
    expect(inputProblem("caddy", domain, "app.example.com")).toBeUndefined()
    expect(
      inputProblem("caddy", domain, "https://app.example.com")
    ).toBeDefined()
    expect(inputProblem("caddy", email, "me@example")).toBeDefined()
    expect(inputProblem("swap", questions(by("swap"))[0], "3G")).toBeDefined()
  })
  test("only picked steps are checked, and a user needs a key", () => {
    const c = { ...start(), key: "gone" }
    const p = choiceProblems(all, c, keys)
    expect(p.key).toBeDefined()
    expect(p.inputs).toEqual({})
    const t = choiceProblems(
      all,
      pick(all, look(), start(), "timezone", true),
      keys
    )
    expect(Object.keys(t.inputs)).toEqual(["timezone.timezone"])
    expect(
      choiceProblems(all, { picked: {}, inputs: {} }, keys).none
    ).toBeDefined()
    expect(hasChoiceProblems(choiceProblems(all, start(), keys))).toBeFalse()
  })
  test("the request: in order, trimmed, without empty answers", () => {
    let c = pick(all, look(), start(), "caddy", true)
    c = {
      ...c,
      inputs: {
        ...c.inputs,
        user: { name: " deploy " },
        caddy: { domain: "app.example.com", email: " " },
      },
    }
    const r = planRequest(all, c)
    expect(r.steps.map((s) => s.id)).toEqual([
      "updates",
      "user",
      "firewall",
      "sshd",
      "auto-updates",
      "caddy",
    ])
    expect(r.steps[1].inputs).toEqual({ name: "deploy" })
    expect(r.steps[5].inputs).toEqual({ domain: "app.example.com" })
    expect(r.key).toBe("deploy")
    // No new user, no key.
    expect(
      planRequest(all, pick(all, look(), start(), "user", false)).key
    ).toBeUndefined()
  })
})

describe("the yes that starts it", () => {
  const plan = (hash: string): Plan => ({
    hash,
    host: "vps",
    steps: [],
    guard_seconds: 90,
    warnings: [],
    problems: [],
  })
  const run: SetupRun = {
    id: "r1",
    host: "vps",
    state: "running",
    guard_seconds: 90,
    stopping: false,
    started: "2026-12-25T10:00:00Z",
    steps: [],
  }
  const ask = (hash: string, confirm = `t-${hash}`, code?: string) =>
    new ApiError(409, "confirm", {
      error: "confirm",
      code,
      confirm,
      expires: "2026-12-25T10:05:00Z",
      plan: plan(hash),
    })
  const stale = (hash: string, confirm: string) =>
    ask(hash, confirm, "confirm_stale")
  // daemon answers with each of these in turn and keeps what it was sent.
  const daemon = (...answers: (SetupRun | Error)[]) => {
    const sent: (string | undefined)[] = []
    const passwords: (string | undefined)[] = []
    const post = (confirm?: string, password?: string) => {
      sent.push(confirm)
      passwords.push(password)
      const a = answers.shift()!
      return a instanceof Error ? Promise.reject(a) : Promise.resolve(a)
    }
    return { sent, passwords, post }
  }

  const first = (confirm: string) => ({
    confirm,
    expires: "",
    plan: plan("a"),
  })

  test("asked first, then started with the token", async () => {
    const d = daemon(ask("a"), run)
    const first = await askStart(d.post, "a")
    if (first.is !== "asked") throw new Error("it started without a yes")
    expect(first.changed).toBeFalse()
    expect(await confirmStart(d.post, first.ask, "pw")).toEqual({
      is: "started",
      run,
    })
    expect(d.sent).toEqual([undefined, "t-a"])
    // Only the yes carries the password.
    expect(d.passwords).toEqual([undefined, "pw"])
  })
  test("a plan that is not the one on screen is not started", async () => {
    const r = await askStart(daemon(ask("b")).post, "a")
    expect(r.is === "asked" && r.changed && r.ask.plan.hash).toBe("b")
  })
  test("a plan that changed while the question was open is asked for again", async () => {
    const d = daemon(stale("b", "t-b"))
    const r = await confirmStart(d.post, first("t-a"), "pw")
    expect(r.is === "asked" && r.changed).toBeTrue()
    expect(d.sent).toEqual(["t-a"])
  })
  test("a token that ran out brings a new question, never a start", async () => {
    const d = daemon(stale("a", "t-2"))
    const r = await confirmStart(d.post, first("t-1"), "pw")
    expect(r.is === "asked" && !r.changed && r.ask.confirm).toBe("t-2")
    expect(d.sent).toEqual(["t-1"])
  })
  test("a plan that cannot start any more is shown, with no token to say yes to", async () => {
    const no = {
      ...plan("a"),
      problems: ["a setup of this server is running already"],
    }
    const e = () => new ApiError(409, "it cannot start", { plan: no })
    for (const r of [
      await askStart(daemon(e()).post, "a"),
      await confirmStart(daemon(e()).post, first("t"), "pw"),
    ])
      expect(r.is === "asked" && r.changed && r.ask.plan).toEqual(no)
  })
  test("a wrong password is told at its field, and the token stays good", async () => {
    const wrong = new ApiError(403, "wrong password", {
      code: "password_wrong",
    })
    const d = daemon(wrong, run)
    await expect(confirmStart(d.post, first("t"), "x")).rejects.toThrow("wrong")
    await confirmStart(d.post, first("t"), "pw")
    expect(d.sent).toEqual(["t", "t"])
    expect(passwordProblem(wrong)?.text).toContain("not the dashboard password")
    expect(
      passwordProblem(new ApiError(403, "", { code: "password_not_set" }))
        ?.command
    ).toBe("password")
    const wait = (s?: number) =>
      passwordProblem(new ApiError(429, "", { code: "password_wait" }, s))?.text
    expect(wait()).toContain("in a minute")
    expect(wait(60)).toContain("in a minute")
    expect(wait(150)).toContain("in 3 minutes")
    // Any other failure is not about the password.
    expect(passwordProblem(new ApiError(403, "no", {}))).toBeUndefined()
    expect(passwordProblem(stale("a", "t"))).toBeUndefined()
  })
  test("any other refusal is told", async () => {
    await expect(
      askStart(
        daemon(new ApiError(409, "a setup of vps runs already", {})).post,
        "a"
      )
    ).rejects.toThrow("runs already")
    await expect(
      confirmStart(
        daemon(new ApiError(502, "no answer", {})).post,
        first("t"),
        "pw"
      )
    ).rejects.toThrow("no answer")
  })
})

describe("a run", () => {
  const step = (
    id: string,
    state: RunStep["state"],
    over: Partial<RunStep> = {}
  ): RunStep => ({
    id,
    name: by(id).name,
    state,
    guarded: by(id).guarded,
    ...over,
  })
  const run = (state: SetupRun["state"], ...steps: RunStep[]): SetupRun => ({
    id: "r",
    host: "vps",
    state,
    guard_seconds: 90,
    stopping: false,
    started: "2026-12-25T10:00:00Z",
    steps,
  })

  test("the step to look at", () => {
    expect(
      focusStep(
        run(
          "running",
          step("updates", "done"),
          step("user", "running"),
          step("sshd", "waiting")
        )
      )?.id
    ).toBe("user")
    expect(
      focusStep(
        run(
          "failed",
          step("updates", "done"),
          step("firewall", "put_back"),
          step("sshd", "waiting")
        )
      )?.id
    ).toBe("firewall")
    expect(
      focusStep(
        run("cancelled", step("updates", "done"), step("user", "waiting"))
      )?.id
    ).toBe("updates")
    expect(focusStep(run("running", step("updates", "waiting")))?.id).toBe(
      "updates"
    )
  })
  test("every end that is not good says what to do next", () => {
    const ends = [
      run(
        "failed",
        step("docker", "failed", { detail: "install.sh ended with 100" })
      ),
      run("failed", step("sshd", "put_back")),
      run("unknown", step("firewall", "unknown")),
      run("unknown", step("docker", "unknown")),
      run("interrupted", step("updates", "running")),
      run("cancelled", step("updates", "done"), step("user", "waiting")),
    ]
    for (const r of ends) {
      expect(runWords(r).next).toBeDefined()
      expect(canResume(r)).toBeTrue()
    }
    expect(runWords(ends[0]).what).toBe("install.sh ended with 100")
    expect(runWords(ends[1]).title).toContain("put its old settings back")
    expect(runWords({ ...ends[2], guard_seconds: 45 }).next).toContain(
      "within 45 seconds"
    )
    expect(runWords(ends[3]).next).not.toContain("90 seconds")
    expect(canResume(run("done"))).toBeFalse()
    expect(canResume(run("running"))).toBeFalse()
  })
  test("a login that failed before the first step blames no step", () => {
    const w = runWords({
      ...run("failed", step("updates", "waiting")),
      error: "ferrybox could not log in, so nothing was changed: timed out",
    })
    expect(w.title).toBe("The setup of vps failed")
    expect(w.what).toContain("could not log in")
  })
  test("ssh's question about a new key is for a terminal, a changed key is not", () => {
    expect(
      askedHostKey(
        "Ferrybox could not look at vps: Host key verification failed."
      )
    ).toBeTrue()
    for (const no of [
      undefined,
      "",
      "Permission denied (publickey).",
      "the host key of vps has CHANGED; ferrybox stopped. Host key verification failed.",
      "No ED25519 host key is known for vps and you have requested strict checking.\nHost key verification failed.",
    ])
      expect(askedHostKey(no)).toBeFalse()
  })
  test("a stop that was asked for shows, and what comes of it", () => {
    const w = runWords({
      ...run("running", step("updates", "done"), step("user", "running")),
      stopping: true,
    })
    expect(w.what).toBe(`Stopping after ${by("user").name}`)
    expect(w.next).toContain("resume later")
  })
  test("a run that waits for a step it lost touch in says so", () => {
    const w = runWords(
      run("running", step("updates", "done"), step("firewall", "unknown"))
    )
    expect(w.tone).toBe("warn")
    expect(w.what).toContain(by("firewall").name)
  })
  test("how long the server may still put a step back", () => {
    const at = Date.parse("2026-12-25T10:00:00Z")
    const s = { ended: "2026-12-25T10:00:00Z" }
    expect(guardLeft(s, 90, at + 30_000)).toBe(60)
    expect(guardLeft(s, 90, at + 91_000)).toBe(0)
    expect(guardLeft({}, 90, at)).toBe(0)
  })
  test("a sign-in link is only an https address", () => {
    const of = (login_url: string) => loginURL({ facts: { login_url } })
    expect(of("https://login.tailscale.com/a/1")).toBe(
      "https://login.tailscale.com/a/1"
    )
    for (const bad of [
      "http://login.tailscale.com",
      "javascript:alert(1)",
      "https://a:b@evil.example",
      "",
      "x",
    ])
      expect(of(bad)).toBeUndefined()
    expect(loginURL({})).toBeUndefined()
  })
  test("an admin page is only plain ports of a step that is done", () => {
    const page = (ports: string, how = "tunnel", state = "done") =>
      adminPage({
        state: state as RunStep["state"],
        facts: { admin_ports: ports, admin_page: how },
      })
    expect(page("8000,6001,6002")).toEqual({
      ports: [8000, 6001, 6002],
      open: false,
    })
    expect(page("3000", "public")?.open).toBeTrue()
    for (const bad of ["", "3000;reboot", "3000,", "x", "1,2,3,4,5,6"])
      expect(page(bad)).toBeUndefined()
    expect(page("3000", "tunnel", "failed")).toBeUndefined()
    expect(adminPage({ state: "done", facts: null })).toBeUndefined()
    expect(adminTunnels("vps", page("8000,6001")!)).toBe(
      "ferrybox forwards add vps -L 8000:localhost:8000\nferrybox forwards add vps -L 6001:localhost:6001"
    )
  })
  test("a tunnel to the page is one on the same port, from here", () => {
    const f = {
      id: 1,
      host: "vps",
      kind: "L",
      bindPort: 3000,
      targetHost: "localhost",
      targetPort: 3000,
      enabled: true,
      created: "",
      state: "connected",
      retries: 0,
    } as const
    expect(tunnelTo([f], "vps", 3000)?.id).toBe(1)
    expect(tunnelTo([f], "vps", 8000)).toBeUndefined()
    expect(tunnelTo([f], "web", 3000)).toBeUndefined()
    expect(
      tunnelTo([{ ...f, targetHost: "10.0.0.5" }], "vps", 3000)
    ).toBeUndefined()
    expect(tunnelTo(undefined, "vps", 3000)).toBeUndefined()
  })
  test("messages read as sentences, file names stay", () => {
    expect(said("the connection dropped")).toBe("The connection dropped")
    expect(said("install.sh ended with 100")).toBe("install.sh ended with 100")
    expect(said("www-data is a system user")).toBe("www-data is a system user")
  })
})

test("the daemon's changes reach what they are about", () => {
  expect(invalidationsFor("setup.done")).toContain("/v1/hosts")
  expect(changeInvalidations({ kind: "setup.look" })).toEqual(["/v1/hosts"])
  expect(changeInvalidations({ kind: "setup.step" })).toEqual([
    "/v1/setup-runs",
    "/v1/activity",
  ])
  for (const kind of ["setup.run", "setup.runs"])
    expect(changeInvalidations({ kind })).toEqual([
      "/v1/hosts",
      "/v1/setup-runs",
      "/v1/activity",
    ])
})

describe("the log", () => {
  test("parts are added by the daemon's offset", () => {
    let l: StepLog = mergeLog(undefined, { text: "é1\n", next: 4, done: false })
    l = mergeLog(l, { text: "2\n", next: 6, done: true })
    expect(l).toEqual({ text: "é1\n2\n", next: 6, done: true })
  })
  test("a step that runs again goes on in its log", () => {
    expect(
      mergeLog(
        { text: "no\n", next: 3, done: true },
        { text: "yes\n", next: 7, done: false }
      )
    ).toEqual({ text: "no\nyes\n", next: 7, done: false })
  })
  test("reads as a terminal leaves it", () => {
    expect(logLines("\x1b[32mok\x1b[0m\r\n10%\r60%\r100%\n").lines).toEqual([
      "ok",
      "100%",
    ])
    expect(logLines("").lines).toEqual([])
    expect(logLines("a\nb\nc\n", 2)).toEqual({ lines: ["b", "c"], cut: 1 })
  })
})

test("addresses and Activity", () => {
  expect(setupPath("vps")).toBe("/ssh/hosts/vps/setup")
  expect(setupPath("vps", { run: "r1" })).toBe("/ssh/hosts/vps/setup?run=r1")
  expect(kindInfo("server-setup").label).toBe("Server setup")
  const item = {
    id: "server-setup:r1",
    kind: "server-setup",
    ref: "vps",
    title: "Set up vps",
    state: "running",
    started: "",
    updated: "",
    actions: [],
  } as unknown as ActivityItem
  expect(itemLink(item)).toBe("/ssh/hosts/vps/setup")
  expect(itemLink({ ...item, link: "/ssh/hosts/vps/setup?run=r1" })).toBe(
    "/ssh/hosts/vps/setup?run=r1"
  )
})
