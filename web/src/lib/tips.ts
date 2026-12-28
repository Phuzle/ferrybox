// The tips under a short list: what helps now, from what the dashboard has
// read already. Pure, so the tests can ask for each case; Learn
// (components/learn.tsx) shows them.

import * as React from "react"

import type { AWSStatus, HostsResponse, HostStatus } from "@/lib/api"
import type { Forward } from "@/lib/aws-databases"
import { historyPath } from "@/lib/aws-history"
import { newBackupPath } from "@/lib/drafts"
import { visible } from "@/lib/overview"
import { connectionPath, connectionsPath, pullKeys, runsPath, type Connection, type PullApp, type Schedule } from "@/lib/pulls"
import type { QueryCache } from "@/lib/query"
import { testsPath } from "@/lib/restore-tests"
import { snapshotsPath, syncKeys, type SyncApps } from "@/lib/sync"

// Know is what the tips go by. Undefined: not read yet, or it failed.
export type Know = {
  hosts?: HostStatus[]
  // linked: ~/.ssh/config includes ferrybox's file, so ssh knows its hosts.
  linked?: boolean
  profiles?: number
  apps?: number
  snapshots?: number
  connections?: Connection[]
  pulls?: PullApp[]
  schedules?: Schedule[]
  forwards?: number
}

export function knowFrom(cache: QueryCache): Know {
  const read = <T,>(key: string) => cache.state<T>(key).data
  const hosts = read<HostsResponse>("/v1/hosts")
  const apps = read<SyncApps>(syncKeys.apps)?.tenants
  return {
    hosts: hosts && visible(hosts),
    linked: hosts?.link.linked,
    profiles: read<AWSStatus>("/v1/aws/status")?.profiles.length,
    apps: apps?.length,
    snapshots: apps?.reduce((n, a) => n + a.snapshots, 0),
    connections: read<{ connections: Connection[] }>(pullKeys.connections)?.connections,
    pulls: read<{ apps: PullApp[] }>(pullKeys.pulls)?.apps,
    schedules: read<{ schedules: Schedule[] }>(pullKeys.schedules)?.schedules,
    forwards: read<{ forwards: Forward[] }>("/v1/forwards")?.forwards.length,
  }
}

// A tip is one line, and where it leads: a page or a guide.
export type Tip = { text: string } & ({ label: string; href: string } | { label: string; guide: string; anchor?: string } | { label?: undefined })

type Maybe = Tip | false | undefined

// hostWithoutKey is a host whose key ssh picks itself.
const hostWithoutKey = (k: Know) => k.hosts?.find((h) => h.source === "ferrybox" && !h.identity_files?.length)
const nothingPlanned = (k: Know) => k.pulls?.some((a) => a.jobs.length > 0) && k.schedules?.every((s) => s.paused || !s.next)

const tips = {
  keys: (k) => {
    const bare = hostWithoutKey(k)
    return [
      !!bare && { text: `No key is set for ${bare.name}: ssh tries its usual ones. Install a key there to be sure.`, label: "How to install", guide: "keys/install" },
      { text: "Install puts only the public half on a host. The private key never leaves this computer.", label: "How it works", guide: "keys/overview" },
      { text: "Rotate replaces a key on every host that uses it, and tries the new one before the old one goes.", label: "About rotation", guide: "keys/rotation" },
      { text: "Your own files in ~/.ssh are listed too, and stay where they are until you import them.", label: "Import a key", href: "/keys?new=import" },
    ]
  },
  key: () => [
    { text: "Install adds this key's public half to a host, so that you can log in there with it.", label: "How to install", guide: "keys/install" },
    { text: "You can take it off a host again whenever you like.", label: "Take a key back", guide: "keys/install", anchor: "remove" },
    { text: "Rotate swaps in a new key on every host that has this one, after a login with it worked.", label: "About rotation", guide: "keys/rotation" },
  ],
  hosts: (k) => {
    const first = k.hosts?.find((h) => h.source === "config" || k.linked)
    return [
      !!first && { text: `These names work everywhere: type ssh ${first.name} in any terminal.` },
      { text: "ferrybox keeps the hosts you add in a file of its own. It never edits the ones you wrote yourself.", label: "Where hosts are kept", guide: "ssh/hosts" },
      { text: "A brand new server? Server setup gives it a user of your own, a firewall and safer logins.", label: "Server setup", guide: "ssh/server-setup" },
    ]
  },
  host: (k) => [
    { text: "Test login shows whether ssh gets in with this host's key, without asking you anything.", label: "About hosts", guide: "ssh/hosts" },
    // Three are enough: with one about backups there is no room for it.
    k.connections?.length !== 0 && { text: "Open here logs in right on this page. It stays while you look at others, and Ctrl+` hides it.", label: "About Open here", guide: "ssh/hosts", anchor: "log-in" },
    { text: "A tunnel brings something only this host can reach, such as its database, to a port here.", label: "Open Tunnels", href: "/tunnels" },
    k.connections?.length === 0 && { text: "ferrybox can fetch this host's backups over the same ssh.", label: "Add a connection", href: `${connectionsPath}?new=connection` },
  ],
  usage: () => [
    { text: "A server sends its own alerts, so they come while this computer sleeps too.", label: "Choose where to", href: "/alerts/channels" },
    { text: "The probe measures with this page closed. ferrybox collects it later, up to 7 days back.", label: "How it works", guide: "ssh/monitoring" },
    { text: "Rules say when a disk, the memory or the CPU is worth an alert.", label: "Open Rules", href: "/alerts/rules" },
  ],
  tunnels: (k) => [
    { text: "Use a tunnel like a local server: point your database client or browser at the port on this computer.", label: "How tunnels work", guide: "ssh/tunnels" },
    { text: "Switch one off and it stays here for next time. While it is on, ferrybox reconnects it by itself." },
    !!k.profiles && { text: "A private AWS database gets its tunnel from its own page.", label: "Open Databases", href: "/aws/databases" },
  ],
  apps: (k) => [
    k.apps !== undefined && k.snapshots === 0 && { text: "Nothing is saved yet. Open an app and run its first backup now.", label: "How backups work", guide: "sync/overview" },
    nothingPlanned(k) && { text: "No backup runs by itself yet. Give a job a schedule and forget about it.", label: "Open Runs", href: runsPath },
    !!k.snapshots && { text: "A backup is only good if it opens. Let ferrybox restore one and try it.", label: "Test restores", href: testsPath },
    { text: "ferrybox fetches an app's data over ssh, or the app sends it with the ferrybox client.", label: "The two ways", guide: "sync/overview", anchor: "two-ways-for-a-backup-to-arrive" },
    { text: "An app is one thing you back up; a job is one part of it, such as its database.", label: "The words", guide: "sync/overview", anchor: "words" },
  ],
  app: (k) => [
    !!k.snapshots && { text: "Restore writes into a new folder here. The app and its server are not touched.", label: "How to restore", guide: "sync/restore" },
    { text: "How long backups are kept is set for each job.", label: "What is kept", guide: "sync/storage" },
    { text: "Not sure that a backup is any good? A test restore opens it for you.", label: "Test restores", href: testsPath },
  ],
  connections: (k) => {
    const idle = k.connections?.find((c) => c.apps === 0)
    const used = new Set(k.connections?.map((c) => c.host))
    const free = k.hosts?.find((h) => !used.has(h.name))
    return [
      !!idle && { text: `Nothing is backed up from ${idle.name} yet. Say which app to fetch.`, label: `Open ${idle.name}`, href: connectionPath(idle.name) },
      !!free && { text: `Any host you have can be one, for example ${free.name}.`, label: "Open Hosts", href: "/ssh/hosts" },
      { text: "ferrybox logs in with your own ssh. Nothing is installed there.", label: "How it works", guide: "sync/connections" },
      { text: "Runs lists each time it fetched something, with its log.", label: "Open Runs", href: runsPath },
    ]
  },
  connection: () => [
    { text: "A connection says where. An app and its jobs then say what to fetch from there, and when.", label: "How it works", guide: "sync/connections" },
    { text: "If a login needs a password, the backup waits and asks you here." },
    { text: "To back up something new from here, describe it once.", label: "New backup", href: newBackupPath },
  ],
  runs: (k) => [
    nothingPlanned(k) && { text: "No job has a schedule, so nothing runs by itself. Open a job and choose Schedule.", label: "About schedules", guide: "sync/runs" },
    { text: "With Node or bun on the server only new data is sent, so most runs are short.", label: "What a run does", guide: "sync/runs" },
    { text: "ferrybox tells you when a backup fails or is late.", label: "Choose how", href: "/settings/notifications" },
    { text: "What a run brought home is a snapshot.", label: "Open Snapshots", href: snapshotsPath },
  ],
  snapshots: () => [
    { text: "Open a job, then a snapshot, to look at its files, take one back or see what changed.", label: "How to restore", guide: "sync/restore" },
    { text: "How long snapshots are kept is set for each job, under Retention.", label: "What is kept", guide: "sync/storage" },
    { text: "ferrybox can restore one now and then to see that it opens.", label: "Test restores", href: testsPath },
  ],
  tasks: () => [
    { text: "Start one from a snapshot: Restore writes its files into a new folder, Verify reads it back.", label: "Open Snapshots", href: snapshotsPath },
    { text: "A finished one stays here for an hour. The Timeline keeps it for 90 days.", label: "Open Timeline", href: "/timeline" },
    { text: "Backups are not here. Each one that ferrybox fetches is a run.", label: "Open Runs", href: runsPath },
  ],
  task: () => [
    { text: "You can leave this page. It goes on, and you find it under Restores and checks.", label: "How it works", guide: "sync/restore", anchor: "restores-and-checks" },
    { text: "A restore only fills its new folder. The app gets nothing back until you put it there.", label: "Put the data back", guide: "sync/restore", anchor: "put-the-data-back-into-your-app" },
    { text: "This page goes an hour after it ends. The Timeline keeps a line about it.", label: "Open Timeline", href: "/timeline" },
  ],
  integrity: () => [
    { text: "This runs by itself once a week. Verify now is for when you do not want to wait." },
    { text: "Damaged data is often healed by the next backup, which sends it again if the app still has it.", label: "What to do", guide: "sync/checks", anchor: "integrity" },
    { text: "It proves that the data is what was stored. To see that it opens too, test a restore.", label: "Test restores", href: testsPath },
  ],
  tests: () => [
    { text: "Pick Every week next to an app, and ferrybox tests its newest backup without you.", label: "How it works", guide: "sync/checks", anchor: "test-restores" },
    { text: "Files are checked and SQLite databases opened. Dumps of other databases are not loaded.", label: "Databases", guide: "sync/databases" },
    { text: "If a test fails, you get a notification.", label: "Choose how", href: "/settings/notifications" },
  ],
  storage: () => [
    { text: "The same data is stored once, however many backups have it.", label: "What takes space", guide: "sync/storage" },
    { text: "To use less, keep fewer: each job's Retention says how many snapshots stay.", label: "Open Snapshots", href: snapshotsPath },
    { text: "Backups stop before this disk is full." },
  ],
  sso: () => [
    { text: "One sign-in serves every profile that uses it, in the dashboard and in your terminal.", label: "How it works", guide: "aws/sign-in" },
    { text: "ferrybox warns you before one ends.", label: "Choose how", href: "/settings/notifications" },
    { text: "Each change to ~/.aws/config can be taken back.", label: "Config history", href: historyPath },
  ],
  // The AWS profiles. The key stays: browsers keep which tips are hidden by it.
  sessions: (k) => [
    { text: "A profile is one account and one role. Use it in a terminal with --profile and its name.", label: "How it works", guide: "aws/sign-in" },
    { text: "Databases and Clusters show what a profile can see.", label: "Open Databases", href: "/aws/databases" },
    k.profiles === 1 && { text: "More accounts or roles? Add their profiles from the sign-in.", label: "Open SSO", href: "/aws/sso" },
  ],
  databases: () => [
    { text: "Open a tunnel, and a private database answers on a port of this computer.", label: "How it works", guide: "aws/databases" },
    { text: "A database's page has the connection address, ready to copy." },
    { text: "Every open tunnel is also listed with the others.", label: "Open Tunnels", href: "/tunnels" },
  ],
  clusters: () => [
    { text: "Add a cluster to the kubeconfig, and kubectl knows it by name. The old file is kept as a backup.", label: "How it works", guide: "aws/clusters" },
    { text: "Open a cluster to bring one of its services to a port on this computer." },
    { text: "Contexts shows which cluster kubectl talks to now.", label: "Open Contexts", href: "/aws/contexts" },
  ],
  contexts: () => [
    { text: "The current context is the cluster kubectl talks to when you name none.", label: "How it works", guide: "aws/clusters" },
    { text: "A context that needs AWS works only while its profile is signed in.", label: "Open Profiles", href: "/aws/profiles" },
  ],
  timeline: () => [
    { text: "Click an event to open the host, app or key it is about." },
    { text: "Problems only leaves out all that went well." },
    { text: "The bell tells you at once. Choose what for.", label: "Notifications", href: "/settings/notifications" },
  ],
  history: () => [
    { text: "Revert puts the file back as it was before a change, and keeps a copy of today's.", label: "What can be undone", guide: "undo" },
    { text: "Only changes that ferrybox made are here, not your own edits." },
  ],
} satisfies Record<string, (k: Know) => Maybe[]>

export type LearnPage = keyof typeof tips
export const learnPages = Object.keys(tips) as LearnPage[]

const most = 3

// tipsFor are the tips for a page now, at most three; what is most useful
// comes first in the table.
export const tipsFor = (page: LearnPage, know: Know): Tip[] => (tips[page] as (k: Know) => Maybe[])(know).filter((t): t is Tip => !!t).slice(0, most)

// Under a list that is this long there is no space to fill.
export const shortList = 6

// tipsShow: is there a band under a list of count rows?
export const tipsShow = ({ count, on, hidden }: { count: number; on: boolean; hidden: boolean }) => on && !hidden && count > 0 && count <= shortList

// ---- shown or not, kept in this browser

// Settings > General has the switch. A page whose tips were put away has a
// key of its own.
export const tipsKey = "ferrybox-tips"
export const hiddenTipsPrefix = "ferrybox-tips-hidden:"

const listeners = new Set<() => void>()
const say = () => listeners.forEach((f) => f())

function subscribe(changed: () => void) {
  listeners.add(changed)
  // Another tab changed it.
  window.addEventListener("storage", changed)
  return () => {
    listeners.delete(changed)
    window.removeEventListener("storage", changed)
  }
}

// stored reads, or changes, what is kept; a browser that blocks storage shows
// the tips.
function stored<T>(otherwise: T, act: (s: Storage) => T, store?: Storage): T {
  try {
    return act(store ?? localStorage)
  } catch {
    return otherwise
  }
}

// tipsOn: on unless switched off.
export const tipsOn = (store?: Storage) => stored(true, (s) => s.getItem(tipsKey) !== "off", store)

export function setTips(on: boolean, store?: Storage) {
  stored(undefined, (s) => s.setItem(tipsKey, on ? "on" : "off"), store)
  say()
}

const hiddenKeys = (s: Storage) => Array.from({ length: s.length }, (_, i) => s.key(i) ?? "").filter((k) => k.startsWith(hiddenTipsPrefix))

// hiddenTips is how many pages have their tips put away.
export const hiddenTips = (store?: Storage) => stored(0, (s) => hiddenKeys(s).length, store)

export function showHiddenTips(store?: Storage) {
  stored(undefined, (s) => hiddenKeys(s).forEach((k) => s.removeItem(k)), store)
  say()
}

export const tipsHidden = (page: LearnPage, store?: Storage) => stored(false, (s) => s.getItem(hiddenTipsPrefix + page) !== null, store)

export function hideTips(page: LearnPage, store?: Storage) {
  stored(undefined, (s) => s.setItem(hiddenTipsPrefix + page, "1"), store)
  say()
}

export function unhideTips(page: LearnPage, store?: Storage) {
  stored(undefined, (s) => s.removeItem(hiddenTipsPrefix + page), store)
  say()
}

export const useTips = (): [boolean, (on: boolean) => void] => [React.useSyncExternalStore(subscribe, () => tipsOn()), setTips]
export const useHiddenTips = (): number => React.useSyncExternalStore(subscribe, () => hiddenTips())
export const useTipsHidden = (page: LearnPage): boolean => React.useSyncExternalStore(subscribe, () => tipsHidden(page))
