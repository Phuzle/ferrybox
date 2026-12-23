import type * as React from "react"

import { to } from "../route"
import { SignInsScreen } from "./aws"
import { BackupScreen, BackupsScreen } from "./backups"
import { HomeScreen } from "./home"
import { KeyScreen, KeysScreen } from "./keys"
import { ServerScreen, ServersScreen } from "./servers"
import { TunnelsScreen } from "./tunnels"

/** The screens that are drawn, by today's path; the others are today's pages. */
export const screens: [pattern: string, screen: React.ComponentType<{ name: string }>][] = [
  [to.home, HomeScreen],
  [to.servers, ServersScreen],
  ["/ssh/hosts/:name", ServerScreen],
  [to.tunnels, TunnelsScreen],
  [to.backups, BackupsScreen],
  ["/sync/apps/:app", BackupScreen],
  [to.aws, SignInsScreen],
  [to.keys, KeysScreen],
  ["/keys/:id", KeyScreen],
]
