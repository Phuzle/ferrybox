import type { Screens } from "../screens"
import { BackupScreen, BackupsScreen } from "./backups"
import { HomeScreen } from "./home"
import { ServerScreen, ServersScreen } from "./servers"
import { TunnelsScreen } from "./tunnels"

export { Page, Shell } from "./shell"
export const screens: Screens = { home: HomeScreen, servers: ServersScreen, server: ServerScreen, tunnels: TunnelsScreen, backups: BackupsScreen, backup: BackupScreen }
