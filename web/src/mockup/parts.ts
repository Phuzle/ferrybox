// What a direction gives its pages to be built from. useParts() answers the
// current direction's, so a page that works the same in both (a proposed
// feature, the settings) is written once.

import type * as React from "react"

import { aParts } from "./a/parts"
import { bParts } from "./b/parts"
import { useRoute, type DirectionID } from "./route"

export type PageProps = {
  title: React.ReactNode
  /** One line under the title. */
  lead?: React.ReactNode
  /** The state and the actions, beside the title. */
  actions?: React.ReactNode
  /** The screen above this one. */
  up?: { to: string; label: string }
  children: React.ReactNode
}
export type SectionProps = { title: React.ReactNode; note?: React.ReactNode; action?: React.ReactNode; children: React.ReactNode; className?: string }
export type RowProps = {
  /** Where the row's name goes. */
  to?: string
  title: React.ReactNode
  detail?: React.ReactNode
  /** The wide middle: a lane, a bar. */
  middle?: React.ReactNode
  state?: React.ReactNode
  actions?: React.ReactNode
}
export type FactsProps = { items: [label: string, value: React.ReactNode][] }

export type Parts = {
  id: DirectionID
  Page: React.ComponentType<PageProps>
  Section: React.ComponentType<SectionProps>
  Row: React.ComponentType<RowProps>
  Facts: React.ComponentType<FactsProps>
}

const parts: Record<DirectionID, Parts> = { a: aParts, b: bParts }

export function useParts(): Parts {
  return parts[useRoute().direction ?? "a"]
}
