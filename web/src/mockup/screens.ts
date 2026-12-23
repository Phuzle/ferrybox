import type * as React from "react"

import { matchPath } from "@/lib/paths"

import type { Area } from "./proposed/types"

/** The screens every look has; the address says which one. */
export type Screens = {
  home: React.ComponentType
  servers: React.ComponentType
  server: React.ComponentType<{ name: string }>
  tunnels: React.ComponentType
  backups: React.ComponentType
  backup: React.ComponentType<{ name: string }>
}
export type ScreenID = keyof Screens | "aws" | "keys" | "settings" | "proposed" | "proposals"

const patterns: [string, ScreenID][] = [
  ["/", "home"],
  ["/servers", "servers"],
  ["/servers/:name", "server"],
  ["/tunnels", "tunnels"],
  ["/aws", "aws"],
  ["/aws/:name", "aws"],
  ["/backups", "backups"],
  ["/backups/:name", "backup"],
  ["/keys", "keys"],
  ["/settings", "settings"],
  ["/proposed", "proposals"],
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
export const areaOf = (id: ScreenID | undefined): Area | "proposed" | undefined => (id === "server" ? "servers" : id === "backup" ? "backups" : id === "proposals" ? "proposed" : id)
