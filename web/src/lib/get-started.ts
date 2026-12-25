// "Get started" on Home, without React: the steps that make ferrybox useful,
// each checked by what is really there, never by a click.
//
// Two steps are proven by something that does not last: a login test is
// forgotten when the daemon stops, and an AWS sign-in ends every day. What
// was once seen done is kept in this browser, so that a finished list does
// not come back tomorrow.

import { ListChecksIcon } from "lucide-react"

import type { AWSProfile, HostStatus } from "@/lib/api"
import type { Forward } from "@/lib/aws-databases"
import { registerCommandProvider, type CommandItem } from "@/lib/commands"
import { newBackupPath } from "@/lib/drafts"
import { hostsUsing, keyPath } from "@/lib/keys"
import type { KeyList } from "@/lib/keys-api"
import { hostHref, ssoHref } from "@/lib/links"
import type { PullApp } from "@/lib/pulls"
import { testsPath, type TestSchedules } from "@/lib/restore-tests"
import { navigate } from "@/lib/router"
import { appPath, appsPath, type SyncApp } from "@/lib/sync"

export type StepId = "host" | "key" | "install" | "tunnel" | "backup" | "test" | "aws"

export type Step = {
  id: StepId
  name: string
  // why is one line: what one has from it.
  why: string
  optional?: boolean
  done: boolean
  // Where it is done; none while it waits for an earlier step (wait says
  // for what).
  label: string
  href?: string
  wait?: string
  guide: { slug: string; anchor?: string }
}

// What the steps are read from. A part that is missing (not read, or this
// daemon has no such route) leaves its step out: it is neither done nor not.
export type StepSources = {
  hosts?: HostStatus[]
  keys?: KeyList
  forwards?: Forward[]
  apps?: SyncApp[]
  pulls?: PullApp[]
  tests?: TestSchedules
  aws?: AWSProfile[]
  // This daemon takes a backup set up in the browser (useTakesDrafts).
  drafts?: boolean
}

const hasBackup = (a: SyncApp) => a.snapshots > 0 || !!a.lastBackup

// loginWorks: some host is known to let a key in.
function loginWorks({ hosts = [], keys, pulls = [], forwards = [] }: StepSources): boolean {
  const all = [...(keys?.keys ?? []).map((key) => ({ kind: "key" as const, key })), ...(keys?.ssh_dir ?? []).map((found) => ({ kind: "found" as const, found }))]
  return (
    hosts.some((h) => h.login_check?.result === "ok") ||
    all.some((k) => (k.kind === "key" && !!k.key.hosts?.length) || hostsUsing(k, hosts).length > 0) ||
    // What ferrybox did over ssh, it did with a key: nobody types a password
    // for a backup at night or a tunnel that comes back by itself.
    pulls.some((a) => !!a.host && a.jobs.some((j) => j.lastRun?.state === "done")) ||
    forwards.some((f) => !f.via && f.state === "connected")
  )
}

export function stepsFrom(s: StepSources, seen: StepId[] = []): Step[] {
  const out: Step[] = []
  const { hosts, keys, forwards, apps, tests, aws } = s
  const files = (keys?.ssh_dir ?? []).filter((f) => f.HasPrivate && !f.imported)
  const anyKey = !!keys && keys.keys.length + files.length > 0
  if (hosts) {
    out.push({
      id: "host",
      name: "Add a host",
      why: "Any server you log in to. Hosts in ~/.ssh/config show up by themselves.",
      done: hosts.length > 0,
      label: "Add host",
      href: "/ssh/hosts?new=1",
      guide: { slug: "ssh/hosts" },
    })
  }
  if (keys) {
    out.push({
      id: "key",
      name: "Make or import a key",
      why: keys.secret_store === "keychain" ? "ferrybox keeps it in the Keychain, and ssh and git use it from there." : "ssh and git use it from ferrybox, so it does not lie around in ~/.ssh.",
      done: anyKey,
      label: "New key",
      href: "/keys?new=generate",
      guide: { slug: "keys/overview" },
    })
  }
  if (hosts && keys) {
    // Only ferrybox's own keys can be installed; with a key file the host's
    // page can tell whether it already works.
    const own = keys.keys[0]
    const ready = hosts.length > 0 && anyKey
    out.push({
      id: "install",
      name: "Put the key on a host",
      why: own || !ready ? "Then you log in without a password, and so do your backups." : `Test the login to ${hosts[0].name}: your key may be there already.`,
      done: ready && (loginWorks(s) || seen.includes("install")),
      ...(own ? { label: "Install", href: keyPath(own.id) } : { label: "Test login", href: hosts[0] && hostHref(hosts[0].name) }),
      ...(!ready && { href: undefined, wait: hosts.length ? "Needs a key" : "Needs a host" }),
      guide: { slug: "keys/install" },
    })
  }
  if (forwards) {
    out.push({
      id: "tunnel",
      name: "Keep a tunnel open",
      why: "A port on a server, here on this computer. It reconnects by itself.",
      optional: true,
      done: forwards.length > 0,
      label: "New tunnel",
      href: "/tunnels?new=1",
      guide: { slug: "ssh/tunnels" },
    })
  }
  if (apps) {
    const waiting = apps.find((a) => !a.disabled && !hasBackup(a))
    out.push({
      id: "backup",
      name: "Set up the first backup",
      why: waiting ? `${waiting.name} is here, but it has no backup yet.` : "Files and databases of an app on your server, copied to this computer.",
      done: apps.some(hasBackup),
      ...(waiting ? { label: `Open ${waiting.name}`, href: appPath(waiting.name) } : s.drafts ? { label: "New backup", href: newBackupPath } : { label: "Add app", href: `${appsPath}?new=app` }),
      guide: { slug: "sync/overview" },
    })
  }
  if (apps && tests) {
    const tested = tests.apps.some((a) => a.last?.state === "done" || a.jobs.some((j) => j.last?.state === "done"))
    const ready = apps.some(hasBackup)
    out.push({
      id: "test",
      name: "Run a test restore",
      why: "ferrybox restores a copy, opens it and deletes it: now you know that it works.",
      done: tested,
      label: "Test a backup",
      ...(ready ? { href: testsPath } : { wait: "Needs a backup" }),
      guide: { slug: "sync/checks" },
    })
  }
  if (aws) {
    const ended = aws.find((p) => p.needs_sign_in && p.sso_session)
    out.push({
      id: "aws",
      name: "Sign in to AWS",
      why: "For databases and clusters without a public address, and a warning before the sign-in ends.",
      optional: true,
      done: aws.some((p) => p.healthy && !p.needs_sign_in) || (aws.length > 0 && seen.includes("aws")),
      label: "Sign in",
      href: ended ? ssoHref(ended.sso_session!) : "/aws/sso",
      guide: { slug: "aws/sign-in" },
    })
  }
  return out
}

// nextStep is the one that stands out: the first that is not done and can be
// done now, the needed ones before the optional ones.
export const nextStep = (steps: Step[]): Step | undefined => {
  const open = steps.filter((s) => !s.done && s.href)
  return open.find((s) => !s.optional) ?? open[0]
}

export const allNeededDone = (steps: Step[]): boolean => steps.filter((s) => !s.optional).every((s) => s.done)

// ---- whether the panel shows, kept in this browser

// mode: undefined until the needed steps are done or the user hid it;
// "shown": the user asked for it, so it stays although all is done.
export type Kept = { mode?: "hidden" | "done" | "shown"; seen: StepId[] }

export const showsSteps = (kept: Kept, steps: Step[]): boolean => kept.mode === "shown" || (!kept.mode && steps.length > 0 && !allNeededDone(steps))

// learnt is what to keep after looking at the steps: the ones whose proof
// does not last, and that all of it was done once. whole: everything the
// steps are read from was read, so "all done" is no guess.
export function learnt(kept: Kept, steps: Step[], whole: boolean): Kept {
  const fresh = steps.filter((s) => s.done && (s.id === "install" || s.id === "aws") && !kept.seen.includes(s.id)).map((s) => s.id)
  const mode = !kept.mode && whole && steps.length > 0 && allNeededDone(steps) ? "done" : kept.mode
  return fresh.length || mode !== kept.mode ? { mode, seen: [...kept.seen, ...fresh] } : kept
}

const item = "ferrybox-get-started"
const listeners = new Set<() => void>()

function read(): Kept {
  try {
    const v = JSON.parse(globalThis.localStorage?.getItem(item) ?? "{}") as Partial<Kept>
    return { mode: v.mode, seen: Array.isArray(v.seen) ? v.seen : [] }
  } catch {
    return { seen: [] }
  }
}

let kept = read()
export const keptSteps = (): Kept => kept

export function keepSteps(next: Kept) {
  if (next === kept) return
  kept = next
  try {
    globalThis.localStorage?.setItem(item, JSON.stringify(next))
  } catch {
    // storage off (private mode): it lasts until the tab closes
  }
  for (const f of [...listeners]) f()
}

export function onKeptSteps(f: () => void): () => void {
  listeners.add(f)
  return () => void listeners.delete(f)
}

export const hideSteps = () => keepSteps({ ...kept, mode: "hidden" })
export const showSteps = () => keepSteps({ ...kept, mode: "shown" })

export const stepCommands = (): CommandItem[] => [
  {
    id: "act:get-started",
    group: "Actions",
    label: "Show Get started",
    icon: ListChecksIcon,
    keywords: ["steps", "first steps", "setup", "welcome", "begin", "help"],
    run: () => {
      showSteps()
      navigate("/")
    },
  },
]

registerCommandProvider("get-started", stepCommands)
