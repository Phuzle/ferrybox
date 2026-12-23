// The new tunnel's rules, the same in both directions: today's checks from
// lib/forwards, and a port on this Mac picked for you until you type one.

import * as React from "react"

import { errorMessage, runAction } from "@/lib/actions"
import { sentence } from "@/lib/format"
import { dashboardRefusal, draftComplete, draftProblems, emptyDraft, forwardsApi, forwardsKeys, suggestPort, type ForwardDraft } from "@/lib/forwards"

import { servers, tunnelList, useWorld } from "./world"

export const services = [
  { name: "Postgres", port: 5432 },
  { name: "MySQL", port: 3306 },
  { name: "Redis", port: 6379 },
  { name: "Web app", port: 8080 },
]

export function useTunnelDraft(server: string | undefined, onClose: () => void) {
  const w = useWorld()
  const [d, setD] = React.useState<ForwardDraft>(() => emptyDraft(server ?? ""))
  const [ownPort, setOwnPort] = React.useState(false)
  const [busy, setBusy] = React.useState(false)
  const [error, setError] = React.useState<string>()
  const taken = tunnelList(w).map((f) => f.bindPort ?? 0)
  const free = (port: string) => (/^\d+$/.test(port) && Number(port) > 0 ? String(suggestPort(Number(port) < 1024 ? Number(port) + 8000 : Number(port), taken)) : "")
  const set = (more: Partial<ForwardDraft>) => {
    setError(undefined)
    setD((was) => {
      const next = { ...was, ...more }
      return more.targetPort !== undefined && !ownPort ? { ...next, bindPort: free(more.targetPort) } : next
    })
  }
  const setBindPort = (bindPort: string) => {
    setOwnPort(bindPort !== "")
    set({ bindPort })
  }
  const clash = tunnelList(w).find((f) => f.enabled && f.bindPort === Number(d.bindPort))
  const ready = draftComplete(d) && !dashboardRefusal(d) && !clash
  const submit = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!ready || busy) return
    setBusy(true)
    const r = await runAction(() => forwardsApi.add(d), {
      success: { title: `Opening localhost:${d.bindPort}`, description: `It reaches port ${d.targetPort} on ${d.targetHost === "localhost" ? d.host : d.targetHost}.` },
      error: "The tunnel was not saved",
      invalidate: forwardsKeys.list,
      quiet: true,
    })
    setBusy(false)
    if (r.ok) onClose()
    else setError(sentence(errorMessage(r.error)))
  }
  const problems = draftProblems(d)
  if (clash) problems.bindPort = `Another open tunnel has port ${d.bindPort}. Pick a different one.`
  return { d, set, setBindPort, problems, ready, busy, error, submit, names: servers(w), service: services.find((s) => String(s.port) === d.targetPort) }
}
export type TunnelDraft = ReturnType<typeof useTunnelDraft>
