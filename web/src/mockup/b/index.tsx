import type { NewTunnelProps } from "../dialogs"
import { useParts } from "../parts"
import type { Screens } from "../screens"

export { Shell } from "./shell"

export function NewTunnel({ onClose }: NewTunnelProps) {
  return <button onClick={onClose}>Soon</button>
}
const Soon = () => {
  const { Page } = useParts()
  return <Page title="Being drawn">Soon.</Page>
}
export const screens: Screens = { home: Soon, servers: Soon, server: Soon, tunnels: Soon, aws: Soon, signIn: Soon, backups: Soon, backup: Soon, keys: Soon }
