import type * as React from "react"

import { matchPath } from "@/lib/paths"

import type { Area } from "./proposed/types"

/** The screens both directions have; the address says which one. */
export type Screens = {
  home: React.ComponentType
  servers: React.ComponentType
  server: React.ComponentType<{ name: string }>
  tunnels: React.ComponentType
  aws: React.ComponentType
  signIn: React.ComponentType<{ name: string }>
  backups: React.ComponentType
  backup: React.ComponentType<{ name: string }>
  keys: React.ComponentType
}
export type ScreenID = keyof Screens | "settings" | "proposed"

const patterns: [string, ScreenID][] = [
  ["/", "home"],
  ["/servers", "servers"],
  ["/servers/:name", "server"],
  ["/tunnels", "tunnels"],
  ["/aws", "aws"],
  ["/aws/:name", "signIn"],
  ["/backups", "backups"],
  ["/backups/:name", "backup"],
  ["/keys", "keys"],
  ["/settings", "settings"],
  ["/proposed/:name", "proposed"],
]

export function screenOf(path: string): { id: ScreenID; name: string } | undefined {
  for (const [pattern, id] of patterns) {
    const p = matchPath(pattern, path)
    if (p) return { id, name: p.name ?? "" }
  }
  return undefined
}

/** areaOf is the part of ferrybox a screen belongs to: what the navigation marks. */
export const areaOf = (id: ScreenID | undefined): Area | "proposed" | undefined => (id === "server" ? "servers" : id === "signIn" ? "aws" : id === "backup" ? "backups" : id)
