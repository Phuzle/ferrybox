import type { LucideIcon } from "lucide-react"
import type * as React from "react"

/** The screen a feature belongs to. That screen links to it. */
export type Area = "home" | "servers" | "tunnels" | "aws" | "backups" | "keys" | "settings"

export type ProposedFeature = {
  /** Its address: /a/proposed/<id> and /b/proposed/<id>. */
  id: string
  /** What the navigation and the page's heading call it: two or three words. */
  title: string
  icon: LucideIcon
  area: Area
  /** One sentence: the problem it solves. Shown under the heading. */
  summary: string
  /** The page. The heading, the summary and the "Proposed" mark are drawn around it. */
  component: React.ComponentType
}
