import { alertKeys, type AlertDetail, type AlertList, type AlertSettings } from "@/lib/docker-alerts"
import { useQuery } from "@/lib/use-query"

const pollMs = 10_000

export const useAlerts = (ended?: number) => useQuery<AlertList>(ended === undefined ? alertKeys.list : alertKeys.more(ended), { pollMs })
export const useAlert = (id: string) => useQuery<AlertDetail>(alertKeys.one(id), { pollMs })
export const useAlertSettings = () => useQuery<AlertSettings>(alertKeys.settings)
