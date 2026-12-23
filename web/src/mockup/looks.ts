// The looks that are finished, in the order the switcher has them.

import type * as React from "react"

import * as ledger from "./ledger"
import * as night from "./night"
import * as workspace from "./workspace"
import type { PageProps } from "./parts"
import { useRoute, type LookID } from "./route"
import type { Screens } from "./screens"

export type Look = {
  /** The navigation around every screen. */
  Shell: React.ComponentType<{ children: React.ReactNode }>
  /** A plain page, for the screens that are not drawn in it. */
  Page: React.ComponentType<PageProps>
  screens: Screens
}

export const looks: Partial<Record<LookID, Look>> = { ledger, night, workspace }
export const lookNames: Record<LookID, string> = { ledger: "Ledger", night: "Night", workspace: "Workspace" }
export const useLook = (): Look => looks[useRoute().look ?? "ledger"] ?? ledger
