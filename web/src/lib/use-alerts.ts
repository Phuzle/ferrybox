import { alertsKeys, listOf, type Alerting, type AlertList, type Channel, type Rule } from "@/lib/alerts"
import { useQuery } from "@/lib/use-query"

export const useAlertList = () => useQuery<AlertList>(alertsKeys.list, { pollMs: 10_000 })
export const useAlerting = () => useQuery<Alerting>(alertsKeys.settings, { pollMs: 30_000 })

export function useRules() {
  const q = useQuery<unknown>(alertsKeys.rules, { pollMs: 30_000 })
  return { ...q, list: q.data === undefined ? undefined : listOf<Rule>(q.data, "rules") }
}
export function useChannels() {
  const q = useQuery<unknown>(alertsKeys.channels, { pollMs: 30_000 })
  return { ...q, list: q.data === undefined ? undefined : listOf<Channel>(q.data, "channels") }
}
