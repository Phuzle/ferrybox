import type { Screens } from "../screens"
import { AWS, OneSignIn } from "./aws"
import { BackupApp, Backups } from "./backups"
import { Keys } from "./keys"
import { Now } from "./now"
import { Server, Servers } from "./servers"
import { Tunnels } from "./tunnels"

export { NewTunnel } from "./new-tunnel"
export { Shell } from "./shell"

export const screens: Screens = { home: Now, servers: Servers, server: Server, tunnels: Tunnels, aws: AWS, signIn: OneSignIn, backups: Backups, backup: BackupApp, keys: Keys }
