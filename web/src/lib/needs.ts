import type { HostsResponse } from "@/lib/api"
import { sentence } from "@/lib/format"

export type Need = {
  key: string
  level: "error" | "warning"
  title: string
  description: string
  // command fixes it, when there is one.
  command?: string
}

// needsFrom lists what the user should look at, worst first.
export function needsFrom(hosts?: HostsResponse): Need[] {
  if (!hosts) return []
  const out: Need[] = []
  if (hosts.config_error) {
    out.push({
      key: "config-error",
      level: "error",
      title: "Your SSH config does not parse",
      description: `${sentence(hosts.config_error)}. The hosts shown are from the last version that did.`,
    })
  }
  for (const h of hosts.hosts) {
    if (h.health.state === "down") {
      out.push({
        key: `down-${h.name}`,
        level: "error",
        title: `${h.name} is down`,
        description: h.health.error ? sentence(h.health.error) : "It does not answer on its SSH port.",
      })
    }
  }
  if (hosts.link.problem) {
    out.push({ key: "link-problem", level: "warning", title: "ssh reads ferrybox's hosts only in part", description: sentence(hosts.link.problem) })
  } else if (!hosts.link.linked && hosts.hosts.some((h) => h.source === "ferrybox")) {
    out.push({
      key: "not-linked",
      level: "warning",
      title: "ssh does not read ferrybox's hosts",
      description: "Add the Include line to ~/.ssh/config. ferrybox backs the file up first.",
      command: "ferrybox hosts link",
    })
  }
  for (const [i, w] of (hosts.warnings ?? []).entries()) {
    out.push({ key: `warning-${i}`, level: "warning", title: "Something in your SSH config", description: sentence(w) })
  }
  return out
}
