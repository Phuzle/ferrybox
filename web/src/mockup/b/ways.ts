// Which way leads to a server, a tunnel's target or an AWS sign-in.

import { CableIcon, CloudIcon, DatabaseIcon, LaptopIcon, ServerIcon } from "lucide-react"

import type { HostStatus } from "@/lib/api"
import type { Forward } from "@/lib/aws-databases"
import { keyOf } from "@/lib/keys"

import { to } from "../route"
import { hostTone, hostWords, servers, signInOf, tunnelTarget, tunnelTone, type SignIn, type World } from "../world"
import type { Stop } from "./route-line"

const mac: Stop = { icon: LaptopIcon, name: "This Mac" }

const keyWords = (h: HostStatus, w: World) => keyOf(h, w.keys.data?.keys ?? [])?.name ?? (h.identity_files?.length ? "a key file" : "ssh's own keys")

export function wayToServer(h: HostStatus, w: World): Stop[] {
  const over = h.proxy_jump ? servers(w).find((x) => x.name === h.proxy_jump) : undefined
  const last: Stop = { icon: ServerIcon, name: h.name, note: hostWords(h, w), leg: { tone: hostTone(h), label: keyWords(h, w) } }
  if (!over) return [mac, last]
  return [mac, { icon: ServerIcon, name: over.name, note: "On the way", to: to.server(over.name), leg: { tone: hostTone(over), label: keyWords(over, w) } }, last]
}

export function wayOfTunnel(f: Forward, w: World): Stop[] {
  const t = tunnelTarget(f)
  // It tries again, but nothing gets through until it works.
  const tone = f.enabled && f.state === "retrying" ? "bad" : tunnelTone(f)
  const here: Stop = { icon: CableIcon, name: `localhost:${f.bindPort}` }
  const there = `Port ${t.port}`
  if (t.server) {
    if (t.name === t.server) return [here, { icon: ServerIcon, name: t.name, note: there, to: to.server(t.name), leg: { tone } }]
    return [here, { icon: ServerIcon, name: t.server, to: to.server(t.server), leg: { tone } }, { icon: DatabaseIcon, name: t.name, note: there, leg: { tone } }]
  }
  const s = signInOf(w, t.profile)
  return [
    here,
    { icon: CloudIcon, name: s ? `AWS ${s.session.name}` : `AWS ${t.profile}`, note: t.profile, to: s && to.signIn(s.session.name), leg: { tone: f.enabled && s && s.tone === "bad" ? "bad" : tone } },
    { icon: DatabaseIcon, name: t.name, note: there, leg: { tone: s?.tone === "bad" ? "idle" : tone } },
  ]
}

export const wayToSignIn = (s: SignIn): Stop[] => [mac, { icon: CloudIcon, name: `AWS ${s.session.name}`, note: s.words, leg: { tone: s.tone, label: s.ends && s.tone !== "bad" ? "signed in" : undefined } }]
