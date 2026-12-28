// The mock's server setup (M4b): the plugins, looks, plans and runs of
// internal/serversetup. What happens to a host follows from its name:
//
//	vps1            a new Ubuntu server; the run works
//	web-live        set up a while ago, wants a restart
//	old-centos      not supported
//	shared-box      sudo asks for a password
//	guarded         the new login fails: the firewall or sshd is put back
//	flaky           the run ends unknown at the guarded step
//	far-away        the connection drops in the middle; resume picks it up
//	busybox         in use, with firewalld and Docker
//	mine            in the user's own ssh config: its lines are shown
//	changing        its plan is another one once the user said yes
//	late-yes        the first yes comes too late: it is asked for again
//	new-key         ssh asks about its key, which only a terminal answers: the
//	                first look and the first run end without an answer
//
// The dashboard password is anything but "wrong"; five wrong ones in a minute
// make it wait, as at sign-in. "unset" acts as if there were none.
//
// A host that is down cannot be looked at. "badapt" fails at its first
// addon, or at the updates when there is none.

import type { ActivityItem } from "../src/lib/activity"
import type { HostsResponse, HostStatus } from "../src/lib/api"
import type { KeyDetail, Prompt } from "../src/lib/keys-api"
import type {
  HostSetup,
  Look,
  Plan,
  PlanRequest,
  Plugin,
  RunStep,
  SetupRun,
} from "../src/lib/server-setup"
import { hashOf, plugins } from "./setup-plugins"
import { iso, type Fixture } from "./fixtures/types"

export type MockSetups = Record<string, HostSetup>
type SetupState = Pick<Fixture, "status"> & {
  name: string
  keys: KeyDetail[]
  hosts: HostsResponse
  prompts: Prompt[]
  setups?: MockSetups
}
type SetupCtx = {
  s: SetupState
  p: Record<string, string>
  url: URL
  body: <T>() => Promise<T>
  // confirm is undefined once the token of ask's 409 came back. stale is the
  // code of a second ask: the token was no good (refuse: treat it so).
  confirm: (
    target: string,
    ask: (
      confirm: string,
      expires: string,
      stale?: "confirm_stale"
    ) => Response,
    refuse?: boolean
  ) => Response | undefined
  tell: Tell
}
// Tell is what the rest of ferrybox hears: a live change, a notification.
type Tell = {
  changed: (kind: string) => void
  notify: (n: {
    kind: "setup.failed" | "setup.done"
    severity: "error" | "success"
    title: string
    body?: string
    link: string
    key: string
  }) => void
}
type SetupRoute = {
  method: string
  pattern: string
  handle: (c: SetupCtx) => Response | Promise<Response>
}

const json = (status: number, body: unknown) =>
  new Response(JSON.stringify(body), {
    status,
    headers: {
      "Content-Type": "application/json",
      "Cache-Control": "no-store",
    },
  })
const fail = (status: number, error: string) => json(status, { error })
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))
const id = () => crypto.randomUUID().replaceAll("-", "").slice(0, 12)

const setupOf = (s: SetupState, host: string): HostSetup =>
  ((s.setups ??= {})[host] ??= { look: null, runs: [] })
const allRuns = (s: SetupState) =>
  Object.values(s.setups ?? {}).flatMap((x) => x.runs ?? [])
const findRun = (s: SetupState, rid: string) =>
  allRuns(s).find((r) => r.id === rid)
const hostOf = (s: SetupState, name: string) =>
  s.hosts.hosts.find((h) => h.name === name && !h.shadowed)

const newLook = (over: Partial<Look> = {}): Look => ({
  at: iso(Date.now()),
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
  reasons: [
    "root is the only login user",
    "passwords can log in",
    "there is no firewall",
  ],
  ssh: { ports: [22], root_login: "yes", password_login: true },
  firewall: "none",
  docker: false,
  swap_mb: 0,
  memory_mb: 3819,
  disk_free_mb: 35_400,
  hostname: "ubuntu-4gb-fsn1-2",
  timezone: "Etc/UTC",
  reboot_needed: false,
  applied: [],
  steps: Object.fromEntries(plugins.map((p) => [p.id, "todo" as const])),
  blocked: {},
  ...over,
})

// lookFor is what a look finds, given what has run there since.
export function lookFor(
  h: Pick<HostStatus, "name" | "user">,
  now = Date.now()
): Look {
  const at = iso(now)
  if (h.name === "old-centos")
    return newLook({
      at,
      os: {
        id: "centos",
        version: "7",
        name: "CentOS Linux 7 (Core)",
        supported: false,
        why: "it runs CentOS 7. ferrybox sets up Ubuntu 22.04, 24.04 and 26.04, and Debian 12 and 13.",
      },
      new: false,
      reasons: [],
      firewall: "firewalld",
      hostname: "legacy01",
      steps: {},
    })
  if (h.name === "shared-box")
    return newLook({
      at,
      user: h.user,
      root: false,
      sudo: "password",
      new: false,
      reasons: [],
      os: {
        id: "debian",
        version: "12",
        name: "Debian GNU/Linux 12 (bookworm)",
        supported: true,
        why: "",
      },
      ssh: { ports: [22], root_login: "no", password_login: true },
      hostname: "shared-box",
      swap_mb: 2048,
    })
  if (h.name === "busybox")
    return newLook({
      at,
      user: h.user,
      root: false,
      sudo: "free",
      new: false,
      reasons: [],
      ssh: {
        ports: [22, 2222],
        root_login: "prohibit-password",
        password_login: false,
      },
      firewall: "firewalld",
      docker: true,
      swap_mb: 4096,
      hostname: "busybox",
      timezone: "Europe/Berlin",
      steps: {
        ...newLook().steps,
        user: "done",
        docker: "done",
        updates: "todo",
        swap: "done",
      },
    })
  if (h.name === "web-live") {
    const ids = [
      "updates",
      "user",
      "firewall",
      "sshd",
      "auto-updates",
      "docker",
    ]
    const when = iso(now - 23 * 86_400_000)
    return newLook({
      at,
      user: h.user,
      root: false,
      sudo: "free",
      new: false,
      reasons: [],
      ssh: { ports: [22], root_login: "no", password_login: false },
      firewall: "ufw",
      docker: true,
      swap_mb: 2048,
      hostname: "web-live",
      timezone: "Asia/Kolkata",
      reboot_needed: true,
      applied: ids.map((x) => ({ id: x, version: "1", at: when })),
      steps: {
        ...newLook().steps,
        ...Object.fromEntries(ids.map((x) => [x, "done"])),
      },
    })
  }
  // Too small for the two big addons, and a web server is there.
  if (h.name === "small")
    return newLook({
      at,
      memory_mb: 964,
      disk_free_mb: 7_900,
      hostname: "small",
      blocked: Object.fromEntries(
        [
          ["dokploy", 15],
          ["coolify", 10],
        ].map(([x, gb]) => [
          x,
          `Needs 2 GB of memory, and this server has 964 MB. Needs ${gb} GB of free disk, and this server has 7.7 GB. Needs ports that something else uses: 80 (nginx). Stop that program first, or use another server`,
        ])
      ),
    })
  return newLook({ at })
}

function look(s: SetupState, h: HostStatus): Look {
  const l = lookFor(h)
  const done = (setupOf(s, h.name).runs ?? []).flatMap((r) =>
    r.steps
      .filter((x) => x.state === "done")
      .map((x) => ({ id: x.id, version: "1", at: x.ended ?? r.started }))
  )
  if (!done.length) return l
  const has = (x: string) => done.some((d) => d.id === x)
  l.applied = [...(l.applied ?? []), ...done]
  for (const d of done) l.steps![d.id] = "done"
  Object.assign(
    l,
    { new: false, reasons: [], reboot_needed: has("updates") },
    has("user") && { user: h.user, root: false, sudo: "free" },
    has("firewall") && { firewall: "ufw" },
    has("sshd") && {
      ssh: { ports: [22], root_login: "no", password_login: false },
    },
    has("docker") && { docker: true },
    has("swap") && { swap_mb: 2048 }
  )
  return l
}

const adminPorts: Record<string, string> = {
  dokploy: "3000",
  coolify: "8000,6001,6002",
}
// open are the runs whose admin page is open to the internet.
const open = new Set<string>()

// moved are the hosts whose plan changed after a yes; late, whose yes came late.
const moved = new Set<string>()
const late = new Set<string>()

function planOf(s: SetupState, h: HostStatus, req: PlanRequest): Plan | string {
  const l = setupOf(s, h.name).look
  if (!l) return "look at the server first"
  const all = plugins.filter((p) => req.steps.some((x) => x.id === p.id))
  if (!all.length) return "pick at least one step"
  const inputs = (pid: string) =>
    req.steps.find((x) => x.id === pid)?.inputs ?? {}
  const user = all.some((p) => p.id === "user")
    ? inputs("user").name
    : undefined
  if (user !== undefined && !s.keys.some((k) => k.name === req.key))
    return `no such ferrybox key: ${req.key ?? ""}`
  if (inputs("user").public_key !== undefined)
    return "public_key is filled in from the key: leave it out"
  const problems: string[] = []
  const warnings: string[] = []
  if (user === "www-data")
    problems.push("www-data is a system user on this server: pick another name")
  if (inputs("caddy").domain?.endsWith(".invalid"))
    problems.push(`${inputs("caddy").domain} does not point to this server`)
  if (all.some((p) => p.id === "sshd") && l.ssh.password_login)
    warnings.push(
      "password login goes off: people who log in with a password can no longer do so"
    )
  if (
    all.some((p) => p.id === "docker") &&
    all.some((p) => p.id === "firewall")
  )
    warnings.push(
      "a port that a container publishes is open to the internet, whatever the firewall says"
    )
  for (const p of all) {
    if (p.id !== "dokploy" && p.id !== "coolify") continue
    const why = l.blocked?.[p.id]
    if (why) problems.push(`${p.name} does not fit here. ${why}`)
    if (inputs(p.id).public === "true")
      warnings.push(
        `${p.name}'s admin page (port ${adminPorts[p.id].split(",")[0]}) will be open to the whole internet, without HTTPS at first. The first visitor becomes its admin, and with that can do anything on the server`
      )
    warnings.push(
      `Whoever opens ${p.name}'s admin page first becomes its admin. Open it and make the first account as soon as the setup ends: ferrybox shows you how`
    )
    if (p.id === "coolify") {
      const off = all.some((x) => x.id === "sshd") || l.ssh.root_login === "no"
      const as = off ? (user ?? h.user) : "root"
      warnings.push(
        `Coolify gets an SSH key of its own to this server, named "coolify" in ${as}'s authorized_keys. Whoever controls Coolify controls the server${off ? `. root's login is off, so it logs in as ${as}, which Coolify calls experimental` : ""}`
      )
    }
  }
  if (moved.has(h.name))
    warnings.push(
      "the server restarted since you read the plan, and more updates wait now"
    )
  const after: Plan["after"] = {
    host_entry: h.source === "ferrybox" ? "changed" : "shown",
    lines: `User ${user ?? h.user}\nIdentityFile ${user ? `~/.ssh/ferrybox/pubkeys/${s.keys.find((k) => k.name === req.key)?.id}.pub` : (h.identity_files?.[0] ?? "~/.ssh/id_ed25519")}\nIdentitiesOnly yes`,
  }
  return {
    hash: hashOf(JSON.stringify([h.name, req, l.at, moved.has(h.name)])),
    host: h.name,
    guard_seconds: 90,
    steps: all.map((p) => ({
      id: p.id,
      name: p.name,
      version: p.version,
      state: l.steps?.[p.id] === "done" ? "done" : "todo",
      guarded: p.guarded,
      summary: p.summary,
      ports: p.ports,
      trusts: p.trusts,
      notes: p.notes,
    })),
    after:
      user || all.some((p) => p.id === "sshd")
        ? after
        : { host_entry: "", lines: "" },
    warnings,
    problems,
  }
}

// ---- runs

const logs = new Map<string, { text: string; done: boolean }>()
const logOf = (rid: string, step: string) => {
  const k = `${rid}/${step}`
  if (!logs.has(k)) logs.set(k, { text: "", done: false })
  return logs.get(k)!
}
export const setLog = (rid: string, step: string, text: string) =>
  void logs.set(`${rid}/${step}`, { text, done: true })
const tries = new Map<string, number>()

const outputs: Record<string, string[]> = {
  updates: [
    "Reading package lists...",
    "Building dependency tree...",
    "Calculating upgrade...",
    "The following packages will be upgraded:",
    "  base-files libc6 libssl3t64 linux-image-virtual openssh-server systemd",
    "41 upgraded, 3 newly installed, 0 to remove and 0 not upgraded.",
    ...[
      "libc6",
      "libssl3t64",
      "openssh-server",
      "systemd",
      "linux-image-virtual",
    ].map(
      (p, i) =>
        `Get:${i + 1} http://archive.ubuntu.com/ubuntu noble-updates/main amd64 ${p}`
    ),
    "Progress: [ 20%]\rProgress: [ 60%]\rProgress: [100%]",
    "Setting up libc6 (2.39-0ubuntu8.6) ...",
    "Setting up systemd (255.4-1ubuntu8.11) ...",
    "\x1b[32mAll packages are up to date.\x1b[0m",
  ],
  user: [
    "Creating the user",
    "Adding the key to ~/.ssh/authorized_keys",
    "Writing /etc/sudoers.d/90-ferrybox",
    "visudo: /etc/sudoers.d/90-ferrybox: parsed OK",
  ],
  firewall: [
    "Allowing 22/tcp (sshd)",
    "Rules updated",
    "Rules updated (v6)",
    "Watcher started: the old rules come back in 90 s without ferrybox's word",
    "Firewall is active and enabled on system startup",
  ],
  sshd: [
    "Writing /etc/ssh/sshd_config.d/00-ferrybox.conf",
    "sshd -t: ok",
    "Watcher started: the old settings come back in 90 s without ferrybox's word",
    "Reloading ssh.service",
    "sshd -T: permitrootlogin no, passwordauthentication no",
  ],
  "auto-updates": [
    "Setting up unattended-upgrades (2.9.1) ...",
    "Security updates install by themselves each night",
  ],
  docker: [
    "Adding Docker's key, fingerprint 9DC8 5822 9FC7 DD38 854A E2D8 8D81 803C 0EBF CD88",
    "Get:1 https://download.docker.com/linux/ubuntu noble/stable amd64 docker-ce",
    "Setting up containerd.io ...",
    "Setting up docker-ce ...",
    "Docker version 28.5.1 is running",
  ],
  caddy: [
    "Get:1 https://dl.cloudsmith.io/public/caddy/stable caddy 2.10.2",
    "Setting up caddy (2.10.2) ...",
    "Rules updated: 80/tcp, 443/tcp",
    "caddy.service is active",
  ],
  tailscale: [
    "Get:1 https://pkgs.tailscale.com/stable/ubuntu noble tailscale 1.90.6",
    "tailscaled.service is active",
    "To sign in, open the address ferrybox shows",
  ],
  dokploy: [
    "Getting Dokploy's installer from https://github.com/Dokploy/dokploy/releases/download/v0.32.0/install.sh",
    "Getting the image dokploy/dokploy:v0.32.0",
    "Closed from outside: TCP 3000",
    "Running Dokploy's installer",
    "Waiting for Dokploy to answer",
    "Dokploy v0.32.0 runs.",
  ],
  coolify: [
    "Getting Coolify's files from https://raw.githubusercontent.com/coollabsio/coolify/v4.7.13",
    "Closed from outside: TCP 8000,6001,6002",
    "Coolify logs in to this server as deploy, with a key of its own.",
    "Getting the image coollabsio/coolify:4.7.13",
    "Waiting for Coolify to answer",
    "Coolify 4.7.13 runs.",
  ],
  "node-pm2": [
    "Get:1 https://deb.nodesource.com/node_24.x nodistro nodejs 24.11.1",
    "added 133 packages in 6s",
    "pm2 6.0.13 starts with the server",
  ],
}

const upd = (st: RunStep, x: Partial<RunStep>) => Object.assign(st, x)
const end = (r: SetupRun, x: Partial<SetupRun>) =>
  Object.assign(r, { ended: iso(Date.now()) }, x)

// work runs every step that is not done, as the engine does after a resume.
async function work(s: SetupState, r: SetupRun, tell: Tell) {
  const { changed } = tell
  changed("setup.run")
  try {
    await steps(s, r, changed)
  } finally {
    r.stopping = false
    changed("setup.run")
    changed("setup.runs")
    if (r.state !== "cancelled")
      tell.notify({
        kind: r.state === "done" ? "setup.done" : "setup.failed",
        severity: r.state === "done" ? "success" : "error",
        title:
          r.state === "done"
            ? `${r.host} is set up`
            : `The setup of ${r.host} ${r.state === "unknown" ? "needs a look" : r.state === "interrupted" ? "was interrupted" : "failed"}`,
        body:
          r.state === "done"
            ? `${r.steps.length} of ${r.steps.length} steps done`
            : r.error,
        link: runPage(r),
        key: `server-setup:${r.host}`,
      })
  }
}
const runPage = (r: SetupRun) =>
  `/ssh/hosts/${encodeURIComponent(r.host)}/setup?run=${r.id}`

// ask holds a question of ssh until it is answered or its time is up.
async function ask(
  s: SetupState,
  h: HostStatus,
  job: string,
  q: Pick<Prompt, "kind" | "text">,
  ms: number
): Promise<boolean> {
  const now = Date.now()
  const p: Prompt = {
    id: `p_${id()}`,
    host: h.name,
    job,
    ...q,
    state: "waiting",
    created: iso(now),
    expires: iso(now + 120_000),
  }
  s.prompts.push(p)
  while (
    s.prompts.includes(p) &&
    p.state === "waiting" &&
    Date.now() < now + ms
  )
    await sleep(200)
  s.prompts = s.prompts.filter((x) => x !== p)
  return p.state === "answered"
}
const hostKeyQuestion = (h: HostStatus) => ({
  kind: "host_key" as const,
  text: `The authenticity of host '${h.hostname}' can't be established.\nED25519 key fingerprint is SHA256:Zk3bXn0q9dUeWm1rT5yHc7LsVa8oPgJf2iRxQ4tNuEw.\nAre you sure you want to continue connecting (yes/no/[fingerprint])? `,
})
const trusted = new Set<string>()

async function steps(
  s: SetupState,
  r: SetupRun,
  changed: (kind: string) => void
) {
  const n = (tries.get(r.id) ?? 0) + 1
  tries.set(r.id, n)
  const h = hostOf(s, r.host)
  if (h?.name === "new-key" && n === 1) {
    await ask(s, h, "server setup", hostKeyQuestion(h), 6_000)
    return void end(r, {
      state: "failed",
      error:
        "ferrybox could not log in, so nothing was changed: Host key verification failed.",
    })
  }
  const firstAddon =
    r.steps.find((x) => !plugins.find((p) => p.id === x.id)?.base) ?? r.steps[0]
  for (const st of r.steps) {
    if (st.state === "done" || st.state === "skipped") continue
    if (r.stopping) return void end(r, { state: "cancelled" })
    const l = logOf(r.id, st.id)
    // A step that runs again goes on in its log; one that was only lost from
    // sight goes on where it was.
    const seen = st.state === "running" ? l.text.split("\n").length - 1 : 0
    l.done = false
    upd(st, {
      state: "running",
      started: iso(Date.now()),
      ended: undefined,
      detail: undefined,
    })
    changed("setup.step")
    const lines = outputs[st.id] ?? [`Setting ${st.name.toLowerCase()}`, "Done"]
    for (const [i, line] of lines.entries()) {
      if (i < seen) continue
      await sleep(st.id === "updates" ? 420 : 520)
      l.text += `${line}\n`
      if (r.host === "far-away" && st.id === "updates" && n === 1 && i === 6)
        return void end(r, {
          state: "interrupted",
          error: "ssh: the connection to far-away was closed by the server",
        })
      if (r.host === "badapt" && st === firstAddon && n === 1 && i === 1) {
        l.text +=
          "E: Failed to fetch https://download.docker.com/linux/ubuntu/dists/noble/InRelease  403  Forbidden\nE: The repository is not signed.\n"
        l.done = true
        upd(st, {
          state: "failed",
          ended: iso(Date.now()),
          detail:
            "install.sh ended with 100: apt could not read the repository",
        })
        return void end(r, { state: "failed", error: `${st.name} failed` })
      }
    }
    if (st.guarded) await sleep(1500)
    l.done = true
    const ended = iso(Date.now())
    if (r.host === "guarded" && st.id === "sshd" && n === 1) {
      l.text +=
        "No word from ferrybox: putting the old settings back\nReloading ssh.service\n"
      upd(st, {
        state: "put_back",
        ended,
        detail:
          "a new login as deploy with only the new key did not work: Permission denied (publickey)",
      })
      return void end(r, { state: "failed", error: "sshd was put back" })
    }
    if (r.host === "flaky" && st.guarded && n === 1) {
      upd(st, {
        state: "unknown",
        ended,
        detail:
          "the connection dropped before the server said that it keeps the change",
      })
      // The daemon waits the guard out first; here only for a moment.
      await sleep(6000)
      return void end(r, {
        state: "unknown",
        error: "ssh: the connection to flaky was closed",
      })
    }
    upd(st, {
      state: "done",
      ended,
      ...(st.id === "tailscale" && {
        facts: { login_url: "https://login.tailscale.com/a/1f2e3d4c5b6a" },
      }),
      ...(adminPorts[st.id] && {
        facts: {
          admin_ports: adminPorts[st.id],
          admin_page: open.has(r.id) ? "public" : "tunnel",
        },
      }),
    })
  }
  end(r, { state: "done" })
  if (h && r.after?.host_entry === "changed")
    h.user = /User (\S+)/.exec(r.after.lines ?? "")?.[1] ?? h.user
}

export function setupActivity(s: SetupState): ActivityItem[] {
  return allRuns(s).map((r) => {
    const at = r.steps.find((x) => x.state !== "done" && x.state !== "skipped")
    const asks = s.prompts.some(
      (p) => p.host === r.host && p.job === "server setup"
    )
    const state =
      r.state === "running"
        ? asks
          ? "waiting"
          : "running"
        : r.state === "done"
          ? "done"
          : r.state === "cancelled"
            ? "stopped"
            : "failed"
    return {
      id: `server-setup:${r.id}`,
      kind: "server-setup",
      ref: r.host,
      title:
        r.state === "done" ? `${r.host} is set up` : `Setting up ${r.host}`,
      detail:
        r.state === "running" && at
          ? `${r.stopping ? "ends after this step: " : ""}${asks ? "ssh has a question for you" : `${at.name} (${r.steps.indexOf(at) + 1} of ${r.steps.length})`}`
          : r.error,
      state,
      started: r.started,
      updated: r.ended ?? r.started,
      link: runPage(r),
      actions: r.state === "running" && !r.stopping ? ["cancel"] : [],
    }
  })
}

export function cancelSetup(s: SetupState, rid: string): Response {
  const r = findRun(s, rid)
  if (!r) return fail(404, "no such setup")
  if (r.state !== "running")
    return fail(409, `not now: that setup is ${r.state}`)
  r.stopping = true
  return json(202, r)
}

const wrongs: number[] = []
function wrongPassword(password = ""): Response | undefined {
  const recent = wrongs.filter((t) => t > Date.now() - 60_000)
  if (recent.length >= 5) {
    const r = json(429, {
      error: "too many wrong passwords: wait a minute",
      code: "password_wait",
    })
    r.headers.set("Retry-After", "60")
    return r
  }
  if (password === "unset")
    return json(403, {
      error: "no dashboard password is set",
      code: "password_not_set",
    })
  if (password && password !== "wrong") return undefined
  wrongs.push(Date.now())
  return json(403, { error: "wrong password", code: "password_wrong" })
}

export const setupRoutes: SetupRoute[] = [
  {
    method: "GET",
    pattern: "/v1/plugins",
    handle: () => json(200, { plugins: plugins satisfies Plugin[] }),
  },
  {
    method: "POST",
    pattern: "/v1/hosts/{name}/setup/look",
    handle: async (c) => {
      const h = hostOf(c.s, c.p.name)
      if (!h) return fail(404, `no such host: ${c.p.name}`)
      // far-away asks for its password the first time.
      if (h.name === "far-away" && !setupOf(c.s, h.name).look) {
        const text = `${h.user}@${h.hostname}'s password:`
        if (
          !(await ask(
            c.s,
            h,
            "a look at the server",
            { kind: "password", text },
            50_000
          ))
        )
          return fail(
            500,
            `ferrybox could not look at ${h.name}: Permission denied (publickey,password).`
          )
      }
      if (h.name === "new-key" && !trusted.has(h.name)) {
        await ask(c.s, h, "a look at the server", hostKeyQuestion(h), 6_000)
        trusted.add(h.name)
        return fail(
          500,
          `ferrybox could not look at ${h.name}: Host key verification failed.`
        )
      }
      await sleep(1600)
      if (h.health.state === "down")
        return fail(502, h.health.error ?? "the host does not answer")
      const l = look(c.s, h)
      setupOf(c.s, h.name).look = l
      c.tell.changed("setup.look")
      return json(200, l)
    },
  },
  {
    method: "GET",
    pattern: "/v1/hosts/{name}/setup",
    handle: (c) =>
      hostOf(c.s, c.p.name)
        ? json(200, setupOf(c.s, c.p.name))
        : fail(404, `no such host: ${c.p.name}`),
  },
  {
    method: "POST",
    pattern: "/v1/hosts/{name}/setup/plan",
    handle: async (c) => {
      const h = hostOf(c.s, c.p.name)
      if (!h) return fail(404, `no such host: ${c.p.name}`)
      const p = planOf(c.s, h, await c.body<PlanRequest>())
      return typeof p === "string" ? fail(400, p) : json(200, p)
    },
  },
  {
    method: "POST",
    pattern: "/v1/hosts/{name}/setup/runs",
    handle: async (c) => {
      const h = hostOf(c.s, c.p.name)
      if (!h) return fail(404, `no such host: ${c.p.name}`)
      const x = setupOf(c.s, h.name)
      const said = !!c.url.searchParams.get("confirm")
      if (said && h.name === "changing") moved.add(h.name)
      const tooLate = said && h.name === "late-yes" && !late.has(h.name)
      if (tooLate) late.add(h.name)
      const { password, ...req } = await c.body<
        PlanRequest & { password?: string }
      >()
      const no = said ? wrongPassword(password) : undefined
      if (no) return no
      const p = planOf(c.s, h, req)
      if (typeof p === "string") return fail(400, p)
      if (p.problems?.length)
        return json(409, {
          error: `this setup cannot start: ${p.problems[0]}`,
          plan: p,
        })
      const asked = c.confirm(
        `setup ${h.name} ${p.hash}`,
        (confirm, expires, code) =>
          json(409, {
            error: `this runs ${p.steps.length} steps as root on ${h.name}. Send the request again with ?confirm=<token>.`,
            code,
            confirm,
            expires,
            plan: p,
          }),
        tooLate
      )
      if (asked) return asked
      const r: SetupRun = {
        id: id(),
        host: h.name,
        state: "running",
        guard_seconds: p.guard_seconds,
        stopping: false,
        started: iso(Date.now()),
        steps: p.steps.map((st) => ({
          id: st.id,
          name: st.name,
          guarded: st.guarded,
          state: st.state === "done" ? "skipped" : "waiting",
          detail: st.state === "done" ? "done already" : undefined,
        })),
        after: p.after,
      }
      if (req.steps.some((st) => st.inputs.public === "true")) open.add(r.id)
      ;(x.runs ??= []).unshift(r)
      void work(c.s, r, c.tell)
      return json(202, r)
    },
  },
  {
    method: "GET",
    pattern: "/v1/setup-runs/{id}",
    handle: (c) => {
      const r = findRun(c.s, c.p.id)
      return r ? json(200, r) : fail(404, "no such setup")
    },
  },
  {
    method: "GET",
    pattern: "/v1/setup-runs/{id}/log",
    handle: (c) => {
      if (!findRun(c.s, c.p.id)) return fail(404, "no such setup")
      const l = logOf(c.p.id, c.url.searchParams.get("step") ?? "")
      const all = new TextEncoder().encode(l.text)
      const after = Math.min(
        Number(c.url.searchParams.get("after") ?? 0) || 0,
        all.length
      )
      return json(200, {
        text: new TextDecoder().decode(all.subarray(after)),
        next: all.length,
        done: l.done,
      })
    },
  },
  {
    method: "POST",
    pattern: "/v1/setup-runs/{id}/resume",
    handle: (c) => {
      const r = findRun(c.s, c.p.id)
      if (!r) return fail(404, "no such setup")
      if (r.state === "running" || r.state === "done")
        return fail(409, `not now: that setup is ${r.state}`)
      Object.assign(r, {
        state: "running",
        ended: undefined,
        error: undefined,
        stopping: false,
      })
      void work(c.s, r, c.tell)
      return json(202, r)
    },
  },
  {
    method: "POST",
    pattern: "/v1/setup-runs/{id}/cancel",
    handle: (c) => cancelSetup(c.s, c.p.id),
  },
]
