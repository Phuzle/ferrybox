import type { Screens } from "../screens"
import { AWS, OneSignIn } from "./aws"
import { BackupApp, Backups } from "./backups"
import { Home } from "./home"
import { Keys } from "./keys"
import { Server, Servers } from "./servers"
import { Tunnels } from "./tunnels"

export { NewTunnel } from "./new-tunnel"
export { Shell } from "./shell"

export const screens: Screens = { home: Home, servers: Servers, server: Server, tunnels: Tunnels, aws: AWS, signIn: OneSignIn, backups: Backups, backup: BackupApp, keys: Keys }
